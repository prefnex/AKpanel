import { useCallback, useEffect, useRef, useState } from 'react';
import { Terminal } from '@xterm/xterm';
import { FitAddon } from '@xterm/addon-fit';
import { WebLinksAddon } from '@xterm/addon-web-links';
import { SearchAddon } from '@xterm/addon-search';
import '@xterm/xterm/css/xterm.css';
import {
  Maximize2, Minimize2, Minus, Plus, RotateCw, Search, ShieldCheck, SquareTerminal, X,
} from 'lucide-react';
import { Button } from '@/components/ui/button';
import { Input } from '@/components/ui/input';
import PageHeader from '@/components/app/PageHeader';
import { cn } from '@/lib/utils';

const DARK = { background: '#0b0d12', foreground: '#e4e4e7', cursor: '#a5b4fc', selectionBackground: '#3f3f4680' };
const LIGHT = { background: '#fafafa', foreground: '#18181b', cursor: '#4f46e5', selectionBackground: '#a5b4fc66', black: '#18181b', white: '#71717a', brightWhite: '#3f3f46' };

const isDark = () => document.documentElement.classList.contains('dark');

/** One terminal session bound to a WebSocket. */
function TermView({ active, fontSize, onTitle, onState, registerSearch }) {
  const box = useRef(null);
  const term = useRef(null);
  const fit = useRef(null);
  const ws = useRef(null);
  const [nonce, setNonce] = useState(0);

  const connect = useCallback(() => {
    const t = term.current;
    if (!t) return;
    onState('connecting');
    const token = localStorage.getItem('ak_token');
    const proto = window.location.protocol === 'https:' ? 'wss' : 'ws';
    // The cookie authenticates; the stored token rides as a subprotocol for browsers that block it.
    const sock = new WebSocket(`${proto}://${window.location.host}/api/terminal/ws`, token ? [`akpanel.token.${token}`] : []);
    sock.binaryType = 'arraybuffer';
    let ended = false; // the server said why it is closing

    ws.current = sock;
    sock.onopen = () => {
      onState('open');
      sock.send(JSON.stringify({ t: 'r', c: t.cols, r: t.rows }));
      t.focus();
    };
    sock.onmessage = (e) => {
      if (typeof e.data === 'string') {
        try {
          const m = JSON.parse(e.data);
          if (['exit', 'timeout', 'error'].includes(m.t)) ended = true;
          if (m.t === 'exit') { t.writeln('\r\n\x1b[2m[shell ended — press Reconnect for a new one]\x1b[0m'); sock.close(); }
          if (m.t === 'timeout') t.writeln('\r\n\x1b[33m[closed after 30 minutes without input]\x1b[0m');
          if (m.t === 'error') t.writeln(`\r\n\x1b[31m${m.d}\x1b[0m`);
        } catch { /* not JSON */ }
        return;
      }
      t.write(new Uint8Array(e.data));
    };
    sock.onclose = (e) => {
      onState('closed');
      if (!ended && e.code === 1006 && !e.wasClean) t.writeln('\r\n\x1b[31m[connection lost or refused — sign in again if your session expired]\x1b[0m');
    };
  }, [onState]);

  useEffect(() => {
    const t = new Terminal({
      fontFamily: 'ui-monospace, "JetBrains Mono", "Cascadia Code", Menlo, monospace',
      fontSize, cursorBlink: true, scrollback: 10000, allowProposedApi: true,
      theme: isDark() ? DARK : LIGHT,
    });
    const f = new FitAddon();
    const search = new SearchAddon();
    t.loadAddon(f);
    t.loadAddon(new WebLinksAddon());
    t.loadAddon(search);
    t.open(box.current);
    f.fit();
    term.current = t;
    fit.current = f;
    registerSearch(search);
    t.onData((d) => ws.current?.readyState === WebSocket.OPEN && ws.current.send(JSON.stringify({ t: 'i', d })));
    t.onResize(({ cols, rows }) => ws.current?.readyState === WebSocket.OPEN && ws.current.send(JSON.stringify({ t: 'r', c: cols, r: rows })));
    t.onTitleChange((title) => onTitle(title));
    const ro = new ResizeObserver(() => { try { f.fit(); } catch { /* hidden */ } });
    ro.observe(box.current);
    const themeObs = new window.MutationObserver(() => { t.options.theme = isDark() ? DARK : LIGHT; });
    themeObs.observe(document.documentElement, { attributes: true, attributeFilter: ['class'] });
    const ping = setInterval(() => ws.current?.readyState === WebSocket.OPEN && ws.current.send('{"t":"p"}'), 25000);
    connect();
    return () => {
      clearInterval(ping);
      ro.disconnect();
      themeObs.disconnect();
      ws.current?.close();
      t.dispose();
    };
  }, [nonce]); // eslint-disable-line react-hooks/exhaustive-deps

  useEffect(() => { if (term.current) { term.current.options.fontSize = fontSize; try { fit.current.fit(); } catch { /* hidden */ } } }, [fontSize]);
  useEffect(() => { if (active) { try { fit.current?.fit(); } catch { /* hidden */ } term.current?.focus(); } }, [active]);

  return (
    <div className={cn('absolute inset-0 p-2', !active && 'invisible')}>
      <div ref={box} className="h-full w-full" />
      {active && <button type="button" className="sr-only" onClick={() => setNonce((n) => n + 1)} data-reconnect>Reconnect</button>}
    </div>
  );
}

