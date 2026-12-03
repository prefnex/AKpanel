import { useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react';
import { CheckCircle2, Pause, Play, RotateCcw, SkipBack, SkipForward } from 'lucide-react';
import { Button } from '@/components/ui/button';
import { Badge } from '@/components/ui/badge';
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from '@/components/ui/dialog';
import { cn } from '@/lib/utils';

// An animated walk through how one request travels for a network option. A scene has
// nodes placed on a stage (x/y in percent) and steps; each step moves one or more
// "packets" between nodes (or pulses a node that works on its own) with a caption.

const STEP_MS = 3400;
const MOVE_MS = 1300;

const reducedMotion = () => typeof window !== 'undefined' && window.matchMedia?.('(prefers-reduced-motion: reduce)').matches;

const PACKET_TONE = {
  query: 'bg-primary text-primary-foreground',
  answer: 'bg-success text-white',
  sync: 'bg-warning text-black',
  fail: 'bg-destructive text-white',
};

function Packet({ from, to, label, kind = 'query' }) {
  const ref = useRef(null);
  useLayoutEffect(() => {
    const el = ref.current;
    if (!el?.animate) return undefined;
    const a = el.animate(
      [
        { left: `${from.x}%`, top: `${from.y}%`, opacity: 0 },
        { opacity: 1, offset: 0.12 },
        { left: `${to.x}%`, top: `${to.y}%`, opacity: 1 },
      ],
      { duration: reducedMotion() ? 0 : MOVE_MS, fill: 'forwards', easing: 'cubic-bezier(.45,.05,.35,1)' },
    );
    return () => a.cancel();
  }, [from, to]);
  return (
    <div ref={ref} className="pointer-events-none absolute z-20 -translate-x-1/2 -translate-y-1/2" style={{ left: `${to.x}%`, top: `${to.y}%` }}>
      <div className="flex flex-col items-center gap-1">
        <span className={cn('h-3 w-3 rounded-full shadow-[0_0_0_4px_hsl(var(--background))]', PACKET_TONE[kind]?.split(' ')[0])} />
        {label && <span className={cn('whitespace-nowrap rounded-full px-2 py-0.5 text-[10px] font-medium shadow', PACKET_TONE[kind])}>{label}</span>}
      </div>
    </div>
  );
}

function Pulse({ at, label }) {
  return (
    <div className="pointer-events-none absolute z-20 -translate-x-1/2 -translate-y-1/2" style={{ left: `${at.x}%`, top: `${at.y}%` }}>
      <span className="absolute left-1/2 top-1/2 h-24 w-24 -translate-x-1/2 -translate-y-1/2 animate-ping rounded-full border-2 border-primary/60 motion-reduce:animate-none" />
      {label && <span className="absolute left-1/2 top-9 -translate-x-1/2 whitespace-nowrap rounded-full bg-primary px-2 py-0.5 text-[10px] font-medium text-primary-foreground shadow">{label}</span>}
    </div>
  );
}

function Stage({ scene, step, run }) {
  const s = scene.steps[step] || {};
  const moves = s.moves || [];
  const active = new Set([...(s.highlight || []), ...moves.flatMap(([a, b]) => [a, b])]);
  const down = new Set(s.down || []);
  const links = useMemo(() => {
    const seen = new Map();
    scene.steps.forEach((st) => (st.moves || []).forEach(([a, b]) => {
      if (a === b) return;
      const k = [a, b].sort().join('|');
      if (!seen.has(k)) seen.set(k, [a, b]);
    }));
    return [...seen.values()];
  }, [scene]);
  const onNow = new Set(moves.filter(([a, b]) => a !== b).map(([a, b]) => [a, b].sort().join('|')));
  const N = scene.nodes;

  return (
    <div className="relative h-72 w-full overflow-hidden rounded-xl border bg-gradient-to-br from-muted/40 to-background">
      <svg className="absolute inset-0 h-full w-full" viewBox="0 0 100 100" preserveAspectRatio="none" aria-hidden="true">
        {links.map(([a, b]) => {
          const on = onNow.has([a, b].sort().join('|'));
          return (
            <line key={`${a}-${b}`} x1={N[a].x} y1={N[a].y} x2={N[b].x} y2={N[b].y}
              vectorEffect="non-scaling-stroke" strokeDasharray={on ? '0' : '4 4'}
              className={cn('transition-all duration-300', on ? 'stroke-primary' : 'stroke-border')} strokeWidth={on ? 2 : 1.25} />
          );
        })}
      </svg>
      {Object.entries(N).map(([id, n]) => {
        const Icon = n.icon;
        const isDown = down.has(id);
        return (
          <div key={id} className="absolute z-10 -translate-x-1/2 -translate-y-1/2" style={{ left: `${n.x}%`, top: `${n.y}%` }}>
            <div className={cn(
              'flex w-32 flex-col items-center rounded-lg border bg-card px-2 py-1.5 text-center shadow-sm transition-all duration-300',
              active.has(id) && !isDown && 'scale-105 border-primary ring-2 ring-primary/30',
              isDown && 'border-destructive opacity-70 ring-2 ring-destructive/30',
              !active.has(id) && !isDown && 'opacity-80',
            )}>
              {Icon && <Icon className={cn('h-4 w-4', isDown ? 'text-destructive' : active.has(id) ? 'text-primary' : 'text-muted-foreground')} />}
              <p className="mt-0.5 text-[11px] font-semibold leading-tight">{n.label}</p>
              {(isDown ? 'down' : n.sub) && <p className={cn('text-[9.5px] leading-tight', isDown ? 'text-destructive' : 'text-muted-foreground')}>{isDown ? 'not answering' : n.sub}</p>}
            </div>
          </div>
        );
      })}
      {moves.map(([a, b], i) => (a === b
        ? <Pulse key={`${run}-${step}-${i}`} at={N[a]} label={(s.labels || [])[i] ?? (i === 0 ? s.label : '')} />
        : <Packet key={`${run}-${step}-${i}`} from={N[a]} to={N[b]} kind={s.kind} label={(s.labels || [])[i] ?? (i === 0 ? s.label : '')} />
      ))}
    </div>
  );
}

/**
 * FlowExplainer: a modal that plays a scene step by step. When onConfirm is given the
 * footer offers "I understand, turn it on" (an option is only turned on from here the
 * first time, so it is always understood first).
 */
export default function FlowExplainer({ scene, open, onOpenChange, onConfirm, confirmLabel = 'I understand — use this', unavailable }) {
  const [step, setStep] = useState(0);
  const [playing, setPlaying] = useState(true);
  const [run, setRun] = useState(0);
  const total = scene?.steps.length || 0;

  useEffect(() => { if (open) { setStep(0); setPlaying(true); setRun((r) => r + 1); } }, [open, scene?.id]);
  useEffect(() => {
    if (!open || !playing) return undefined;
    if (step >= total - 1) { const t = setTimeout(() => setPlaying(false), STEP_MS); return () => clearTimeout(t); }
    const t = setTimeout(() => setStep((x) => x + 1), STEP_MS);
    return () => clearTimeout(t);
  }, [open, playing, step, total]);

  if (!scene) return null;
  const go = (i) => { setStep(Math.max(0, Math.min(total - 1, i))); setRun((r) => r + 1); };
  const cur = scene.steps[step];

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="max-h-[92vh] overflow-y-auto sm:max-w-4xl">
        <DialogHeader>
          <DialogTitle className="flex flex-wrap items-center gap-2">
            {scene.title}
            {unavailable && <Badge variant="warning">Not available yet</Badge>}
          </DialogTitle>
          <DialogDescription>{scene.intro}</DialogDescription>
        </DialogHeader>

        <Stage scene={scene} step={step} run={run} />

        <div className="flex items-start gap-3 rounded-lg border bg-muted/30 p-3">
          <span className="flex h-6 w-6 shrink-0 items-center justify-center rounded-full bg-primary text-xs font-bold text-primary-foreground">{step + 1}</span>
          <p className="min-h-[2.5rem] text-sm leading-relaxed">{cur.text}</p>
        </div>

        <div className="flex flex-wrap items-center gap-2">
          <Button size="sm" variant="outline" onClick={() => go(step - 1)} disabled={step === 0} aria-label="Previous step"><SkipBack /></Button>
          {playing
            ? <Button size="sm" variant="outline" onClick={() => setPlaying(false)}><Pause />Pause</Button>
            : step >= total - 1
              ? <Button size="sm" variant="outline" onClick={() => { go(0); setPlaying(true); }}><RotateCcw />Replay</Button>
              : <Button size="sm" variant="outline" onClick={() => setPlaying(true)}><Play />Play</Button>}
          <Button size="sm" variant="outline" onClick={() => go(step + 1)} disabled={step >= total - 1} aria-label="Next step"><SkipForward /></Button>
          <div className="ml-2 flex flex-1 gap-1">
            {scene.steps.map((_, i) => (
              <button key={i} type="button" onClick={() => go(i)} aria-label={`Step ${i + 1}`}
                className={cn('h-1.5 flex-1 rounded-full transition-colors', i <= step ? 'bg-primary' : 'bg-muted')} />
            ))}
          </div>
        </div>

        {scene.roles?.length > 0 && (
          <div className="space-y-1.5">
            <p className="text-xs font-semibold text-muted-foreground">Who does what</p>
            <div className="divide-y rounded-lg border text-sm">
              {scene.roles.map(([who, does]) => (
                <div key={who} className="grid gap-1 px-3 py-2 sm:grid-cols-[11rem_1fr]">
                  <span className="font-medium">{who}</span>
                  <span className="text-muted-foreground">{does}</span>
                </div>
              ))}
            </div>
          </div>
        )}
        {scene.notes?.length > 0 && (
          <ul className="space-y-1 text-xs text-muted-foreground">
            {scene.notes.map((n) => <li key={n} className="flex gap-1.5"><CheckCircle2 className="mt-0.5 h-3.5 w-3.5 shrink-0 text-primary" />{n}</li>)}
          </ul>
        )}

        <DialogFooter>
          <Button variant="ghost" onClick={() => onOpenChange(false)}>Close</Button>
          {onConfirm && !unavailable && <Button onClick={() => { onConfirm(); onOpenChange(false); }}><CheckCircle2 />{confirmLabel}</Button>}
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
