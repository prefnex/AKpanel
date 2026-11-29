import { useCallback, useRef, useState } from 'react';
import { authToken } from '@/lib/api';

// Upload queue for the file manager: every file is its own request (XMLHttpRequest, so the
// browser reports upload progress), three at a time. Each item tracks bytes sent, a smoothed
// speed, ETA and its final state, and can be cancelled or retried.

const PARALLEL = 3;
let seq = 0;

export function useUploads({ apiBase, onUploaded }) {
  const [items, setItems] = useState([]);
  const queue = useRef([]);
  const running = useRef(new Map()); // id → xhr
  const jobs = useRef(new Map()); // id → { file, dest }
  const onUploadedRef = useRef(onUploaded);
  onUploadedRef.current = onUploaded;

  const patch = useCallback((id, p) => {
    setItems((prev) => prev.map((it) => (it.id === id ? { ...it, ...p } : it)));
  }, []);

  const startRef = useRef(null);
  const pump = useCallback(() => {
    while (running.current.size < PARALLEL && queue.current.length) {
      const id = queue.current.shift();
      const job = jobs.current.get(id);
      if (job) startRef.current(id, job);
    }
  }, []);

  const startJob = useCallback((id, job) => {
    const url = `${apiBase}/upload`;
    const xhr = new window.XMLHttpRequest();
    running.current.set(id, xhr);
    const started = Date.now();
    let lastT = started;
    let lastLoaded = 0;
    let speed = 0;
    patch(id, { status: 'uploading', loaded: 0, startedAt: started, error: '' });

    xhr.upload.onprogress = (e) => {
      const now = Date.now();
      if (now - lastT < 200 && e.loaded < e.total) return;
      // e.total counts the multipart envelope too; report progress against the file itself.
      const size = job.file.size;
      const loaded = e.lengthComputable && e.total ? Math.min(size, Math.round((e.loaded / e.total) * size)) : e.loaded;
      const inst = ((loaded - lastLoaded) / Math.max(1, now - lastT)) * 1000;
      speed = speed ? speed * 0.6 + inst * 0.4 : inst;
      lastT = now;
      lastLoaded = loaded;
      patch(id, { loaded, total: size, speed });
    };
    const finish = (p) => {
      running.current.delete(id);
      patch(id, { ...p, finishedAt: Date.now() });
      if (p.status === 'done') onUploadedRef.current?.(job.dest);
      pump();
    };
    xhr.onload = () => {
      let body = null;
      try { body = JSON.parse(xhr.responseText); } catch { /* not JSON (e.g. a proxy error page) */ }
      const ok = xhr.status >= 200 && xhr.status < 300 && body?.status !== 'error' && body?.status !== false;
      if (ok) {
        finish({ status: 'done', loaded: job.file.size, total: job.file.size, speed: 0 });
      } else {
        let msg = body?.message || body?.error;
        if (!msg && xhr.status === 413) msg = 'The server refused a file this large';
        finish({ status: 'failed', error: msg || `Upload failed (HTTP ${xhr.status})` });
      }
    };
    xhr.onerror = () => finish({ status: 'failed', error: 'Network error — the connection dropped' });
    xhr.onabort = () => finish({ status: 'cancelled' });

    const form = new FormData();
    form.append('dest_dir', job.dest);
    form.append('file', job.file, job.file.name);
    xhr.open('POST', url);
    const token = authToken(url);
    if (token) xhr.setRequestHeader('Authorization', `Bearer ${token}`);
    xhr.send(form);
  }, [apiBase, patch, pump]);
  startRef.current = startJob;

  /** add queues files: [{ file, dest, rel }] (rel = path inside a dropped folder). */
  const add = useCallback((entries) => {
    const fresh = entries.map(({ file, dest, rel }) => {
      seq += 1;
      const id = `u${seq}`;
      jobs.current.set(id, { file, dest });
      queue.current.push(id);
      return { id, name: rel || file.name, size: file.size, total: file.size, loaded: 0, dest, status: 'queued', speed: 0, error: '' };
    });
    setItems((prev) => [...prev, ...fresh]);
    pump();
  }, [pump]);

  const cancel = useCallback((id) => {
    const xhr = running.current.get(id);
    if (xhr) {
      xhr.abort();
      return;
    }
    queue.current = queue.current.filter((q) => q !== id);
    patch(id, { status: 'cancelled' });
  }, [patch]);

  const cancelAll = useCallback(() => {
    queue.current.forEach((id) => patch(id, { status: 'cancelled' }));
    queue.current = [];
    running.current.forEach((xhr) => xhr.abort());
  }, [patch]);

  const retry = useCallback((id) => {
    if (!jobs.current.has(id)) return;
    patch(id, { status: 'queued', loaded: 0, error: '', speed: 0 });
    queue.current.push(id);
    pump();
  }, [patch, pump]);

  const clearFinished = useCallback(() => {
    setItems((prev) => {
      const keep = prev.filter((it) => it.status === 'queued' || it.status === 'uploading');
      prev.forEach((it) => { if (!keep.includes(it)) jobs.current.delete(it.id); });
      return keep;
    });
  }, []);

  return { items, add, cancel, cancelAll, retry, clearFinished };
}

/** filesFromDrop reads files (and whole folders) from a drop event. */
export async function filesFromDrop(dataTransfer) {
  const out = [];
  const items = Array.from(dataTransfer.items || []);
  const entries = items.map((it) => (it.webkitGetAsEntry ? it.webkitGetAsEntry() : null)).filter(Boolean);
  if (!entries.length) {
    return Array.from(dataTransfer.files || []).map((file) => ({ file, rel: '' }));
  }
  const readAll = (reader) => new Promise((resolve) => {
    const acc = [];
    const next = () => reader.readEntries((batch) => {
      if (!batch.length) resolve(acc);
      else { acc.push(...batch); next(); }
    }, () => resolve(acc));
    next();
  });
  const walk = async (entry, prefix) => {
    if (entry.isFile) {
      const file = await new Promise((resolve) => entry.file(resolve, () => resolve(null)));
      if (file) out.push({ file, rel: prefix ? `${prefix}/${file.name}` : '' });
    } else if (entry.isDirectory) {
      const children = await readAll(entry.createReader());
      for (const child of children) {
        await walk(child, prefix ? `${prefix}/${entry.name}` : entry.name); // eslint-disable-line no-await-in-loop
      }
    }
  };
  for (const e of entries) {
    await walk(e, ''); // eslint-disable-line no-await-in-loop
  }
  return out;
}
