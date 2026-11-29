import { useState } from 'react';
import { CheckCircle2, ChevronDown, ChevronUp, Loader2, RotateCcw, UploadCloud, X, XCircle } from 'lucide-react';
import { Button } from '@/components/ui/button';
import { cn } from '@/lib/utils';
import { humanDuration, humanSize } from './fileUtils';

function Row({ it, onCancel, onRetry }) {
  const pct = it.total ? Math.min(100, Math.round((it.loaded / it.total) * 100)) : 0;
  const eta = it.speed > 0 ? (it.total - it.loaded) / it.speed : NaN;
  return (
    <div className="space-y-1.5 px-3 py-2.5">
      <div className="flex items-center gap-2">
        {it.status === 'done' && <CheckCircle2 className="h-4 w-4 shrink-0 text-success" />}
        {it.status === 'failed' && <XCircle className="h-4 w-4 shrink-0 text-destructive" />}
        {it.status === 'cancelled' && <XCircle className="h-4 w-4 shrink-0 text-muted-foreground" />}
        {it.status === 'uploading' && <Loader2 className="h-4 w-4 shrink-0 animate-spin text-primary" />}
        {it.status === 'queued' && <UploadCloud className="h-4 w-4 shrink-0 text-muted-foreground" />}
        <span className="min-w-0 flex-1 truncate text-xs font-medium" title={it.name}>{it.name}</span>
        {(it.status === 'uploading' || it.status === 'queued') && (
          <button type="button" onClick={() => onCancel(it.id)} className="rounded p-0.5 text-muted-foreground hover:bg-muted hover:text-foreground" aria-label="Cancel upload"><X className="h-3.5 w-3.5" /></button>
        )}
        {(it.status === 'failed' || it.status === 'cancelled') && (
          <button type="button" onClick={() => onRetry(it.id)} className="rounded p-0.5 text-muted-foreground hover:bg-muted hover:text-foreground" aria-label="Retry upload"><RotateCcw className="h-3.5 w-3.5" /></button>
        )}
      </div>
      {(it.status === 'uploading' || it.status === 'queued') && (
        <div className="h-1.5 overflow-hidden rounded-full bg-muted">
          <div className="h-full rounded-full bg-primary transition-[width] duration-200" style={{ width: `${it.status === 'queued' ? 0 : pct}%` }} />
        </div>
      )}
      <div className="flex justify-between gap-2 text-[11px] text-muted-foreground">
        {it.status === 'uploading' && (
          <>
            <span className="tabular">{pct}% · {humanSize(it.loaded)} of {humanSize(it.total)}</span>
            <span className="tabular">{it.speed > 0 ? `${humanSize(it.speed)}/s · ${humanDuration(eta)} left` : 'starting…'}</span>
          </>
        )}
        {it.status === 'queued' && <span>Waiting · {humanSize(it.total)}</span>}
        {it.status === 'done' && <span>Uploaded · {humanSize(it.size)}{it.finishedAt && it.startedAt && it.finishedAt - it.startedAt > 1500 ? ` in ${humanDuration((it.finishedAt - it.startedAt) / 1000)}` : ''}</span>}
        {it.status === 'cancelled' && <span>Cancelled</span>}
        {it.status === 'failed' && <span className="text-destructive">{it.error}</span>}
      </div>
    </div>
  );
}

/** UploadPanel: floating list of uploads with live progress, speed and ETA. */
export default function UploadPanel({ uploads }) {
  const [open, setOpen] = useState(true);
  const { items } = uploads;
  if (!items.length) return null;
  const active = items.filter((i) => i.status === 'uploading' || i.status === 'queued');
  const done = items.filter((i) => i.status === 'done').length;
  const failed = items.filter((i) => i.status === 'failed').length;
  const totalBytes = active.reduce((a, i) => a + (i.total || 0), 0);
  const sentBytes = active.reduce((a, i) => a + (i.loaded || 0), 0);
  const speed = active.reduce((a, i) => a + (i.status === 'uploading' ? i.speed || 0 : 0), 0);
  const pct = totalBytes ? Math.round((sentBytes / totalBytes) * 100) : 100;

  return (
    <div className="fixed bottom-4 right-4 z-50 w-[22rem] max-w-[calc(100vw-2rem)] overflow-hidden rounded-xl border bg-popover text-popover-foreground shadow-2xl">
      <div className="flex items-center gap-2 border-b px-3 py-2.5">
        {active.length ? <Loader2 className="h-4 w-4 animate-spin text-primary" /> : failed ? <XCircle className="h-4 w-4 text-destructive" /> : <CheckCircle2 className="h-4 w-4 text-success" />}
        <div className="min-w-0 flex-1">
          <p className="text-sm font-medium">
            {active.length ? `Uploading ${active.length} ${active.length === 1 ? 'file' : 'files'} · ${pct}%` : `${done} uploaded${failed ? `, ${failed} failed` : ''}`}
          </p>
          {active.length > 0 && <p className="text-[11px] text-muted-foreground tabular">{humanSize(sentBytes)} of {humanSize(totalBytes)}{speed > 0 ? ` · ${humanSize(speed)}/s` : ''}</p>}
        </div>
        <button type="button" onClick={() => setOpen((o) => !o)} className="rounded p-1 text-muted-foreground hover:bg-muted" aria-label={open ? 'Collapse' : 'Expand'}>
          {open ? <ChevronDown className="h-4 w-4" /> : <ChevronUp className="h-4 w-4" />}
        </button>
        {!active.length && (
          <button type="button" onClick={uploads.clearFinished} className="rounded p-1 text-muted-foreground hover:bg-muted" aria-label="Close"><X className="h-4 w-4" /></button>
        )}
      </div>
      {active.length > 0 && (
        <div className="h-1 bg-muted"><div className="h-full bg-primary transition-[width] duration-200" style={{ width: `${pct}%` }} /></div>
      )}
      {open && (
        <>
          <div className={cn('max-h-72 divide-y overflow-y-auto')}>
            {items.slice().reverse().map((it) => <Row key={it.id} it={it} onCancel={uploads.cancel} onRetry={uploads.retry} />)}
          </div>
          <div className="flex justify-end gap-2 border-t px-3 py-2">
            {active.length > 0 && <Button size="sm" variant="ghost" onClick={uploads.cancelAll}>Cancel all</Button>}
            {items.length > active.length && <Button size="sm" variant="ghost" onClick={uploads.clearFinished}>Clear finished</Button>}
          </div>
        </>
      )}
    </div>
  );
}
