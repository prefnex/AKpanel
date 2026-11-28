import { useMemo, useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { toast } from 'sonner';
import { motion } from 'motion/react';
import {
  AlertTriangle, Archive, CalendarClock, CheckCircle2, Clock, HardDrive, Loader2, MoreHorizontal, Pencil, Play,
  Plug, Plus, ShieldCheck, Trash2, Users,
} from 'lucide-react';
import { Button } from '@/components/ui/button';
import { Badge } from '@/components/ui/badge';
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from '@/components/ui/card';
import { Input } from '@/components/ui/input';
import { Label } from '@/components/ui/label';
import { Switch } from '@/components/ui/switch';
import { Textarea } from '@/components/ui/textarea';
import { Skeleton } from '@/components/ui/skeleton';
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs';
import {
  Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle,
} from '@/components/ui/dialog';
import {
  DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuSeparator, DropdownMenuTrigger,
} from '@/components/ui/dropdown-menu';
import PageHeader from '@/components/app/PageHeader';
import StatCard from '@/components/app/StatCard';
import ConfirmDialog from '@/components/app/ConfirmDialog';
import EmptyState from '@/components/app/EmptyState';
import SegmentedControl from '@/components/app/SegmentedControl';
import { api } from '@/lib/api';
import { staggerContainer } from '@/lib/motion';
import { cn } from '@/lib/utils';
import {
  ArchiveList, BackupJobDialog, ContentsBadges, DEST_ICON, RestoreDialog, RunDialog, RunList, RunStatusBadge,
  describeSchedule, formatWhen, humanBytes, useRunAction,
} from '@/components/backups/BackupShared';

// sinceValue turns a timestamp into [number, unit] for the stat tile ("12 min ago").
function sinceValue(iso) {
  if (!iso) return [0, ''];
  const mins = Math.max(0, Math.round((Date.now() - new Date(iso).getTime()) / 60000));
  if (mins < 60) return [mins, 'min ago'];
  if (mins < 2880) return [Math.round(mins / 60), 'h ago'];
  return [Math.round(mins / 1440), 'days ago'];
}

const EMPTY_DEST = { name: '', type: 's3', enabled: true, allow_users: false, path: '/var/backups/akpanel', endpoint: '', region: '', bucket: '', prefix: '', access_key: '', insecure: false, host: '', port: 22, username: '', auth_type: 'password', remote_path: 'akpanel-backups' };

function DestinationDialog({ dest, open, onOpenChange }) {
  const qc = useQueryClient();
  const [form, setForm] = useState(EMPTY_DEST);
  const [secret, setSecret] = useState('');
  const [lastDest, setLastDest] = useState(null);
  if (open && dest !== lastDest) {
    setLastDest(dest);
    setForm(dest ? { ...EMPTY_DEST, ...dest } : EMPTY_DEST);
    setSecret('');
  }
  const set = (patch) => setForm((f) => ({ ...f, ...patch }));
  const save = useMutation({
    mutationFn: () => api.post('/api/backups/destinations', { ...form, port: Number(form.port) || 22, secret }),
    onSuccess: (r) => { toast.success(r.message); qc.invalidateQueries({ queryKey: ['backups'] }); onOpenChange(false); },
    onError: (e) => toast.error(e.message),
  });
  const isLocal = form.type === 'local';
  return (
    <Dialog open={open} onOpenChange={(o) => { if (!o) setLastDest(null); onOpenChange(o); }}>
      <DialogContent className="sm:max-w-lg">
        <DialogHeader>
          <DialogTitle>{dest ? `Edit ${dest.name}` : 'Add storage'}</DialogTitle>
          <DialogDescription>Where archives are kept. Secrets are stored root-only on the server and never shown again.</DialogDescription>
        </DialogHeader>
        <div className="space-y-4">
          <div className="space-y-1.5">
            <Label htmlFor="d-name">Name</Label>
            <Input id="d-name" value={form.name} onChange={(e) => set({ name: e.target.value })} placeholder="Backblaze B2, office NAS…" />
          </div>
          {!dest && (
            <SegmentedControl
              value={form.type}
              onChange={(v) => set({ type: v })}
              options={[{ value: 's3', label: 'S3-compatible' }, { value: 'sftp', label: 'SFTP / SSH' }, { value: 'local', label: 'Local folder' }]}
            />
          )}
          {isLocal && (
            <div className="space-y-1.5">
              <Label htmlFor="d-path">Folder on this server</Label>
              <Input id="d-path" value={form.path} onChange={(e) => set({ path: e.target.value })} className="font-mono" />
              <p className="text-xs text-muted-foreground">A second disk or mounted volume is best — a backup on the same disk does not survive a disk failure.</p>
            </div>
          )}
          {form.type === 's3' && (
            <div className="grid gap-3 sm:grid-cols-2">
              <div className="space-y-1.5 sm:col-span-2">
                <Label htmlFor="d-ep">Endpoint</Label>
                <Input id="d-ep" value={form.endpoint} onChange={(e) => set({ endpoint: e.target.value })} placeholder="s3.eu-central-1.amazonaws.com · s3.us-west-004.backblazeb2.com · <account>.r2.cloudflarestorage.com" className="font-mono text-xs" />
              </div>
              <div className="space-y-1.5"><Label htmlFor="d-bucket">Bucket</Label><Input id="d-bucket" value={form.bucket} onChange={(e) => set({ bucket: e.target.value })} className="font-mono" /></div>
              <div className="space-y-1.5"><Label htmlFor="d-region">Region <span className="font-normal text-muted-foreground">(optional)</span></Label><Input id="d-region" value={form.region} onChange={(e) => set({ region: e.target.value })} className="font-mono" /></div>
              <div className="space-y-1.5"><Label htmlFor="d-ak">Access key</Label><Input id="d-ak" value={form.access_key} onChange={(e) => set({ access_key: e.target.value })} className="font-mono" /></div>
              <div className="space-y-1.5"><Label htmlFor="d-sk">Secret key</Label><Input id="d-sk" type="password" value={secret} onChange={(e) => setSecret(e.target.value)} placeholder={dest?.has_secret ? '•••••• (unchanged)' : ''} /></div>
              <div className="space-y-1.5"><Label htmlFor="d-prefix">Folder in bucket <span className="font-normal text-muted-foreground">(optional)</span></Label><Input id="d-prefix" value={form.prefix} onChange={(e) => set({ prefix: e.target.value })} placeholder="server-1" className="font-mono" /></div>
              <label className="flex items-end gap-2 pb-2 text-sm"><Switch checked={form.insecure} onCheckedChange={(v) => set({ insecure: v })} />Plain HTTP (LAN MinIO)</label>
            </div>
          )}
          {form.type === 'sftp' && (
            <div className="grid gap-3 sm:grid-cols-[1fr_6rem]">
              <div className="space-y-1.5"><Label htmlFor="d-host">Host</Label><Input id="d-host" value={form.host} onChange={(e) => set({ host: e.target.value })} className="font-mono" /></div>
              <div className="space-y-1.5"><Label htmlFor="d-port">Port</Label><Input id="d-port" type="number" value={form.port} onChange={(e) => set({ port: e.target.value })} /></div>
              <div className="space-y-1.5"><Label htmlFor="d-user">Username</Label><Input id="d-user" value={form.username} onChange={(e) => set({ username: e.target.value })} className="font-mono" /></div>
              <div className="space-y-1.5"><Label>Login with</Label>
                <SegmentedControl value={form.auth_type} onChange={(v) => set({ auth_type: v })} options={[{ value: 'password', label: 'Password' }, { value: 'key', label: 'Key' }]} />
              </div>
              <div className="space-y-1.5 sm:col-span-2">
                <Label htmlFor="d-secret">{form.auth_type === 'key' ? 'Private key (OpenSSH, no passphrase)' : 'Password'}</Label>
                {form.auth_type === 'key'
                  ? <Textarea id="d-secret" rows={4} value={secret} onChange={(e) => setSecret(e.target.value)} placeholder={dest?.has_secret ? '(unchanged)' : '-----BEGIN OPENSSH PRIVATE KEY-----'} className="font-mono text-xs" />
                  : <Input id="d-secret" type="password" value={secret} onChange={(e) => setSecret(e.target.value)} placeholder={dest?.has_secret ? '•••••• (unchanged)' : ''} />}
              </div>
              <div className="space-y-1.5 sm:col-span-2"><Label htmlFor="d-rpath">Remote folder</Label><Input id="d-rpath" value={form.remote_path} onChange={(e) => set({ remote_path: e.target.value })} className="font-mono" /></div>
              {dest?.host_key && <p className="text-xs text-muted-foreground sm:col-span-2"><ShieldCheck className="mr-1 inline h-3.5 w-3.5 text-success" />Server key pinned on first connection; a changed key is refused.</p>}
            </div>
          )}
          <div className="space-y-2 rounded-lg border p-3">
            <label className="flex items-center justify-between gap-3 text-sm"><span>Enabled</span><Switch checked={form.enabled} onCheckedChange={(v) => set({ enabled: v })} /></label>
            <label className="flex items-center justify-between gap-3 text-sm">
              <span>Hosting accounts may store their own backups here<span className="block text-xs text-muted-foreground">Only accounts whose package allows their own backups.</span></span>
              <Switch checked={form.allow_users} onCheckedChange={(v) => set({ allow_users: v })} />
            </label>
          </div>
        </div>
        <DialogFooter>
          <Button variant="outline" onClick={() => onOpenChange(false)}>Cancel</Button>
          <Button onClick={() => save.mutate()} disabled={save.isPending || !form.name.trim()}>{save.isPending && <Loader2 className="animate-spin" />}Save</Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

function DestinationCard({ d, onEdit, onDelete }) {
  const Icon = DEST_ICON[d.type] || HardDrive;
  const test = useMutation({
    mutationFn: () => api.post('/api/backups/destinations/test', { id: d.id }),
    onSuccess: (r) => toast.success(r.message),
    onError: (e) => toast.error(`${d.name}: ${e.message}`, { duration: 12000 }),
  });
  const where = d.type === 'local' ? d.path : d.type === 's3' ? `${d.bucket}${d.prefix ? `/${d.prefix}` : ''} · ${d.endpoint}` : `${d.username}@${d.host}:${d.remote_path}`;
  return (
    <Card className={cn('flex flex-col p-4', !d.enabled && 'opacity-60')}>
      <div className="flex items-start justify-between gap-3">
        <div className="flex min-w-0 items-center gap-3">
          <div className="flex h-10 w-10 shrink-0 items-center justify-center rounded-lg border bg-muted/40"><Icon className="h-5 w-5" /></div>
          <div className="min-w-0">
            <p className="truncate font-medium">{d.name}</p>
            <p className="truncate font-mono text-xs text-muted-foreground">{where}</p>
          </div>
        </div>
        <DropdownMenu>
          <DropdownMenuTrigger asChild><Button variant="ghost" size="icon" className="h-8 w-8" aria-label="Actions"><MoreHorizontal className="h-4 w-4" /></Button></DropdownMenuTrigger>
          <DropdownMenuContent align="end">
            <DropdownMenuItem onSelect={onEdit}><Pencil />Edit</DropdownMenuItem>
            {d.id !== 'local' && <><DropdownMenuSeparator /><DropdownMenuItem className="text-destructive focus:text-destructive" onSelect={onDelete}><Trash2 />Remove</DropdownMenuItem></>}
          </DropdownMenuContent>
        </DropdownMenu>
      </div>
      <div className="mt-4 flex flex-wrap items-center gap-1.5">
        <Badge variant="outline" className="uppercase">{d.type}</Badge>
        {!d.enabled && <Badge variant="muted">Disabled</Badge>}
        {d.allow_users ? <Badge variant="info"><Users className="h-3 w-3" />Open to accounts</Badge> : <Badge variant="muted">Root only</Badge>}
      </div>
      <Button variant="outline" size="sm" className="mt-4 self-start" onClick={() => test.mutate()} disabled={test.isPending}>
        {test.isPending ? <Loader2 className="animate-spin" /> : <Plug />}Test connection
      </Button>
    </Card>
  );
}

export default function BackupsPage() {
  const qc = useQueryClient();
  const [tab, setTab] = useState('jobs');
  const [editing, setEditing] = useState(null); // job | 'new'
  const [destEdit, setDestEdit] = useState(null); // dest | 'new'
  const [restoring, setRestoring] = useState(null);
  const [confirm, setConfirm] = useState(null);
  const [accountFilter, setAccountFilter] = useState('');
  const run = useRunAction();

  const overview = useQuery({ queryKey: ['backups', 'overview'], queryFn: () => api.get('/api/backups/overview'), refetchInterval: 15000 });
  const jobs = useQuery({ queryKey: ['backups', 'jobs'], queryFn: () => api.get('/api/backups/jobs').then((r) => r.data || []) });
  const dests = useQuery({ queryKey: ['backups', 'destinations'], queryFn: () => api.get('/api/backups/destinations').then((r) => r.data || []) });
  const archives = useQuery({ queryKey: ['backups', 'archives'], queryFn: () => api.get('/api/backups/archives').then((r) => r.data || []) });
  const runs = useQuery({ queryKey: ['backups', 'runs'], queryFn: () => api.get('/api/backups/runs').then((r) => r.data || []), refetchInterval: 10000 });
  const users = useQuery({ queryKey: ['users'], queryFn: () => api.get('/api/users').then((r) => r.data || []) });
  const accounts = useMemo(() => (users.data || []).map((u) => u.username).filter(Boolean).sort(), [users.data]);
  const refresh = () => qc.invalidateQueries({ queryKey: ['backups'] });

  const saveJob = useMutation({
    mutationFn: (job) => api.post('/api/backups/jobs', job),
    onSuccess: (r) => { toast.success(r.message); setEditing(null); refresh(); },
    onError: (e) => toast.error(e.message),
  });
  const toggleJob = useMutation({
    mutationFn: (job) => api.post('/api/backups/jobs', { ...job, enabled: !job.enabled }),
    onSuccess: () => refresh(),
    onError: (e) => toast.error(e.message),
  });

  const o = overview.data?.data || {};
  const archiveList = (archives.data || []).filter((a) => !accountFilter || a.account === accountFilter);
  const archiveAccounts = [...new Set((archives.data || []).map((a) => a.account))].sort();
  const noRemote = (dests.data || []).every((d) => d.type === 'local' || !d.enabled);

  return (
    <div className="space-y-6">
      <PageHeader
        title="Backups"
        description="Scheduled, compressed archives of accounts and the server — files, databases, mail and settings in one file per account — kept on this server, S3 or SFTP."
        actions={<Button onClick={() => setEditing('new')}><Plus />New backup job</Button>}
      />

      <motion.div variants={staggerContainer(0.04)} initial="initial" animate="animate" className="grid gap-3 sm:grid-cols-2 xl:grid-cols-4">
        <StatCard label="Backup jobs" value={o.enabled_jobs || 0} hint={`${o.jobs || 0} total · next ${o.next_run_at ? formatWhen(o.next_run_at) : '—'}`} icon={CalendarClock} loading={overview.isLoading} />
        <StatCard label="Stored archives" value={o.archives || 0} hint={humanBytes(o.total_bytes)} icon={Archive} loading={overview.isLoading} />
        <StatCard label="Last success" value={sinceValue(o.last_success_at)[0]} suffix={sinceValue(o.last_success_at)[1]} hint={o.last_success_at ? formatWhen(o.last_success_at) : 'Never'} icon={CheckCircle2} tone="success" loading={overview.isLoading} />
        <StatCard label="Failed (24 h)" value={o.failed_last_24h || 0} hint={o.running ? `Running: ${o.running}` : 'Nothing running'} icon={o.failed_last_24h ? AlertTriangle : Clock} tone={o.failed_last_24h ? 'danger' : 'default'} loading={overview.isLoading} />
      </motion.div>

      {!dests.isLoading && noRemote && (
        <div className="flex items-start gap-3 rounded-lg border border-warning/30 bg-warning/10 p-3 text-sm">
          <AlertTriangle className="mt-0.5 h-4 w-4 shrink-0 text-warning" />
          <div className="flex-1">
            <p className="font-medium">All backups stay on this server</p>
            <p className="text-muted-foreground">If the server's disk is lost, so are its backups. Add S3 or SFTP storage and include it in your jobs.</p>
          </div>
          <Button size="sm" variant="outline" onClick={() => { setTab('storage'); setDestEdit('new'); }}>Add storage</Button>
        </div>
      )}

      <Tabs value={tab} onValueChange={setTab}>
        <TabsList>
          <TabsTrigger value="jobs">Jobs</TabsTrigger>
          <TabsTrigger value="archives">Archives</TabsTrigger>
          <TabsTrigger value="storage">Storage</TabsTrigger>
          <TabsTrigger value="activity">Activity</TabsTrigger>
        </TabsList>

        <TabsContent value="jobs" className="mt-4">
          {jobs.isLoading ? <Skeleton className="h-40" /> : !(jobs.data || []).length ? (
            <EmptyState icon={CalendarClock} title="No backup jobs yet" description="Create a nightly job for every account and a weekly one for the panel configuration." action={<Button size="sm" onClick={() => setEditing('new')}><Plus />New backup job</Button>} />
          ) : (
            <div className="grid gap-3 lg:grid-cols-2">
              {jobs.data.map((j) => (
                <Card key={j.id} className={cn('p-4', !j.enabled && 'opacity-70')}>
                  <div className="flex items-start justify-between gap-3">
                    <div className="min-w-0 space-y-1">
                      <div className="flex flex-wrap items-center gap-2">
                        <p className="font-medium">{j.name}</p>
                        {j.owner !== 'root' && <Badge variant="info" className="font-mono">{j.owner}</Badge>}
                        {!j.enabled && <Badge variant="muted">Paused</Badge>}
                      </div>
                      <p className="text-xs text-muted-foreground">
                        {j.kind === 'panel' ? 'Panel & server configuration' : j.all_accounts ? 'Every account' : `${(j.accounts || []).length} account${(j.accounts || []).length === 1 ? '' : 's'}: ${(j.accounts || []).slice(0, 4).join(', ')}${(j.accounts || []).length > 4 ? '…' : ''}`}
                      </p>
                    </div>
                    <div className="flex shrink-0 items-center gap-1">
                      <Switch checked={j.enabled} onCheckedChange={() => toggleJob.mutate(j)} aria-label="Enabled" />
                      <DropdownMenu>
                        <DropdownMenuTrigger asChild><Button variant="ghost" size="icon" className="h-8 w-8" aria-label="Actions"><MoreHorizontal className="h-4 w-4" /></Button></DropdownMenuTrigger>
                        <DropdownMenuContent align="end">
                          <DropdownMenuItem onSelect={() => setEditing(j)}><Pencil />Edit</DropdownMenuItem>
                          <DropdownMenuSeparator />
                          <DropdownMenuItem className="text-destructive focus:text-destructive" onSelect={() => setConfirm({ kind: 'job', item: j })}><Trash2 />Delete</DropdownMenuItem>
                        </DropdownMenuContent>
                      </DropdownMenu>
                    </div>
                  </div>
                  <div className="mt-3"><ContentsBadges contents={j.kind === 'panel' ? {} : j.contents} /></div>
                  <div className="mt-4 grid grid-cols-3 gap-2 border-t pt-3 text-xs">
                    <div><p className="text-muted-foreground">Schedule</p><p className="font-medium">{describeSchedule(j.schedule)}</p></div>
                    <div><p className="text-muted-foreground">Last run</p><p className="flex items-center gap-1.5 font-medium">{j.last_run_at ? formatWhen(j.last_run_at) : 'Never'}{j.last_status && j.last_status !== 'queued' && <RunStatusBadge status={j.last_status} />}</p></div>
                    <div><p className="text-muted-foreground">Keeps · storage</p><p className="font-medium">{j.retention} · {(j.destinations || []).map((id) => (dests.data || []).find((d) => d.id === id)?.name || id).join(', ')}</p></div>
                  </div>
                  <div className="mt-3 flex items-center justify-between">
                    <span className="text-xs text-muted-foreground">{j.next_run_at ? `Next run ${formatWhen(j.next_run_at)}` : 'Not scheduled'}</span>
                    <Button size="sm" variant="outline" onClick={() => run.start(api.post('/api/backups/jobs/run', { id: j.id }), 'Backup queued')}><Play />Run now</Button>
                  </div>
                </Card>
              ))}
            </div>
          )}
        </TabsContent>

        <TabsContent value="archives" className="mt-4 space-y-3">
          {archiveAccounts.length > 1 && (
            <div className="flex flex-wrap gap-1.5">
              {['', ...archiveAccounts].map((a) => (
                <button type="button" key={a || 'all'} onClick={() => setAccountFilter(a)}
                  className={cn('rounded-md border px-2.5 py-1 text-xs', accountFilter === a ? 'border-primary bg-primary/10 text-primary' : 'hover:bg-muted', a && 'font-mono')}
                >
                  {a ? (a === '_panel' ? 'panel config' : a) : 'All accounts'}
                </button>
              ))}
            </div>
          )}
          <ArchiveList
            archives={archiveList}
            destinations={dests.data || []}
            loading={archives.isLoading}
            showAccount
            downloadUrl={(a) => `/api/backups/download?id=${a.id}`}
            onRestore={setRestoring}
            onDelete={(a) => setConfirm({ kind: 'archive', item: a })}
          />
        </TabsContent>

        <TabsContent value="storage" className="mt-4">
          <div className="grid gap-3 sm:grid-cols-2 xl:grid-cols-3">
            {(dests.data || []).map((d) => (
              <DestinationCard key={d.id} d={d} onEdit={() => setDestEdit(d)} onDelete={() => setConfirm({ kind: 'dest', item: d })} />
            ))}
            <button type="button" onClick={() => setDestEdit('new')} className="flex min-h-44 flex-col items-center justify-center gap-2 rounded-lg border border-dashed text-sm text-muted-foreground transition-colors hover:border-primary/50 hover:text-foreground">
              <Plus className="h-5 w-5" />Add S3 or SFTP storage
            </button>
          </div>
        </TabsContent>

        <TabsContent value="activity" className="mt-4">
          <Card>
            <CardHeader className="pb-3"><CardTitle className="text-base">Recent runs</CardTitle><CardDescription>Backups and restores, newest first. Click one for its full log.</CardDescription></CardHeader>
            <CardContent><RunList runs={runs.data} onOpen={run.setRunId} /></CardContent>
          </Card>
        </TabsContent>
      </Tabs>

      <BackupJobDialog
        open={!!editing}
        job={editing && editing !== 'new' ? editing : null}
        onOpenChange={(o) => !o && setEditing(null)}
        onSave={(job) => saveJob.mutate(job)}
        saving={saveJob.isPending}
        destinations={dests.data || []}
        accounts={accounts}
      />
      <DestinationDialog open={!!destEdit} dest={destEdit && destEdit !== 'new' ? destEdit : null} onOpenChange={(o) => !o && setDestEdit(null)} />
      <RestoreDialog
        archive={restoring}
        onOpenChange={(o) => !o && setRestoring(null)}
        onRestore={(req) => { setRestoring(null); run.start(api.post('/api/backups/restore', req), 'Restore queued'); }}
      />
      <RunDialog runId={run.runId} endpoint="/api/backups/run" onClose={() => run.setRunId(null)} onDone={refresh} />
      <ConfirmDialog
        open={!!confirm}
        onOpenChange={(v) => !v && setConfirm(null)}
        title={confirm?.kind === 'job' ? `Delete "${confirm.item.name}"?` : confirm?.kind === 'dest' ? `Remove ${confirm?.item.name}?` : 'Delete this archive?'}
        description={confirm?.kind === 'job' ? 'The job stops running. Archives it already made are kept.' : confirm?.kind === 'dest' ? 'Archives already stored there are not deleted.' : 'Every stored copy is deleted. This cannot be undone.'}
        actionLabel="Delete"
        onConfirm={async () => {
          const { kind, item } = confirm;
          const url = kind === 'job' ? '/api/backups/jobs/delete' : kind === 'dest' ? '/api/backups/destinations/delete' : '/api/backups/archives/delete';
          try { const r = await api.post(url, { id: item.id }); toast.success(r.message); refresh(); } catch (e) { toast.error(e.message); }
          setConfirm(null);
        }}
      />
    </div>
  );
}

