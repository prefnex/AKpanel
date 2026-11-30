import { useEffect, useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { toast } from 'sonner';
import {
  ArrowDownToLine, GitBranch, GitCommitHorizontal, KeyRound, Loader2, Plus, RefreshCw, Rocket, Save, Trash2, Webhook,
} from 'lucide-react';
import { Button } from '@/components/ui/button';
import { Badge } from '@/components/ui/badge';
import { Card } from '@/components/ui/card';
import { Input } from '@/components/ui/input';
import { Label } from '@/components/ui/label';
import { Skeleton } from '@/components/ui/skeleton';
import { Switch } from '@/components/ui/switch';
import { Textarea } from '@/components/ui/textarea';
import { Checkbox } from '@/components/ui/checkbox';
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select';
import {
  Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle,
} from '@/components/ui/dialog';
import PageHeader from '@/components/app/PageHeader';
import EmptyState from '@/components/app/EmptyState';
import { api } from '@/lib/api';
import { CopyButton } from '../clientUI';
import { TaskProgress } from '../mail/shared';

function CreateDialog({ open, onClose, onTask }) {
  const qc = useQueryClient();
  const [f, setF] = useState({ remote: '', branch: '', path: 'repositories/', name: '', deploy_command: '' });
  const set = (k) => (e) => setF((x) => ({ ...x, [k]: e.target.value }));
  useEffect(() => {
    // Suggest a folder from the repository name.
    const m = f.remote.match(/([^/:]+?)(\.git)?$/);
    if (m && (f.path === 'repositories/' || f.path.startsWith('repositories/'))) setF((x) => ({ ...x, path: `repositories/${m[1]}` }));
  }, [f.remote]); // eslint-disable-line react-hooks/exhaustive-deps
  const create = useMutation({
    mutationFn: () => api.post('/api/client/git', f),
    onSuccess: (r) => {
      toast.success(r.message);
      if (r.data.task_id) onTask(r.data.task_id);
      qc.invalidateQueries({ queryKey: ['client', 'git'] });
      onClose();
    },
    onError: (e) => toast.error(e.message, { duration: 10000 }),
  });
  return (
    <Dialog open={open} onOpenChange={(o) => !o && onClose()}>
      <DialogContent className="sm:max-w-lg">
        <DialogHeader>
          <DialogTitle>Add a repository</DialogTitle>
          <DialogDescription>Clone from GitHub, GitLab, Bitbucket or any git server — or leave the address empty to start a new repository.</DialogDescription>
        </DialogHeader>
        <form onSubmit={(e) => { e.preventDefault(); create.mutate(); }} className="space-y-4">
          <div className="space-y-2">
            <Label htmlFor="git-remote">Clone URL <span className="font-normal text-muted-foreground">(optional)</span></Label>
            <Input id="git-remote" value={f.remote} onChange={set('remote')} placeholder="git@github.com:you/site.git or https://…" className="font-mono text-xs" />
            <p className="text-xs text-muted-foreground">Private repositories: use the SSH address and add your deploy key to the repository first.</p>
          </div>
          <div className="grid gap-3 sm:grid-cols-2">
            <div className="space-y-2">
              <Label htmlFor="git-path">Folder</Label>
              <Input id="git-path" value={f.path} onChange={set('path')} className="font-mono text-xs" required />
            </div>
            <div className="space-y-2">
              <Label htmlFor="git-branch">Branch <span className="font-normal text-muted-foreground">(optional)</span></Label>
              <Input id="git-branch" value={f.branch} onChange={set('branch')} placeholder="main" className="font-mono text-xs" />
            </div>
          </div>
          <div className="space-y-2">
            <Label htmlFor="git-name">Name</Label>
            <Input id="git-name" value={f.name} onChange={set('name')} placeholder="My site" />
          </div>
          <DialogFooter>
            <Button type="button" variant="outline" onClick={onClose}>Cancel</Button>
            <Button type="submit" disabled={create.isPending || !f.path.trim()}>{create.isPending && <Loader2 className="animate-spin" />}{f.remote ? 'Clone' : 'Create'}</Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}

function RepoPanel({ repo, hookBase }) {
  const qc = useQueryClient();
  const info = useQuery({ queryKey: ['client', 'git', 'info', repo.id], queryFn: () => api.get(`/api/client/git/info?id=${repo.id}`).then((r) => r.data) });
  const [output, setOutput] = useState('');
  const [deployCmd, setDeployCmd] = useState(repo.deploy_command || '');
  const [auto, setAuto] = useState(!!repo.auto_deploy);
  const [deleting, setDeleting] = useState(false);
  const [delFiles, setDelFiles] = useState(false);
  useEffect(() => { setDeployCmd(repo.deploy_command || ''); setAuto(!!repo.auto_deploy); }, [repo]);
  const refresh = () => qc.invalidateQueries({ queryKey: ['client', 'git'] });
  const act = useMutation({
    mutationFn: (body) => api.post('/api/client/git/action', { id: repo.id, ...body }),
    onSuccess: (r) => { toast.success(r.message); setOutput(r.data?.output || ''); refresh(); },
    onError: (e) => { toast.error(e.message, { duration: 10000 }); refresh(); },
  });
  const save = useMutation({
    mutationFn: () => api.post('/api/client/git/update', { id: repo.id, deploy_command: deployCmd, auto_deploy: auto }),
    onSuccess: (r) => { toast.success(r.message); refresh(); },
    onError: (e) => toast.error(e.message),
  });
  const remove = useMutation({
    mutationFn: () => api.post('/api/client/git/delete', { id: repo.id, delete_files: delFiles }),
    onSuccess: (r) => { toast.success(r.message); setDeleting(false); refresh(); },
    onError: (e) => toast.error(e.message),
  });
  const st = info.data;
  const hook = `${hookBase}/api/hooks/git/${repo.hook_token}`;

  return (
    <Card className="space-y-4 p-5">
      <div className="flex flex-wrap items-start justify-between gap-3">
        <div className="min-w-0">
          <p className="flex items-center gap-2 font-semibold">{repo.name}{st?.branch && <Badge variant="outline" className="gap-1 font-mono text-[11px]"><GitBranch className="h-3 w-3" />{st.branch}</Badge>}{st?.head && <Badge variant="muted" className="font-mono text-[11px]">{st.head}</Badge>}</p>
          <p className="truncate font-mono text-xs text-muted-foreground">{repo.path}</p>
          {repo.remote && <p className="truncate font-mono text-xs text-muted-foreground">{repo.remote}</p>}
        </div>
        <div className="flex flex-wrap gap-2">
          {repo.remote && <Button size="sm" variant="outline" disabled={act.isPending} onClick={() => act.mutate({ action: 'fetch' })}><RefreshCw />Fetch</Button>}
          {repo.remote && <Button size="sm" variant="outline" disabled={act.isPending} onClick={() => act.mutate({ action: 'pull' })}><ArrowDownToLine />Pull</Button>}
          <Button size="sm" disabled={act.isPending} onClick={() => act.mutate({ action: 'deploy' })}>{act.isPending ? <Loader2 className="animate-spin" /> : <Rocket />}Deploy</Button>
          <Button size="icon" variant="ghost" className="h-8 w-8 text-muted-foreground hover:text-destructive" onClick={() => setDeleting(true)} aria-label={`Remove ${repo.name}`}><Trash2 className="h-4 w-4" /></Button>
        </div>
      </div>

      {info.isLoading ? <Skeleton className="h-16" /> : st?.error ? <p className="text-sm text-destructive">{st.error}</p> : (
        <div className="flex flex-wrap items-center gap-3 text-sm">
          {st.branches.length > 1 && (
            <Select value={st.branch} onValueChange={(b) => act.mutate({ action: 'checkout', branch: b })}>
              <SelectTrigger className="h-8 w-48 font-mono text-xs"><SelectValue /></SelectTrigger>
              <SelectContent>{st.branches.map((b) => <SelectItem key={b} value={b} className="font-mono text-xs">{b}</SelectItem>)}</SelectContent>
            </Select>
          )}
          {st.behind > 0 && <Badge variant="info">{st.behind} new commit{st.behind > 1 ? 's' : ''} to pull</Badge>}
          {st.ahead > 0 && <Badge variant="warning">{st.ahead} local commit{st.ahead > 1 ? 's' : ''}</Badge>}
          {st.dirty.length > 0 && <Badge variant="warning" title={st.dirty.join('\n')}>{st.dirty.length} changed file{st.dirty.length > 1 ? 's' : ''} on the server</Badge>}
          {repo.last_deploy && <span className="text-xs text-muted-foreground">Last deploy {repo.last_deploy} · {repo.last_deploy_ok ? 'succeeded' : 'failed'}</span>}
        </div>
      )}

      {st?.log?.length > 0 && (
        <div className="max-h-48 divide-y overflow-y-auto rounded-md border">
          {st.log.map((c) => (
            <div key={c.hash} className="flex items-center gap-3 px-3 py-1.5 text-xs">
              <GitCommitHorizontal className="h-3.5 w-3.5 shrink-0 text-muted-foreground" />
              <span className="font-mono text-muted-foreground">{c.hash}</span>
              <span className="min-w-0 flex-1 truncate">{c.subject}</span>
              <span className="hidden shrink-0 text-muted-foreground sm:inline">{c.author} · {c.date}</span>
            </div>
          ))}
        </div>
      )}

      <div className="grid gap-4 lg:grid-cols-2">
        <div className="space-y-2">
          <Label htmlFor={`dc-${repo.id}`}>Deploy command <span className="font-normal text-muted-foreground">(runs after each pull, in the repository folder)</span></Label>
          <Textarea id={`dc-${repo.id}`} value={deployCmd} onChange={(e) => setDeployCmd(e.target.value)} rows={3} className="font-mono text-xs" placeholder="composer install --no-dev && php artisan migrate --force" />
        </div>
        <div className="space-y-2">
          <Label className="flex items-center gap-2"><Webhook className="h-4 w-4" />Deploy on push</Label>
          <label className="flex items-center gap-2 text-sm"><Switch checked={auto} onCheckedChange={setAuto} />Pull and deploy when the webhook is called</label>
          <div className="flex items-center gap-1 rounded-md border bg-muted/40 px-2 py-1">
            <span className="min-w-0 flex-1 truncate font-mono text-[11px]">{hook}</span>
            <CopyButton value={hook} label="Copy webhook URL" />
          </div>
          <p className="text-xs text-muted-foreground">Add it as a webhook (push events) in GitHub, GitLab or Bitbucket.</p>
        </div>
      </div>
      <div className="flex justify-end">
        <Button size="sm" variant="outline" onClick={() => save.mutate()} disabled={save.isPending || (deployCmd === (repo.deploy_command || '') && auto === !!repo.auto_deploy)}>{save.isPending ? <Loader2 className="animate-spin" /> : <Save />}Save deployment</Button>
      </div>
      {output && <pre className="max-h-64 overflow-auto rounded-md bg-muted/50 p-3 font-mono text-[11px] leading-relaxed">{output}</pre>}

      <Dialog open={deleting} onOpenChange={setDeleting}>
        <DialogContent className="sm:max-w-md">
          <DialogHeader>
            <DialogTitle>Remove {repo.name}?</DialogTitle>
            <DialogDescription>The panel stops managing it and its webhook stops working.</DialogDescription>
          </DialogHeader>
          <label className="flex items-center gap-2 text-sm"><Checkbox checked={delFiles} onCheckedChange={(v) => setDelFiles(!!v)} />Also delete {repo.path}</label>
          <DialogFooter>
            <Button variant="outline" onClick={() => setDeleting(false)}>Cancel</Button>
            <Button variant="destructive" onClick={() => remove.mutate()} disabled={remove.isPending}>{remove.isPending && <Loader2 className="animate-spin" />}Remove</Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </Card>
  );
}

export default function ClientGitPage() {
  const q = useQuery({ queryKey: ['client', 'git'], queryFn: () => api.get('/api/client/git').then((r) => r.data) });
  const [adding, setAdding] = useState(false);
  const [taskID, setTaskID] = useState('');
  const qc = useQueryClient();
  const repos = q.data?.repos || [];
  const hookBase = window.location.origin;
  useEffect(() => { if (taskID) { const t = setTimeout(() => qc.invalidateQueries({ queryKey: ['client', 'git'] }), 4000); return () => clearTimeout(t); } return undefined; }, [taskID, qc]);

  return (
    <div className="space-y-6">
      <PageHeader
        title="Git version control"
        description="Clone repositories into your account, pull updates, switch branches and deploy — by hand or automatically on every push."
        actions={<Button onClick={() => setAdding(true)}><Plus />Add repository</Button>}
      />
      {q.data?.deploy_key && (
        <Card className="flex flex-col gap-2 p-4">
          <p className="flex items-center gap-2 text-sm font-medium"><KeyRound className="h-4 w-4" />Your deploy key</p>
          <p className="text-xs text-muted-foreground">Add it to a private repository (GitHub: Settings → Deploy keys) so this account can clone and pull it over SSH.</p>
          <div className="flex items-center gap-1 rounded-md border bg-muted/40 px-2 py-1">
            <span className="min-w-0 flex-1 truncate font-mono text-[11px]">{q.data.deploy_key}</span>
            <CopyButton value={q.data.deploy_key} label="Copy deploy key" />
          </div>
        </Card>
      )}
      <TaskProgress id={taskID} />
      {q.isLoading ? <Skeleton className="h-48" /> : !repos.length ? (
        <EmptyState icon={GitBranch} title="No repositories" description="Clone your site's repository to deploy it from git." action={<Button size="sm" onClick={() => setAdding(true)}><Plus />Add repository</Button>} />
      ) : repos.map((r) => <RepoPanel key={r.id} repo={r} hookBase={hookBase} />)}
      <CreateDialog open={adding} onClose={() => setAdding(false)} onTask={setTaskID} />
    </div>
  );
}
