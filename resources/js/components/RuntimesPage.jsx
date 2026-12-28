import { useEffect, useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { toast } from 'sonner';
import { CheckCircle2, Download, Hexagon, Leaf, Loader2, Rows3, Table2, Trash2, XCircle } from 'lucide-react';
import { Button } from '@/components/ui/button';
import { Badge } from '@/components/ui/badge';
import { Card } from '@/components/ui/card';
import { Progress } from '@/components/ui/progress';
import { Skeleton } from '@/components/ui/skeleton';
import PageHeader from '@/components/app/PageHeader';
import { api } from '@/lib/api';

function useRuntimeTask(id) {
  return useQuery({
    queryKey: ['runtimes', 'task', id],
    queryFn: () => api.poll(`/api/runtimes/task?id=${encodeURIComponent(id)}`).then((r) => r.data),
    enabled: !!id,
    refetchInterval: (q) => (['completed', 'failed'].includes(q.state.data?.status) ? false : 1500),
  });
}

function TaskBox({ id, onDone }) {
  const t = useRuntimeTask(id).data;
  useEffect(() => { if (t?.status === 'completed' || t?.status === 'failed') onDone?.(); }, [t?.status]); // eslint-disable-line react-hooks/exhaustive-deps
  if (!id) return null;
  const done = t?.status === 'completed';
  const failed = t?.status === 'failed';
  return (
    <Card className="space-y-2 p-4">
      <div className="flex items-center gap-2 text-sm">
        {done ? <CheckCircle2 className="h-4 w-4 text-success" /> : failed ? <XCircle className="h-4 w-4 text-destructive" /> : <Loader2 className="h-4 w-4 animate-spin text-primary" />}
        <span className="font-medium">{t?.title || 'Starting…'}</span>
      </div>
      {!done && !failed && <Progress value={t?.progress ?? 5} className="h-1.5" />}
      {failed && <p className="text-sm text-destructive">{t?.error}</p>}
      {t?.logs?.length > 0 && <pre className="max-h-40 overflow-auto rounded bg-muted/50 p-2 font-mono text-[11px]">{t.logs.slice(-15).join('\n')}</pre>}
    </Card>
  );
}

function Component({ icon: Icon, title, text, status, action, busy, onInstall }) {
  return (
    <Card className="flex flex-col gap-3 p-5">
      <div className="flex items-start gap-3">
        <div className="flex h-10 w-10 shrink-0 items-center justify-center rounded-lg border bg-muted/40"><Icon className="h-5 w-5 text-muted-foreground" /></div>
        <div className="min-w-0 flex-1">
          <p className="flex flex-wrap items-center gap-2 font-medium">
            {title}
            {status?.installed
              ? <Badge variant={status.running ? 'success' : 'warning'} className="px-1.5 py-0 text-[11px]">{status.running ? 'Running' : 'Stopped'}{status.version ? ` · ${status.version}` : ''}</Badge>
              : <Badge variant="muted" className="px-1.5 py-0 text-[11px]">Not installed</Badge>}
          </p>
          <p className="text-sm text-muted-foreground">{text}</p>
        </div>
      </div>
      {!status?.installed && action && (
        <div className="flex justify-end"><Button size="sm" onClick={onInstall} disabled={busy}><Download />Install</Button></div>
      )}
    </Card>
  );
}

export default function RuntimesPage() {
  const qc = useQueryClient();
  const q = useQuery({ queryKey: ['runtimes'], queryFn: () => api.get('/api/runtimes').then((r) => r.data) });
  const [taskID, setTaskID] = useState('');
  const start = useMutation({
    mutationFn: (body) => api.post('/api/runtimes/task', body),
    onSuccess: (r) => setTaskID(r.data.task_id),
    onError: (e) => toast.error(e.message),
  });
  const removeNode = useMutation({
    mutationFn: (major) => api.post('/api/runtimes/node/remove', { major }),
    onSuccess: (r) => { toast.success(r.message); qc.invalidateQueries({ queryKey: ['runtimes'] }); },
    onError: (e) => toast.error(e.message, { duration: 10000 }),
  });
  const d = q.data;
  const busy = start.isPending || (!!taskID && !['completed', 'failed'].includes(qc.getQueryData(['runtimes', 'task', taskID])?.status));

  return (
    <div className="space-y-6">
      <PageHeader title="Databases & runtimes" description="Optional engines your hosting accounts can use. Once installed, accounts manage their own databases, users and Node.js applications from their panel." />
      <TaskBox id={taskID} onDone={() => qc.invalidateQueries({ queryKey: ['runtimes'] })} />
      {q.isLoading ? <Skeleton className="h-64" /> : (
        <>
          <div className="grid gap-4 lg:grid-cols-3">
            <Component icon={Rows3} title="PostgreSQL" status={d?.postgresql} action busy={busy} onInstall={() => start.mutate({ action: 'install-postgresql' })}
              text="From the Ubuntu archive, with the PHP driver for every installed PHP version and the Adminer web client." />
            <Component icon={Leaf} title="MongoDB" status={d?.mongodb} action busy={busy} onInstall={() => start.mutate({ action: 'install-mongodb' })}
              text="From the official MongoDB repository: listens on 127.0.0.1 only, authentication on, server-side JavaScript off." />
            <Component icon={Table2} title="Adminer" status={d?.adminer} action busy={busy} onInstall={() => start.mutate({ action: 'install-adminer' })}
              text="Web client for PostgreSQL (and MySQL) at /adminer, with one-click sign-in from the account panel. Connects to this server only." />
          </div>
          <Card className="p-5">
            <p className="flex items-center gap-2 font-medium"><Hexagon className="h-4 w-4" />Node.js</p>
            <p className="mb-3 text-sm text-muted-foreground">Official builds from nodejs.org, checksum-verified, in /opt/akpanel/node. Installing a version again updates it to its latest release and restarts the apps that use it.</p>
            <div className="divide-y rounded-md border">
              {(d?.node_versions || []).map((v) => (
                <div key={v.major} className="flex items-center gap-3 px-3 py-2 text-sm">
                  <span className="w-28 font-mono font-medium">Node.js {v.major}</span>
                  <span className="flex-1 font-mono text-xs text-muted-foreground">{v.version}{v.lts ? ` · LTS ${v.lts}` : ''}{v.installed && v.apps ? ` · ${v.apps} app${v.apps > 1 ? 's' : ''}` : ''}</span>
                  {v.installed && <Badge variant="success" className="px-1.5 py-0 text-[11px]">Installed</Badge>}
                  <Button size="sm" variant={v.installed ? 'ghost' : 'outline'} disabled={busy} onClick={() => start.mutate({ action: 'install-node', target: v.major })}><Download />{v.installed ? 'Update' : 'Install'}</Button>
                  {v.installed && <Button size="icon" variant="ghost" className="h-8 w-8 text-muted-foreground hover:text-destructive" disabled={removeNode.isPending || v.apps > 0} onClick={() => removeNode.mutate(v.major)} aria-label={`Remove Node.js ${v.major}`}><Trash2 className="h-4 w-4" /></Button>}
                </div>
              ))}
            </div>
          </Card>
        </>
      )}
    </div>
  );
}
