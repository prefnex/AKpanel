import { useEffect, useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { toast } from 'sonner';
import { ArrowUpCircle, CheckCircle2, ExternalLink, RefreshCw, Save, ServerCog, TriangleAlert } from 'lucide-react';
import { Button } from '@/components/ui/button';
import { Badge } from '@/components/ui/badge';
import { Card } from '@/components/ui/card';
import { Input } from '@/components/ui/input';
import { Label } from '@/components/ui/label';
import { Skeleton } from '@/components/ui/skeleton';
import { Switch } from '@/components/ui/switch';
import PageHeader from '@/components/app/PageHeader';
import ConfirmDialog from '@/components/app/ConfirmDialog';
import SegmentedControl from '@/components/app/SegmentedControl';
import { api } from '@/lib/api';
import AdminTask from './AdminTask';

const MODES = [
  { value: 'auto', label: 'Install automatically' },
  { value: 'notify', label: 'Notify only' },
  { value: 'off', label: 'Off' },
];

function when(ts) {
  if (!ts) return 'never';
  return new Date(ts * 1000).toLocaleString();
}

export default function PanelUpdatePage() {
  const qc = useQueryClient();
  const q = useQuery({ queryKey: ['panel-update'], queryFn: () => api.poll('/api/panel-update').then((r) => r.data), refetchInterval: (s) => (s.state.data?.busy || s.state.status === 'error' ? 3000 : 30000) });
  const [taskID, setTaskID] = useState('');
  const [rolloutID, setRolloutID] = useState('');
  const [confirm, setConfirm] = useState(null);
  const [form, setForm] = useState(null);
  const [withNodes, setWithNodes] = useState(false);

  const d = q.data;
  useEffect(() => { if (d && !form) setForm(d.settings); }, [d, form]);
  useEffect(() => { if (d?.task_id && !taskID) setTaskID(d.task_id); }, [d, taskID]);

  const refresh = () => qc.invalidateQueries({ queryKey: ['panel-update'] });
  // The new version comes with its own interface: load it.
  const installed = (t) => {
    refresh();
    if (t?.status === 'completed') {
      toast.success('Update installed. Loading the new version…');
      setTimeout(() => window.location.reload(), 2500);
    }
  };
  const op = useMutation({
    mutationFn: ({ name, body }) => api.post(`/api/panel-update/${name}`, body || {}),
    onSuccess: (r, v) => {
      if (r.data?.task_id) {
        if (v.name === 'cluster') setRolloutID(r.data.task_id); else setTaskID(r.data.task_id);
      } else if (r.message) toast.success(r.message);
      refresh();
    },
    onError: (e) => toast.error(e.message, { duration: 12000 }),
  });

  // The panel restarts during an install: keep what is on screen until it answers again.
  if (q.isError && !d) return <Card className="p-6 text-sm text-destructive">{q.error.message}</Card>;
  if (!d || !form) return <Skeleton className="h-96" />;

  const latest = d.latest;
  const primary = d.role === 'primary';
  const behind = (d.nodes || []).filter((n) => n.version !== d.current);
  const busy = op.isPending || d.busy;

  return (
    <div className="space-y-6">
      <PageHeader
        title="AKpanel updates"
        description="New releases are checked every 5 minutes. Installing one verifies its checksum, keeps the current version, restarts the panel and rolls back by itself if the new version does not come up."
        actions={<Button variant="outline" onClick={() => op.mutate({ name: 'check' })} disabled={op.isPending}><RefreshCw />Check now</Button>}
      />

      <AdminTask id={taskID} onDone={installed} />

      <Card className="space-y-4 p-5">
        <div className="flex flex-wrap items-center gap-3">
          <div className="min-w-0 flex-1 space-y-1">
            <p className="text-sm text-muted-foreground">Running</p>
            <p className="font-mono text-lg font-semibold">{d.current}</p>
            {d.dev_build && <p className="text-xs text-muted-foreground">A development build: automatic installs are off, a release can still be installed by hand.</p>}
          </div>
          <div className="min-w-0 flex-1 space-y-1">
            <p className="text-sm text-muted-foreground">Latest release</p>
            <p className="flex items-center gap-2 font-mono text-lg font-semibold">
              {latest?.tag || '—'}
              {d.available ? <Badge>Update available</Badge> : latest && !d.dev_build && <Badge variant="secondary"><CheckCircle2 className="h-3 w-3" />Up to date</Badge>}
            </p>
            <p className="text-xs text-muted-foreground">Checked {when(d.checked_at)}</p>
          </div>
          {latest && (d.available || d.dev_build) && (
            <Button onClick={() => setConfirm({ tag: latest.tag })} disabled={busy}><ArrowUpCircle />Install {latest.tag}</Button>
          )}
        </div>
        {d.check_error && <p className="flex items-center gap-2 text-sm text-destructive"><TriangleAlert className="h-4 w-4" />{d.check_error}</p>}
        {d.last && (
          <p className="text-sm text-muted-foreground">
            Last install: <span className="font-mono">{d.last.from || '?'} → {d.last.tag || '?'}</span>{' '}
            {d.last.status === 'ok' ? <span className="text-success">succeeded</span>
              : d.last.status === 'rolled_back' ? <span className="text-warning">rolled back</span>
                : <span className="text-destructive">failed</span>}
            {d.last.error && <> — {d.last.error}</>} · {when(d.last.finished)}
          </p>
        )}
        {latest?.notes && (
          <div className="space-y-2">
            <div className="flex items-center gap-2">
              <p className="text-sm font-medium">Release notes — {latest.name || latest.tag}</p>
              {latest.url && <a href={latest.url} target="_blank" rel="noreferrer" className="text-xs text-primary hover:underline"><ExternalLink className="inline h-3 w-3" /> GitHub</a>}
            </div>
            <pre className="max-h-80 overflow-auto whitespace-pre-wrap rounded bg-muted/50 p-3 font-sans text-sm leading-relaxed">{latest.notes}</pre>
          </div>
        )}
      </Card>

      <Card className="space-y-4 p-5">
        <div>
          <p className="font-medium">When a new release is published</p>
          <p className="text-sm text-muted-foreground">Automatic installs never retry a release that already failed or rolled back on this server.{d.role === 'node' ? ' This server is a cluster node: the primary updates it.' : ''}</p>
        </div>
        <SegmentedControl value={form.mode} onChange={(mode) => setForm({ ...form, mode })} options={MODES} size="md" />
        {form.mode === 'auto' && (
          <div className="flex flex-wrap items-end gap-4">
            <div className="space-y-1">
              <Label htmlFor="ws">Maintenance window from</Label>
              <Input id="ws" type="time" value={form.window_start || ''} onChange={(e) => setForm({ ...form, window_start: e.target.value })} className="w-32" />
            </div>
            <div className="space-y-1">
              <Label htmlFor="we">to</Label>
              <Input id="we" type="time" value={form.window_end || ''} onChange={(e) => setForm({ ...form, window_end: e.target.value })} className="w-32" />
            </div>
            <p className="pb-2 text-xs text-muted-foreground">Server time. Leave both empty to install any time.</p>
            {primary && (
              <label className="flex items-center gap-2 pb-2 text-sm">
                <Switch checked={!!form.include_nodes} onCheckedChange={(v) => setForm({ ...form, include_nodes: v })} />
                Then update the cluster servers, one at a time
              </label>
            )}
          </div>
        )}
        <Button variant="outline" onClick={() => op.mutate({ name: 'settings', body: form })} disabled={op.isPending}><Save />Save</Button>
      </Card>

      {primary && (
        <Card className="space-y-4 p-5">
          <div className="flex flex-wrap items-center gap-3">
            <div className="min-w-0 flex-1">
              <p className="flex items-center gap-2 font-medium"><ServerCog className="h-4 w-4" />Cluster servers</p>
              <p className="text-sm text-muted-foreground">
                Bring every server to {d.current}: one at a time, database servers of high-availability groups last and only while their partners are online. A server that fails rolls itself back and stops the rollout.
              </p>
            </div>
            <Button variant="outline" onClick={() => op.mutate({ name: 'cluster' })} disabled={busy || d.dev_build || behind.length === 0}>
              <ArrowUpCircle />Update {behind.length} server{behind.length === 1 ? '' : 's'}
            </Button>
          </div>
          <AdminTask id={rolloutID || d.rollout_task || ''} onDone={refresh} />
          <div className="divide-y rounded border text-sm">
            {(d.nodes || []).map((n) => (
              <div key={n.id} className="flex items-center gap-3 px-3 py-2">
                <span className="flex-1 font-medium">{n.name}</span>
                {n.database && <Badge variant="outline">database</Badge>}
                <Badge variant={n.status === 'online' ? 'secondary' : 'destructive'}>{n.status}</Badge>
                <span className={`font-mono ${n.version === d.current ? 'text-muted-foreground' : 'text-warning'}`}>{n.version || '?'}</span>
              </div>
            ))}
            {(d.nodes || []).length === 0 && <p className="px-3 py-2 text-muted-foreground">No other servers.</p>}
          </div>
        </Card>
      )}

      <ConfirmDialog
        open={!!confirm}
        onOpenChange={(o) => !o && setConfirm(null)}
        title={`Install AKpanel ${confirm?.tag}?`}
        description={(
          <span className="space-y-3">
            <span className="block">The panel restarts (about half a minute). Sites, mail and databases keep running. If the new version does not answer, the current one is restored automatically.</span>
            {primary && (d.nodes || []).length > 0 && (
              <label className="flex items-center gap-2 text-sm text-foreground">
                <Switch checked={withNodes} onCheckedChange={setWithNodes} />
                Then update the cluster servers too
              </label>
            )}
          </span>
        )}
        actionLabel="Install"
        destructive={false}
        onConfirm={() => { op.mutate({ name: 'install', body: { tag: confirm.tag, nodes: withNodes } }); setConfirm(null); }}
      />
    </div>
  );
}
