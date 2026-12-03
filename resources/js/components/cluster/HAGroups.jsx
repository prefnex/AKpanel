import { useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { toast } from 'sonner';
import { CheckCircle2, HardDrive, Layers, Loader2, Pencil, Plus, Save, ShieldCheck, Square, Trash2, XCircle } from 'lucide-react';
import { Button } from '@/components/ui/button';
import { Badge } from '@/components/ui/badge';
import { Card } from '@/components/ui/card';
import { Input } from '@/components/ui/input';
import { Label } from '@/components/ui/label';
import { Skeleton } from '@/components/ui/skeleton';
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select';
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from '@/components/ui/dialog';
import ConfirmDialog from '@/components/app/ConfirmDialog';
import AdminTask from '@/components/security/AdminTask';
import { api } from '@/lib/api';
import { cn } from '@/lib/utils';

const EMPTY = {
  id: '', name: '', region: '', members: [], data_server: '',
  storage: { type: 'juicefs', endpoint: '', region: '', cache_gb: 10 },
  database: { mode: 'replica', members: [] },
  access_key: '', secret_key: '',
};

/** Chips: pick several servers. */
function ServerPicker({ servers, value, onChange, role }) {
  return (
    <div className="flex flex-wrap gap-1.5">
      {servers.map((s) => {
        const on = value.includes(s.id);
        const ok = (s.roles || []).includes(role);
        return (
          <button
            key={s.id}
            type="button"
            disabled={!ok}
            title={ok ? '' : `No ${role} role (set it on the Servers tab)`}
            onClick={() => onChange(on ? value.filter((x) => x !== s.id) : [...value, s.id])}
            className={cn('rounded-md border px-2 py-1 text-xs', on ? 'border-primary bg-primary/10 text-primary' : 'text-muted-foreground', !ok && 'opacity-40')}
          >
            {s.name}{s.region ? ` · ${s.region}` : ''}
          </button>
        );
      })}
    </div>
  );
}

function GroupDialog({ open, onOpenChange, initial, servers, onSaved }) {
  const [f, setF] = useState(initial);
  const [lastInit, setLastInit] = useState(initial);
  if (initial !== lastInit) { setLastInit(initial); setF(initial); }
  const save = useMutation({
    mutationFn: () => api.post('/api/cluster/groups', f),
    onSuccess: (r) => { toast.success(r.message); onSaved(); onOpenChange(false); },
    onError: (e) => toast.error(e.message, { duration: 12000 }),
  });
  const st = f.storage;
  const db = f.database;
  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="max-h-[90vh] overflow-y-auto sm:max-w-2xl">
        <DialogHeader>
          <DialogTitle>{f.id ? `Group ${f.name}` : 'New high-availability group'}</DialogTitle>
          <DialogDescription>Servers that serve the same websites with exactly the same files and databases. Any member can answer any visitor; a member that fails is taken out.</DialogDescription>
        </DialogHeader>
        <div className="space-y-4">
          <div className="grid gap-2 sm:grid-cols-2">
            <div className="space-y-1"><Label className="text-xs">Name</Label><Input value={f.name} onChange={(e) => setF({ ...f, name: e.target.value })} placeholder="e.g. Europe HA" /></div>
            <div className="space-y-1"><Label className="text-xs">Region</Label><Input value={f.region} onChange={(e) => setF({ ...f, region: e.target.value })} placeholder="e.g. Germany" /></div>
          </div>
          <div className="space-y-1">
            <Label className="text-xs">Web servers (serve the sites)</Label>
            <ServerPicker servers={servers} role="web" value={f.members} onChange={(v) => setF({ ...f, members: v })} />
          </div>
          <div className="space-y-1">
            <Label className="text-xs">Data server</Label>
            <Select value={f.data_server} onValueChange={(v) => setF({ ...f, data_server: v })}>
              <SelectTrigger><SelectValue placeholder="Choose" /></SelectTrigger>
              <SelectContent>{servers.map((s) => <SelectItem key={s.id} value={s.id}>{s.name}</SelectItem>)}</SelectContent>
            </Select>
            <p className="text-[11px] text-muted-foreground">Takes database writes in primary–replica mode and keeps the shared filesystem's index (JuiceFS metadata).</p>
          </div>

          <Card className="space-y-3 p-3">
            <p className="text-sm font-medium">Files</p>
            <div className="grid gap-2 sm:grid-cols-2">
              {[['juicefs', 'Object storage (S3, R2, Wasabi, MinIO) via JuiceFS', 'Files live in a bucket; every member mounts it like a disk, with a local cache.'],
                ['glusterfs', 'GlusterFS on the members', 'A full copy on every member with the storage role, kept in sync.']].map(([id, t, d]) => (
                <button key={id} type="button" onClick={() => setF({ ...f, storage: { ...st, type: id } })}
                  className={cn('rounded-lg border p-3 text-left', st.type === id ? 'border-primary bg-primary/5' : '')}>
                  <p className="text-sm font-medium">{t}</p><p className="text-xs text-muted-foreground">{d}</p>
                </button>
              ))}
            </div>
            {st.type === 'juicefs' && (
              <div className="grid gap-2 sm:grid-cols-2">
                <div className="space-y-1 sm:col-span-2"><Label className="text-xs">Bucket URL</Label><Input value={st.endpoint} onChange={(e) => setF({ ...f, storage: { ...st, endpoint: e.target.value.trim() } })} placeholder="https://s3.eu-central-1.amazonaws.com/my-bucket" className="font-mono text-xs" /></div>
                <div className="space-y-1"><Label className="text-xs">Access key {st.has_keys && <span className="text-success">(stored)</span>}</Label><Input value={f.access_key} onChange={(e) => setF({ ...f, access_key: e.target.value })} placeholder={st.has_keys ? 'unchanged' : ''} className="font-mono text-xs" /></div>
                <div className="space-y-1"><Label className="text-xs">Secret key</Label><Input type="password" value={f.secret_key} onChange={(e) => setF({ ...f, secret_key: e.target.value })} placeholder={st.has_keys ? 'unchanged' : ''} className="font-mono text-xs" /></div>
                <div className="space-y-1"><Label className="text-xs">Region (if the provider needs it)</Label><Input value={st.region} onChange={(e) => setF({ ...f, storage: { ...st, region: e.target.value.trim() } })} className="font-mono text-xs" /></div>
                <div className="space-y-1"><Label className="text-xs">Local cache per server (GB)</Label><Input type="number" min={1} value={st.cache_gb} onChange={(e) => setF({ ...f, storage: { ...st, cache_gb: Math.max(1, parseInt(e.target.value, 10) || 1) } })} className="font-mono" /></div>
              </div>
            )}
          </Card>

          <Card className="space-y-3 p-3">
            <p className="text-sm font-medium">Databases</p>
            <div className="grid gap-2 sm:grid-cols-2">
              {[['replica', 'Primary with replicas', 'Writes go to the data server; each replica keeps a live copy of the accounts\' databases.'],
                ['single', 'One database server', 'Every web server connects to the data server. No copies: back it up.'],
                ['galera', 'Galera cluster (not available yet)', 'It would merge each server\'s own panel database; coming later.']].map(([id, t, d]) => (
                <button key={id} type="button" disabled={id === 'galera'} onClick={() => setF({ ...f, database: { ...db, mode: id } })}
                  className={cn('rounded-lg border p-3 text-left disabled:cursor-not-allowed disabled:opacity-50', db.mode === id ? 'border-primary bg-primary/5' : '')}>
                  <p className="text-sm font-medium">{t}</p><p className="text-xs text-muted-foreground">{d}</p>
                </button>
              ))}
            </div>
            <div className="space-y-1">
              <Label className="text-xs">Database servers{db.mode === 'replica' ? ' (the data server is the primary; pick the replicas)' : ''}</Label>
              <ServerPicker servers={servers} role="database" value={db.members} onChange={(v) => setF({ ...f, database: { ...db, members: v } })} />
            </div>
          </Card>
        </div>
        <DialogFooter>
          <Button variant="outline" onClick={() => onOpenChange(false)}>Cancel</Button>
          <Button onClick={() => save.mutate()} disabled={save.isPending}>{save.isPending ? <Loader2 className="animate-spin" /> : <Save />}Save group</Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

/** HAGroups: the cluster's high-availability groups and their readiness. */
export default function HAGroups({ servers }) {
  const qc = useQueryClient();
  const q = useQuery({ queryKey: ['cluster', 'groups'], queryFn: () => api.get('/api/cluster/groups').then((r) => r.data) });
  const [editing, setEditing] = useState(null);
  const [deleting, setDeleting] = useState(null);
  const [stopping, setStopping] = useState(null);
  const [taskID, setTaskID] = useState('');
  const build = useMutation({
    mutationFn: (id) => api.post('/api/cluster/groups/build', { id }),
    onSuccess: (r) => { setTaskID(r.data?.task_id || ''); qc.invalidateQueries({ queryKey: ['cluster'] }); },
    onError: (e) => toast.error(e.message, { duration: 12000 }),
  });
  const certs = useMutation({
    mutationFn: () => api.post('/api/cluster/cert-sync', {}),
    onSuccess: (r) => toast.success(r.message),
    onError: (e) => toast.error(e.message, { duration: 12000 }),
  });
  const stop = useMutation({
    mutationFn: (id) => api.post('/api/cluster/groups/teardown', { id }),
    onSuccess: (r) => { toast.success(r.message); setStopping(null); qc.invalidateQueries({ queryKey: ['cluster'] }); },
    onError: (e) => toast.error(e.message, { duration: 12000 }),
  });
  const refresh = () => qc.invalidateQueries({ queryKey: ['cluster'] });
  const del = useMutation({
    mutationFn: (id) => api.post('/api/cluster/groups/delete', { id }),
    onSuccess: (r) => { toast.success(r.message); setDeleting(null); refresh(); },
    onError: (e) => toast.error(e.message),
  });
  if (q.isLoading) return <Skeleton className="h-48" />;
  const groups = q.data || [];

  return (
    <div className="space-y-4">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <p className="max-w-3xl text-xs text-muted-foreground">A group needs at least two web servers in one region, a data server, shared storage for the files and a database mode. Save a group and fix what its checks report; building it (storage, database cluster, shared sessions, DNS failover) is the next step.</p>
        <Button onClick={() => setEditing({ ...EMPTY })}><Plus />New group</Button>
      </div>
      <AdminTask id={taskID} onDone={refresh} />
      {groups.length === 0 && <Card className="p-6 text-sm text-muted-foreground">No groups yet.</Card>}
      {groups.map((g) => {
        const failed = g.checks.filter((c) => !c.ok);
        return (
          <Card key={g.id} className="space-y-3 p-4">
            <div className="flex flex-wrap items-start justify-between gap-2">
              <div>
                <p className="flex items-center gap-2 font-semibold"><Layers className="h-4 w-4 text-muted-foreground" />{g.name}
                  <Badge variant={g.status === 'ready' ? 'success' : g.status === 'error' ? 'danger' : g.status === 'storage-ready' ? 'warning' : 'muted'}>{g.status}</Badge>
                  {g.ready ? <Badge variant="success">Checks pass</Badge> : <Badge variant="warning">{failed.length} check{failed.length === 1 ? '' : 's'} to fix</Badge>}
                </p>
                <p className="text-xs text-muted-foreground">
                  {g.region || 'no region'} · web: {g.members.map((m) => g.names[m] || m).join(', ')} · data server: {g.names[g.data_server] || g.data_server}
                </p>
                {g.error && <p className="text-xs text-destructive">{g.error}</p>}
                {g.status === 'ready' && (
                  <p className="text-xs text-muted-foreground">
                    Accounts: {Object.keys(g.accounts || {}).length ? Object.keys(g.accounts).sort().join(', ') : 'none yet — choose "Group: ' + g.name + '" as the server when you create an account'}
                    {(g.domains || []).length > 0 && <> · Domains: {g.domains.join(', ')}</>}
                  </p>
                )}
                {g.status === 'storage-ready' && <p className="text-xs text-warning">Shared files are mounted on every member; the databases are not built yet (build again).</p>}
                {g.status === 'ready' && <p className="text-xs text-success">Built: shared files at /srv/akpanel/ha/{g.id} on every member, databases {g.database.mode === 'single' ? 'on the data server' : g.database.mode === 'galera' ? 'in a Galera cluster' : 'replicating from the data server'}, sessions in a shared Redis.</p>}
                <p className="text-xs text-muted-foreground">
                  Files: {g.storage.type === 'juicefs' ? `JuiceFS on ${g.storage.endpoint}` : g.storage.type === 'nfs' ? `NFS on ${g.names[g.storage.server] || g.storage.server}` : 'GlusterFS'} · Databases: {g.database.mode === 'galera' ? 'Galera' : g.database.mode === 'single' ? 'one server' : 'primary with replicas'} on {g.database.members.map((m) => g.names[m] || m).join(', ')}
                </p>
              </div>
              <div className="flex gap-1">
                {(g.status === 'draft' || g.status === 'error') && (
                  <>
                    <Button size="sm" onClick={() => build.mutate(g.id)} disabled={!g.ready || build.isPending} title={g.ready ? '' : 'Fix the checks first'}>{build.isPending ? <Loader2 className="animate-spin" /> : <HardDrive />}Build group</Button>
                    <Button size="sm" variant="outline" onClick={() => setEditing({ ...EMPTY, ...g, access_key: '', secret_key: '' })}><Pencil />Edit</Button>
                    <Button size="sm" variant="ghost" className="text-destructive" onClick={() => setDeleting(g)}><Trash2 />Delete</Button>
                  </>
                )}
                {g.status === 'ready' && Object.keys(g.accounts || {}).length > 0 && (
                  <Button size="sm" variant="outline" onClick={() => certs.mutate()} disabled={certs.isPending} title="Copy each account's certificate from the server that issues it to the other members (also done every 10 minutes)">
                    {certs.isPending ? <Loader2 className="animate-spin" /> : <ShieldCheck />}Copy certificates
                  </Button>
                )}
                {['storage-ready', 'ready'].includes(g.status) && <Button size="sm" variant="outline" onClick={() => setStopping(g)} disabled={Object.keys(g.accounts || {}).length > 0} title={Object.keys(g.accounts || {}).length > 0 ? 'Delete the group\'s accounts first' : ''}><Square />Take down</Button>}
              </div>
            </div>
            <div className="grid gap-1 border-t pt-3 sm:grid-cols-2">
              {g.checks.map((c, i) => (
                <div key={i} className="flex items-start gap-2 text-xs">
                  {c.ok ? <CheckCircle2 className="mt-0.5 h-3.5 w-3.5 shrink-0 text-success" /> : <XCircle className="mt-0.5 h-3.5 w-3.5 shrink-0 text-destructive" />}
                  <span><span className="font-medium">{c.server}</span> · {c.title}{!c.ok && c.detail ? <span className="text-muted-foreground"> — {c.detail}</span> : null}</span>
                </div>
              ))}
            </div>
          </Card>
        );
      })}
      {editing && <GroupDialog open={!!editing} onOpenChange={(o) => !o && setEditing(null)} initial={editing} servers={servers} onSaved={refresh} />}
      <ConfirmDialog
        open={!!stopping}
        onOpenChange={(o) => !o && setStopping(null)}
        title={`Stop the shared storage of ${stopping?.name}?`}
        description="The mounts and the metadata store stop on every member. The files stay in the bucket or on the bricks; building again brings them back."
        actionLabel="Stop storage"
        onConfirm={() => stop.mutate(stopping.id)}
      />
      <ConfirmDialog
        open={!!deleting}
        onOpenChange={(o) => !o && setDeleting(null)}
        title={`Delete the group ${deleting?.name}?`}
        description="Only the group's definition is removed; no server is changed."
        actionLabel="Delete"
        onConfirm={() => del.mutate(deleting.id)}
      />
    </div>
  );
}