let nextID = 1;

export default function TerminalPage() {
  const [tabs, setTabs] = useState(() => [{ id: nextID++, title: 'root', state: 'connecting' }]);
  const [active, setActive] = useState(tabs[0].id);
  const [fontSize, setFontSize] = useState(() => Number(localStorage.getItem('ak_term_font')) || 14);
  const [full, setFull] = useState(false);
  const [query, setQuery] = useState('');
  const searches = useRef({});
  const wrap = useRef(null);
  useEffect(() => { localStorage.setItem('ak_term_font', String(fontSize)); }, [fontSize]);

  const update = (id, patch) => setTabs((ts) => ts.map((t) => (t.id === id ? { ...t, ...patch } : t)));
  const add = () => { const id = nextID++; setTabs((ts) => [...ts, { id, title: 'root', state: 'connecting' }]); setActive(id); };
  const close = (id) => setTabs((ts) => {
    const rest = ts.filter((t) => t.id !== id);
    if (!rest.length) { const n = { id: nextID++, title: 'root', state: 'connecting' }; setActive(n.id); return [n]; }
    if (id === active) setActive(rest[rest.length - 1].id);
    return rest;
  });
  const reconnect = () => wrap.current?.querySelector('[data-reconnect]')?.click();
  const current = tabs.find((t) => t.id === active);

  return (
    <div className={cn('flex flex-col gap-4', full ? 'fixed inset-0 z-50 bg-background p-3' : 'h-[calc(100vh-8rem)]')}>
      {!full && (
        <PageHeader
          title="Terminal"
          description="A root shell on this server. Full-screen programs, tab completion and Ctrl+C work as over SSH."
        >
          <p className="flex items-center gap-1.5 text-xs text-muted-foreground"><ShieldCheck className="h-3.5 w-3.5" />Root only · closes after 30 minutes without input · every session is logged (who, from where, how long)</p>
        </PageHeader>
      )}
      <div className="flex min-h-0 flex-1 flex-col overflow-hidden rounded-lg border bg-card">
        <div className="flex items-center gap-1 border-b px-2 py-1.5">
          <div className="flex min-w-0 flex-1 items-center gap-1 overflow-x-auto">
            {tabs.map((t) => (
              <div key={t.id} className={cn('group flex shrink-0 items-center gap-1.5 rounded-md px-2 py-1 text-xs', t.id === active ? 'bg-muted font-medium' : 'text-muted-foreground hover:bg-muted/60')}>
                <button type="button" onClick={() => setActive(t.id)} className="flex items-center gap-1.5">
                  <span className={cn('h-1.5 w-1.5 rounded-full', t.state === 'open' ? 'bg-success' : t.state === 'connecting' ? 'bg-warning' : 'bg-muted-foreground')} />
                  <SquareTerminal className="h-3.5 w-3.5" /><span className="max-w-40 truncate">{t.title}</span>
                </button>
                <button type="button" onClick={() => close(t.id)} className="rounded opacity-60 hover:opacity-100" aria-label="Close tab"><X className="h-3 w-3" /></button>
              </div>
            ))}
            <Button size="icon" variant="ghost" className="h-7 w-7 shrink-0" onClick={add} aria-label="New tab"><Plus className="h-4 w-4" /></Button>
          </div>
          <div className="flex shrink-0 items-center gap-1">
            <div className="relative hidden sm:block">
              <Search className="pointer-events-none absolute left-2 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-muted-foreground" />
              <Input value={query} onChange={(e) => { setQuery(e.target.value); searches.current[active]?.findNext(e.target.value); }} onKeyDown={(e) => { if (e.key === 'Enter') searches.current[active]?.findNext(query); }} placeholder="Find" className="h-7 w-36 pl-7 text-xs" />
            </div>
            <Button size="icon" variant="ghost" className="h-7 w-7" onClick={() => setFontSize((s) => Math.max(10, s - 1))} aria-label="Smaller text"><Minus className="h-3.5 w-3.5" /></Button>
            <span className="w-6 text-center text-xs tabular-nums text-muted-foreground">{fontSize}</span>
            <Button size="icon" variant="ghost" className="h-7 w-7" onClick={() => setFontSize((s) => Math.min(24, s + 1))} aria-label="Larger text"><Plus className="h-3.5 w-3.5" /></Button>
            <Button size="sm" variant="ghost" className="h-7" onClick={reconnect} disabled={current?.state === 'open'}><RotateCw className="h-3.5 w-3.5" />Reconnect</Button>
            <Button size="icon" variant="ghost" className="h-7 w-7" onClick={() => setFull((f) => !f)} aria-label={full ? 'Exit full screen' : 'Full screen'}>{full ? <Minimize2 className="h-3.5 w-3.5" /> : <Maximize2 className="h-3.5 w-3.5" />}</Button>
          </div>
        </div>
        <div ref={wrap} className="relative min-h-0 flex-1" style={{ background: isDark() ? DARK.background : LIGHT.background }}>
          {tabs.map((t) => (
            <TermView
              key={t.id}
              active={t.id === active}
              fontSize={fontSize}
              onTitle={(title) => update(t.id, { title: title || 'root' })}
              onState={(state) => update(t.id, { state })}
              registerSearch={(s) => { searches.current[t.id] = s; }}
            />
          ))}
        </div>
      </div>
    </div>
  );
}
