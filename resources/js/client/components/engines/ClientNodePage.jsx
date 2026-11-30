import { useEffect, useMemo, useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { toast } from 'sonner';
import {
  Download, ExternalLink, Hexagon, Loader2, Pencil, Play, Plus, RotateCw, ScrollText, Square, Trash2, X,
} from 'lucide-react';
import { Button } from '@/components/ui/button';
import { Badge } from '@/components/ui/badge';
import { Card } from '@/components/ui/card';
import { Input } from '@/components/ui/input';
import { Label } from '@/components/ui/label';
import { Skeleton } from '@/components/ui/skeleton';
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select';
import {
  Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle,
} from '@/components/ui/dialog';
import {
  Sheet, SheetContent, SheetDescription, SheetHeader, SheetTitle,
} from '@/components/ui/sheet';
import PageHeader from '@/components/app/PageHeader';
import EmptyState from '@/components/app/EmptyState';
import ConfirmDialog from '@/components/app/ConfirmDialog';
import { api } from '@/lib/api';
import { useDomains } from '../domains/shared';
import { TaskProgress } from '../mail/shared';

const NONE = '__none__';

function AppDialog({ value, versions, onClose }) {
  const qc = useQueryClient();
  const domains = useDomains();
  const sites = useMemo(() => (domains.data || []).filter((d) => d.kind !== 'alias'), [domains.data]);
  const [f, setF] = useState({});
  const [env, setEnv] = useState([]);
  useEffect(() => {
    if (!value) return;
    setF({ name: '', domain: '', root: 'apps/', startup: 'server.js', node: versions[0]?.major || '', mode: 'production', ...value });
    setEnv(Object.entries(value.env || {}).map(([k, v]) => ({ k, v })));
  }, [value, versions]);
  const set = (k) => (v) => setF((x) => ({ ...x, [k]: v }));
  const save = useMutation({
    mutationFn: () => api.post('/api/client/node', {
      ...f,
      root: f.root,
      domain: f.domain === NONE ? '' : f.domain,
      env: Object.fromEntries(env.filter((e) => e.k.trim()).map((e) => [e.k.trim(), e.v])),
    }),
    onSuccess: (r) => { toast.success(r.message); qc.invalidateQueries({ queryKey: ['client'] }); onClose(); },
    onError: (e) => toast.error(e.message, { duration: 10000 }),
  });
  const home = value?.root?.match(/^\/home\/[^/]+\//)?.[0];
  return (
    <Dialog open={!!value} onOpenChange={(o) => !o && onClose()}>
      <DialogContent className="max-h-[90vh] overflow-y-auto sm:max-w-xl">
        <DialogHeader>
          <DialogTitle>{value?.id ? `Edit ${value.name}` : 'New Node.js application'}</DialogTitle>
          <DialogDescription>Runs as your account, restarts on failure and is served through the domain you pick. It must listen on the port given in the PORT variable.</DialogDescription>
        </DialogHeader>
        <form onSubmit={(e) => { e.preventDefault(); save.mutate(); }} className="space-y-4">
          <div className="grid gap-3 sm:grid-cols-2">
            <div className="space-y-2">
              <Label htmlFor="na-name">Name</Label>
              <Input id="na-name" value={f.name || ''} onChange={(e) => set('name')(e.target.value)} placeholder="api" required />
            </div>
            <div className="space-y-2">
              <Label>Node.js</Label>
              <Select value={f.node || ''} onValueChange={set('node')}>
                <SelectTrigger><SelectValue placeholder="Version" /></SelectTrigger>
                <SelectContent>{versions.map((v) => <SelectItem key={v.major} value={v.major}>Node.js {v.version}</SelectItem>)}</SelectContent>
              </Select>
            </div>
          </div>
          <div className="space-y-2">
            <Label>Domain</Label>
            <Select value={f.domain || NONE} onValueChange={set('domain')}>
              <SelectTrigger><SelectValue /></SelectTrigger>
              <SelectContent>
                <SelectItem value={NONE}>No domain (background worker)</SelectItem>
                {sites.map((s) => <SelectItem key={s.domain} value={s.domain}>{s.domain}{s.site_type === 'proxy' ? ' · runs an app' : ''}</SelectItem>)}
              </SelectContent>
            </Select>
            <p className="text-xs text-muted-foreground">The domain stops serving its PHP files and shows the application instead (until the app is removed).</p>
          </div>
          <div className="grid gap-3 sm:grid-cols-[1fr_12rem]">
            <div className="space-y-2">
              <Label htmlFor="na-root">Application folder</Label>
              <Input id="na-root" value={home && f.root?.startsWith(home) ? f.root.slice(home.length) : f.root || ''} onChange={(e) => set('root')(e.target.value)} className="font-mono text-xs" required />
            </div>
            <div className="space-y-2">
              <Label htmlFor="na-start">Start with</Label>
              <Input id="na-start" value={f.startup || ''} onChange={(e) => set('startup')(e.target.value)} className="font-mono text-xs" placeholder="server.js or npm:start" required />
            </div>
          </div>
          <p className="-mt-2 text-xs text-muted-foreground">Relative to your home folder. Use <span className="font-mono">npm:start</span> to run a package.json script. A starter file is created if the startup file does not exist yet.</p>
          <div className="space-y-2">
            <Label>Mode</Label>
            <Select value={f.mode || 'production'} onValueChange={set('mode')}>
              <SelectTrigger className="w-48"><SelectValue /></SelectTrigger>
              <SelectContent><SelectItem value="production">Production</SelectItem><SelectItem value="development">Development</SelectItem></SelectContent>
            </Select>
          </div>
          <div className="space-y-2">
            <Label>Environment variables</Label>
            {env.map((e, i) => (
              <div key={i} className="flex gap-2">
                <Input value={e.k} onChange={(ev) => setEnv(env.map((x, j) => (j === i ? { ...x, k: ev.target.value.replace(/[^A-Za-z0-9_]/g, '') } : x)))} placeholder="KEY" className="w-40 font-mono text-xs" />
                <Input value={e.v} onChange={(ev) => setEnv(env.map((x, j) => (j === i ? { ...x, v: ev.target.value } : x)))} placeholder="value" className="flex-1 font-mono text-xs" />
                <Button type="button" variant="ghost" size="icon" className="h-9 w-9" onClick={() => setEnv(env.filter((_, j) => j !== i))} aria-label="Remove variable"><X className="h-4 w-4" /></Button>
              </div>
            ))}
            <Button type="button" variant="ghost" size="sm" onClick={() => setEnv([...env, { k: '', v: '' }])}><Plus />Variable</Button>
            <p className="text-xs text-muted-foreground">PORT, HOST and NODE_ENV are set for you. Values are stored privately on the server.</p>
          </div>
          <DialogFooter>
            <Button type="button" variant="outline" onClick={onClose}>Cancel</Button>
            <Button type="submit" disabled={save.isPending || !f.node}>{save.isPending && <Loader2 className="animate-spin" />}Save and start</Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}

function LogsSheet({ app, onClose, onTask }) {
  const q = useQuery({ queryKey: ['client', 'node', 'logs', app?.id], queryFn: () => api.get(`/api/client/node/logs?id=${app.id}`).then((r) => r.data), enabled: !!app, refetchInterval: 5000 });
  const run = useMutation({
    mutationFn: (body) => api.post('/api/client/node/action', { id: app.id, ...body }),
    onSuccess: (r) => { if (r.data?.task_id) onTask(r.data.task_id); toast.success(r.message); },
    onError: (e) => toast.error(e.message),
  });
  return (
    <Sheet open={!!app} onOpenChange={(o) => !o && onClose()}>
      <SheetContent className="w-full overflow-y-auto sm:max-w-3xl">
        <SheetHeader>
          <SheetTitle>{app?.name} · logs</SheetTitle>
          <SheetDescription>What the application printed (last 300 lines), refreshed every 5 seconds.</SheetDescription>
        </SheetHeader>
        {q.data?.scripts?.length > 0 && (
          <div className="mt-4 flex flex-wrap items-center gap-2">
            <span className="text-xs text-muted-foreground">npm run</span>
            {q.data.scripts.map((s) => <Button key={s} size="sm" variant="outline" className="h-7 font-mono text-xs" disabled={run.isPending} onClick={() => run.mutate({ action: 'run', script: s })}>{s}</Button>)}
          </div>
        )}
        <pre className="mt-4 max-h-[70vh] overflow-auto rounded-md bg-muted/50 p-3 font-mono text-[11px] leading-relaxed">{q.data?.logs || 'No output yet.'}</pre>
      </SheetContent>
    </Sheet>
  );
}

export default function ClientNodePage() {
  const qc = useQueryClient();
  const q = useQuery({ queryKey: ['client', 'node'], queryFn: () => api.get('/api/client/node').then((r) => r.data), refetchInterval: 15000 });
  const [editing, setEditing] = useState(null);
  const [logs, setLogs] = useState(null);
  const [deleting, setDeleting] = useState(null);
  const [taskID, setTaskID] = useState('');
  const act = useMutation({
    mutationFn: (body) => api.post('/api/client/node/action', body),
    onSuccess: (r) => { if (r.data?.task_id) setTaskID(r.data.task_id); toast.success(r.message); qc.invalidateQueries({ queryKey: ['client'] }); },
    onError: (e) => toast.error(e.message, { duration: 10000 }),
  });
  const apps = q.data?.apps || [];
  const versions = q.data?.versions || [];

  if (!q.isLoading && !versions.length) {
    return (
      <div className="space-y-6">
        <PageHeader title="Node.js" description="Run Node.js applications and APIs on your domains." />
        <EmptyState icon={Hexagon} title="Node.js is not available on this server" description="Ask your hosting provider to install a Node.js version." />
      </div>
    );
  }
  return (
    <div className="space-y-6">
      <PageHeader
        title="Node.js"
        description="Run Node.js applications and APIs on your domains. Each app runs as your account, within your plan's RAM and CPU, and restarts on its own if it crashes."
        actions={<Button onClick={() => setEditing({})} disabled={!versions.length}><Plus />New application</Button>}
      />
      <TaskProgress id={taskID} />
      {q.isLoading ? <Skeleton className="h-40" /> : !apps.length ? (
        <EmptyState icon={Hexagon} title="No applications" description="Create one; a starter app answers on its domain right away." action={<Button size="sm" onClick={() => setEditing({})}><Plus />New application</Button>} />
      ) : (
        <Card className="divide-y">
          {apps.map((a) => {
            const running = a.state === 'active';
            return (
              <div key={a.id} className="flex flex-col gap-3 p-4 lg:flex-row lg:items-center">
                <div className="min-w-0 flex-1">
                  <p className="flex flex-wrap items-center gap-2 font-medium">
                    {a.name}
                    <Badge variant={running ? 'success' : a.state === 'failed' ? 'danger' : 'muted'} className="px-1.5 py-0 text-[11px]">{running ? 'Running' : a.state === 'activating' ? 'Starting' : a.state === 'failed' ? 'Crashed' : 'Stopped'}</Badge>
                    <Badge variant="outline" className="px-1.5 py-0 font-mono text-[11px]">node {a.node}</Badge>
                    {running && a.memory_mb != null && <span className="text-xs text-muted-foreground">{a.memory_mb} MB</span>}
                    {a.restarts > 0 && <span className="text-xs text-warning">{a.restarts} restart{a.restarts > 1 ? 's' : ''}</span>}
                  </p>
                  <p className="truncate font-mono text-xs text-muted-foreground">{a.root} · {a.startup} · port {a.port}</p>
                  {a.domain && <a href={`https://${a.domain}`} target="_blank" rel="noopener" className="text-xs text-primary hover:underline">{a.domain}</a>}
                </div>
                <div className="flex flex-wrap gap-1.5">
                  {running
                    ? <Button size="sm" variant="outline" disabled={act.isPending} onClick={() => act.mutate({ id: a.id, action: 'stop' })}><Square />Stop</Button>
                    : <Button size="sm" variant="outline" disabled={act.isPending} onClick={() => act.mutate({ id: a.id, action: 'start' })}><Play />Start</Button>}
                  <Button size="sm" variant="outline" disabled={act.isPending} onClick={() => act.mutate({ id: a.id, action: 'restart' })}><RotateCw />Restart</Button>
                  <Button size="sm" variant="outline" disabled={act.isPending} onClick={() => act.mutate({ id: a.id, action: 'install' })}><Download />npm install</Button>
                  <Button size="icon" variant="ghost" className="h-8 w-8" onClick={() => setLogs(a)} aria-label={`Logs of ${a.name}`}><ScrollText className="h-4 w-4" /></Button>
                  {a.domain && <Button size="icon" variant="ghost" className="h-8 w-8" asChild><a href={`https://${a.domain}`} target="_blank" rel="noopener" aria-label={`Open ${a.domain}`}><ExternalLink className="h-4 w-4" /></a></Button>}
                  <Button size="icon" variant="ghost" className="h-8 w-8" onClick={() => setEditing(a)} aria-label={`Edit ${a.name}`}><Pencil className="h-4 w-4" /></Button>
                  <Button size="icon" variant="ghost" className="h-8 w-8 text-muted-foreground hover:text-destructive" onClick={() => setDeleting(a)} aria-label={`Remove ${a.name}`}><Trash2 className="h-4 w-4" /></Button>
                </div>
              </div>
            );
          })}
        </Card>
      )}
      <AppDialog value={editing} versions={versions} onClose={() => setEditing(null)} />
      <LogsSheet app={logs} onClose={() => setLogs(null)} onTask={setTaskID} />
      <ConfirmDialog
        open={!!deleting}
        onOpenChange={(o) => !o && setDeleting(null)}
        title={`Remove ${deleting?.name}?`}
        description={`The application stops${deleting?.domain ? ` and ${deleting.domain} goes back to serving its PHP files` : ''}. Its folder is kept.`}
        actionLabel="Remove"
        onConfirm={() => { act.mutate({ id: deleting.id, action: 'delete' }); setDeleting(null); }}
      />
    </div>
  );
}
