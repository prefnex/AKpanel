// Thin JSON client shared by every page. Adds the session token for the active panel,
// normalises error messages and signals expired sessions to the app shell.

export class ApiError extends Error {
  constructor(message, status, body) {
    super(message);
    this.status = status;
    this.body = body;
  }
}

function tokenFor(url) {
  try {
    if (url.startsWith('/api/client/')) {
      return localStorage.getItem('akpanel_client_token') || localStorage.getItem('ak_client_token');
    }
    return localStorage.getItem('ak_token');
  } catch {
    return null;
  }
}

/** authToken returns the bearer token the API client would send for url (for XHR uploads). */
export function authToken(url) {
  return tokenFor(url);
}

function messageFrom(body, status) {
  if (body && typeof body === 'object') {
    return body.message || body.error || `Request failed (${status})`;
  }
  if (typeof body === 'string' && body.trim()) return body.slice(0, 300);
  return `Request failed (${status})`;
}

// Reads give up a little after the server would (its own limit is 120 s).
const READ_TIMEOUT = 130_000;
const POLL_TIMEOUT = 10_000;

export async function request(url, { method = 'GET', body, headers, signal, raw = false, timeout } = {}) {
  const h = new Headers(headers || {});
  const token = tokenFor(url);
  if (token && !h.has('Authorization')) h.set('Authorization', `Bearer ${token}`);

  let payload = body;
  if (body !== undefined && !(body instanceof FormData) && typeof body !== 'string') {
    h.set('Content-Type', 'application/json');
    payload = JSON.stringify(body);
  }

  // Without a limit, a connection that dies silently (the server restarts, the network drops
  // packets) leaves the request pending for good, and the page with it.
  const limit = timeout ?? (method === 'GET' && !raw ? READ_TIMEOUT : 0);
  const ctl = limit ? new AbortController() : null;
  const abort = () => ctl.abort();
  if (ctl && signal) {
    if (signal.aborted) abort();
    else signal.addEventListener('abort', abort, { once: true });
  }
  const timer = ctl ? setTimeout(abort, limit) : null;
  let res;
  let text;
  try {
    res = await fetch(url, { method, headers: h, body: payload, signal: ctl ? ctl.signal : signal });
    if (raw) return res;
    text = await res.text();
  } catch (e) {
    if (ctl?.signal.aborted && !signal?.aborted) throw new ApiError('The server did not answer in time', 0);
    throw e;
  } finally {
    clearTimeout(timer);
    signal?.removeEventListener('abort', abort);
  }
  let data = text;
  try {
    data = text ? JSON.parse(text) : null;
  } catch {
    /* non-JSON response; keep text */
  }

  if (res.status === 401) {
    window.dispatchEvent(new CustomEvent('akpanel:unauthorized', { detail: { url } }));
  }
  // Several legacy endpoints answer 200 with {status:false}; treat them as errors too.
  const softFail = data && typeof data === 'object' && (data.status === false || data.status === 'error');
  if (!res.ok || softFail) {
    throw new ApiError(messageFrom(data, res.status), res.status, data);
  }
  return data;
}

export const api = {
  get: (url, opts) => request(url, { ...opts, method: 'GET' }),
  /** For status that is asked for again and again: gives up quickly, the next round tries anew. */
  poll: (url, opts) => request(url, { timeout: POLL_TIMEOUT, ...opts, method: 'GET' }),
  post: (url, body, opts) => request(url, { ...opts, method: 'POST', body }),
  put: (url, body, opts) => request(url, { ...opts, method: 'PUT', body }),
  del: (url, body, opts) => request(url, { ...opts, method: 'DELETE', body }),
};
