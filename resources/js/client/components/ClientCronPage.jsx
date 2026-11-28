import { useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { toast } from 'sonner';
import { Clock, Loader2, Plus, Terminal, Trash2 } from 'lucide-react';
import { Button } from '@/components/ui/button';
import { Badge } from '@/components/ui/badge';
import { Card } from '@/components/ui/card';
import { Input } from '@/components/ui/input';
import { Label } from '@/components/ui/label';
import { Switch } from '@/components/ui/switch';
import { Skeleton } from '@/components/ui/skeleton';
import { Textarea } from '@/components/ui/textarea';
import {
  Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle,
} from '@/components/ui/dialog';
import PageHeader from '@/components/app/PageHeader';
import EmptyState from '@/components/app/EmptyState';
import ConfirmDialog from '@/components/app/ConfirmDialog';
import { api } from '@/lib/api';
import { cn } from '@/lib/utils';

const PRESETS = [
  ['*/5 * * * *', 'Every 5 minutes'],
  ['*/15 * * * *', 'Every 15 minutes'],
  ['0 * * * *', 'Every hour'],
  ['0 3 * * *', 'Daily at 03:00'],
  ['0 3 * * 0', 'Weekly (Sunday 03:00)'],
  ['0 3 1 * *', 'Monthly (1st, 03:00)'],
];

function describe(expr) {
  const hit = PRESETS.find(([e]) => e === expr.trim());
  if (hit) return hit[1];
  const [m, h, dom, mon, dow] = expr.trim().split(/\s+/);
  if ([m, h, dom, mon, dow].some((x) => x === undefined)) return 'Invalid schedule';
  if (dom === '*' && mon === '*' && dow === '*' && /^\d+$/.test(m) && /^\d+$/.test(h)) return `Daily at ${h.padStart(2, '0')}:${m.padStart(2, '0')}`;
  if (m.startsWith('*/') && h === '*') return `Every ${m.slice(2)} minutes`;
  return 'Custom schedule';
}

export default function ClientCronPage({ username }) {
  const qc = useQueryClient();
  const [adding, setAdding] = useState(false);
  const [form, setForm] = useState({ schedule: '0 3 * * *', command: '', description: '' });
  const [deleting, setDeleting] = useState(null);

  const crons = useQuery({ queryKey: ['client', 'cron'], queryFn: () => api.get('/api/client/cron').then((r) => r.data || r.cron_jobs || []) });
  const refresh = () => qc.invalidateQueries({ queryKey: ['client', 'cron'] });
  const create = useMutation({
    mutationFn: () => api.post('/api/client/cron/create', form),
    onSuccess: () => { toast.success('Cron job scheduled'); setAdding(false); setForm({ schedule: '0 3 * * *', command: '', description: '' }); refresh(); },
    onError: (e) => toast.error(e.message),
  });
  const toggle = useMutation({
    mutationFn: (id) => api.post('/api/client/cron/toggle', { id }),
    onSuccess: refresh,
    onError: (e) => toast.error(e.message),
  });

  return (
    <div className="space-y-6">
      <PageHeader
        title="Cron jobs"
        description={`Run commands on a schedule as ${username || 'your account'} — Laravel's scheduler, WordPress cron, cleanup scripts.`}
        actions={<Button onClick={() => setAdding(true)}><Plus />New cron job</Button>}
      />

      {crons.isLoading ? <Skeleton className="h-40" /> : !(crons.data || []).length ? (
        <EmptyState icon={Clock} title="No cron jobs" description='For Laravel: "php ~/domains/example.com/artisan schedule:run" every minute.' action={<Button size="sm" onClick={() => setAdding(true)}><Plus />New cron job</Button>} />
      ) : (
        <Card className="divide-y">
          {crons.data.map((job) => (
            <div key={job.id} className={cn('flex flex-col gap-3 p-4 sm:flex-row sm:items-center', !job.is_enabled && 'opacity-60')}>
              <div className="flex min-w-0 flex-1 items-start gap-3">
                <div className="mt-0.5 flex h-9 w-9 shrink-0 items-center justify-center rounded-lg border bg-muted/40"><Terminal className="h-4 w-4 text-muted-foreground" /></div>
                <div className="min-w-0 space-y-1">
                  <div className="flex flex-wrap items-center gap-2">
                    <span className="text-sm font-medium">{job.description || describe(job.schedule)}</span>
                    <Badge variant="outline" className="font-mono">{job.schedule}</Badge>
                    {!job.is_enabled && <Badge variant="muted">Paused</Badge>}
                  </div>
                  <code className="block truncate rounded bg-muted/60 px-2 py-1 font-mono text-xs">{job.command}</code>
                </div>
              </div>
              <div className="flex items-center gap-2">
                <Switch checked={!!job.is_enabled} onCheckedChange={() => toggle.mutate(job.id)} aria-label="Enabled" />
                <Button variant="ghost" size="icon" className="h-8 w-8 text-muted-foreground hover:text-destructive" onClick={() => setDeleting(job)} aria-label="Delete"><Trash2 className="h-4 w-4" /></Button>
              </div>
            </div>
          ))}
        </Card>
      )}

      <Dialog open={adding} onOpenChange={setAdding}>
        <DialogContent className="sm:max-w-lg">
          <DialogHeader>
            <DialogTitle>New cron job</DialogTitle>
            <DialogDescription>Times are in the server's time zone. Output is discarded unless your command writes it to a file.</DialogDescription>
          </DialogHeader>
          <form onSubmit={(e) => { e.preventDefault(); create.mutate(); }} className="space-y-3">
            <div className="space-y-1.5">
              <Label>When</Label>
              <div className="flex flex-wrap gap-1.5">
                {PRESETS.map(([expr, label]) => (
                  <button type="button" key={expr} onClick={() => setForm({ ...form, schedule: expr })}
                    className={cn('rounded-md border px-2 py-1 text-xs', form.schedule === expr ? 'border-primary bg-primary/10 text-primary' : 'hover:bg-muted')}
                  >
                    {label}
                  </button>
                ))}
              </div>
              <Input value={form.schedule} onChange={(e) => setForm({ ...form, schedule: e.target.value })} className="font-mono" placeholder="* * * * *" required />
              <p className="text-xs text-muted-foreground">minute · hour · day of month · month · day of week — {describe(form.schedule)}</p>
            </div>
            <div className="space-y-1.5">
              <Label htmlFor="c-cmd">Command</Label>
              <Textarea id="c-cmd" rows={2} value={form.command} onChange={(e) => setForm({ ...form, command: e.target.value })} className="font-mono text-xs" placeholder="php ~/domains/example.com/artisan schedule:run" required />
            </div>
            <div className="space-y-1.5">
              <Label htmlFor="c-desc">Label <span className="font-normal text-muted-foreground">(optional)</span></Label>
              <Input id="c-desc" value={form.description} onChange={(e) => setForm({ ...form, description: e.target.value })} placeholder="Laravel scheduler" />
            </div>
            <DialogFooter className="pt-2">
              <Button type="button" variant="outline" onClick={() => setAdding(false)}>Cancel</Button>
              <Button type="submit" disabled={create.isPending || !form.command.trim()}>{create.isPending && <Loader2 className="animate-spin" />}Schedule</Button>
            </DialogFooter>
          </form>
        </DialogContent>
      </Dialog>

      <ConfirmDialog
        open={!!deleting}
        onOpenChange={(v) => !v && setDeleting(null)}
        title="Delete this cron job?"
        description={deleting?.command}
        actionLabel="Delete"
        onConfirm={async () => {
          try { await api.post('/api/client/cron/delete', { id: deleting.id }); toast.success('Cron job removed'); refresh(); } catch (e) { toast.error(e.message); }
          setDeleting(null);
        }}
      />
    </div>
  );
}
