import { useEffect, useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { toast } from 'sonner';
import { Copy, Crown, Globe, Link2, Loader2, Lock, LogOut, Plus, RefreshCw, Save, Server, Trash2, Unplug } from 'lucide-react';
import { Button } from '@/components/ui/button';
import { Badge } from '@/components/ui/badge';
import { Card } from '@/components/ui/card';
import { Input } from '@/components/ui/input';
import { Label } from '@/components/ui/label';
import { Skeleton } from '@/components/ui/skeleton';
import { Switch } from '@/components/ui/switch';
import { Textarea } from '@/components/ui/textarea';
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from '@/components/ui/dialog';
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs';
import PageHeader from '@/components/app/PageHeader';
import ConfirmDialog from '@/components/app/ConfirmDialog';
import { api } from '@/lib/api';
import { cn } from '@/lib/utils';
import HAGroups from './HAGroups';

const mb = (v) => (v >= 1024 ? `${(v / 1024).toFixed(v >= 10240 ? 0 : 1)} GB` : `${v || 0} MB`);
const ago = (t) => {
  if (!t) return 'never';
  const s = Math.max(0, Math.floor(Date.now() / 1000 - t));
  if (s < 60) return `${s}s ago`;
  if (s < 3600) return `${Math.floor(s / 60)} min ago`;
  return `${Math.floor(s / 3600)} h ago`;
};

function Bar({ used, total, label }) {
  const pct = total ? Math.min(100, (used / total) * 100) : 0;
  return (
    <div>
      <div className="flex justify-between text-[11px] text-muted-foreground"><span>{label}</span><span>{mb(used)} / {mb(total)}</span></div>
      <div className="mt-1 h-1.5 overflow-hidden rounded bg-muted"><div className={pct > 90 ? 'h-full bg-destructive' : pct > 75 ? 'h-full bg-warning' : 'h-full bg-primary'} style={{ width: `${pct}%` }} /></div>
    </div>
  );
}

/** ServerCard: one server's health and capacity. */
function ServerCard({ title, badge, info, status, footer, children }) {
  const i = info || {};
  const down = Object.entries(i.services || {}).filter(([, up]) => !up).map(([k]) => k);
  return (
    <Card className="space-y-3 p-4">
      <div className="flex flex-wrap items-start justify-between gap-2">
        <div className="min-w-0">
          <p className="flex items-center gap-2 font-semibold"><Server className="h-4 w-4 text-muted-foreground" />{title}{badge}</p>
          <p className="text-xs text-muted-foreground">{i.hostname || '—'} · {i.ipv4 || '—'} · {i.os || ''} · AKpanel {i.version || '?'}</p>
        </div>
        {status}
      </div>
      {info ? (
        <>
          <div className="grid gap-3 sm:grid-cols-3">
            <div><p className="text-[11px] text-muted-foreground">Load (1 min) / CPUs</p><p className="text-sm font-medium">{(i.load1 || 0).toFixed(2)} / {i.cpus}</p></div>
            <Bar label="Memory in use" used={(i.mem_total_mb || 0) - (i.mem_avail_mb || 0)} total={i.mem_total_mb} />
            <Bar label="Disk in use" used={(i.disk_total_mb || 0) - (i.disk_free_mb || 0)} total={i.disk_total_mb} />
          </div>
          <p className="text-xs text-muted-foreground">
            {i.accounts} account{i.accounts === 1 ? '' : 's'} · PHP {(i.php || []).join(', ') || '—'}
            {down.length > 0 && <span className="text-destructive"> · not running: {down.join(', ')}</span>}
          </p>
        </>
      ) : <p className="text-xs text-muted-foreground">No report yet.</p>}
      {children}
      {footer}
    </Card>
  );
}

const ROLES = [['web', 'Web'], ['database', 'Database'], ['storage', 'Storage'], ['mail', 'Mail'], ['dns', 'DNS']];

/** RoleChips: the jobs a server does in the cluster. */
function RoleChips({ value, onChange }) {
  return (
    <div className="flex flex-wrap items-center gap-1">
      <span className="mr-1 text-xs text-muted-foreground">Roles</span>
      {ROLES.map(([id, label]) => {
        const on = value.includes(id);
        return (
          <button key={id} type="button" onClick={() => onChange(on ? value.filter((x) => x !== id) : [...value, id])}
            className={cn('rounded-md border px-2 py-0.5 text-[11px]', on ? 'border-primary bg-primary/10 text-primary' : 'text-muted-foreground')}>
            {label}
          </button>
        );
      })}
    </div>
  );
}

function NodeEditor({ node, onSave, busy }) {
  const init = () => ({ name: node.name, region: node.region || '', weight: node.weight, accepting: node.accepting, roles: node.roles || [] });
  const [f, setF] = useState(init);
  useEffect(() => { setF(init()); }, [node]); // eslint-disable-line react-hooks/exhaustive-deps
  return (
    <div className="space-y-2 border-t pt-3">
    <RoleChips value={f.roles} onChange={(roles) => setF({ ...f, roles })} />
    <div className="grid items-end gap-2 sm:grid-cols-[1fr_1fr_6rem_auto_auto]">
      <div className="space-y-1"><Label className="text-xs">Name</Label><Input value={f.name} onChange={(e) => setF({ ...f, name: e.target.value })} className="h-8" /></div>
      <div className="space-y-1"><Label className="text-xs">Region</Label><Input value={f.region} onChange={(e) => setF({ ...f, region: e.target.value })} placeholder="e.g. Germany" className="h-8" /></div>
      <div className="space-y-1"><Label className="text-xs">Weight</Label><Input type="number" min={0} max={1000} value={f.weight} onChange={(e) => setF({ ...f, weight: Math.max(0, parseInt(e.target.value, 10) || 0) })} className="h-8 font-mono" /></div>
      <label className="flex h-8 items-center gap-2 text-xs"><Switch checked={f.accepting} onCheckedChange={(v) => setF({ ...f, accepting: v })} />New accounts</label>
      <Button size="sm" variant="outline" onClick={() => onSave({ id: node.id, ...f })} disabled={busy}><Save />Save</Button>
    </div>
    </div>
  );
}

/** PrimarySettings: whether the primary hosts accounts itself, and its weight. */
function PrimarySettings({ cfg, onSave, busy }) {
  const init = () => ({ host_accounts: !cfg.no_local_accounts, weight: cfg.weight || 100, roles: cfg.roles || [] });
  const [f, setF] = useState(init);
  useEffect(() => { setF(init()); }, [cfg]); // eslint-disable-line react-hooks/exhaustive-deps
  return (
    <div className="space-y-2 border-t pt-3">
    <RoleChips value={f.roles} onChange={(roles) => setF({ ...f, roles })} />
    <div className="grid items-end gap-2 sm:grid-cols-[auto_6rem_auto]">
      <label className="flex h-8 items-center gap-2 text-xs"><Switch checked={f.host_accounts} onCheckedChange={(v) => setF({ ...f, host_accounts: v })} />Hosts accounts itself</label>
      <div className="space-y-1"><Label className="text-xs">Weight</Label><Input type="number" min={0} max={1000} value={f.weight} onChange={(e) => setF({ ...f, weight: Math.max(0, parseInt(e.target.value, 10) || 0) })} className="h-8 font-mono" /></div>
      <Button size="sm" variant="outline" onClick={() => onSave({ name: cfg.name, address: cfg.address, region: cfg.region || '', ...f })} disabled={busy}><Save />Save</Button>
    </div>
    </div>
  );
}

/** DNSCard: zone replication across the cluster. */
function DNSCard({ dns, isPrimary, onSync, busy }) {
  if (!dns) return null;
  return (
    <Card className="space-y-3 p-4">
      <div className="flex flex-wrap items-start justify-between gap-2">
        <div>
          <p className="flex items-center gap-2 font-semibold"><Globe className="h-4 w-4 text-muted-foreground" />DNS replication {dns.active ? <Badge variant="success">On</Badge> : <Badge variant="muted">Not yet applied</Badge>}</p>
          <p className="text-xs text-muted-foreground">Every server masters the zones of its own accounts and serves all the others as a secondary (zone transfers signed with the cluster key, notified on every change). Name any two servers of the cluster as the nameservers of a domain, ideally in different places.</p>
        </div>
        {isPrimary && <Button size="sm" variant="outline" onClick={onSync} disabled={busy}>{busy ? <Loader2 className="animate-spin" /> : <RefreshCw />}Sync DNS now</Button>}
      </div>
      <div className="grid gap-3 text-sm sm:grid-cols-3">
        <div><p className="text-[11px] text-muted-foreground">Zones in the cluster</p><p className="font-medium">{dns.zones || 0}</p></div>
        <div><p className="text-[11px] text-muted-foreground">Mastered here</p><p className="font-medium">{dns.local || 0}</p></div>
        <div><p className="text-[11px] text-muted-foreground">Served here as secondary</p><p className="font-medium">{dns.secondary || 0}</p></div>
      </div>
      {(dns.per_server || []).length > 0 && (
        <p className="text-xs text-muted-foreground">Masters: {dns.per_server.map((p) => `${p.name} (${p.ip}) ${p.zones}`).join(' · ')}</p>
      )}
      {(dns.conflicts || []).length > 0 && <p className="text-xs text-warning">Hosted on two servers (the first one wins): {dns.conflicts.join(', ')}</p>}
      {dns.last_error && <p className="text-xs text-destructive">{dns.last_error}</p>}
      {dns.last_apply > 0 && <p className="text-[11px] text-muted-foreground">Last applied here {new Date(dns.last_apply * 1000).toLocaleString()}</p>}
    </Card>
  );
}

/** WGCard: the cluster's encrypted private network. */
function WGCard({ onOp, busy }) {
  const q = useQuery({ queryKey: ['cluster', 'wg'], queryFn: () => api.get('/api/cluster/wg').then((r) => r.data), refetchInterval: 30000 });
  const w = q.data;
  if (!w) return null;
  const now = Date.now() / 1000;
  return (
    <Card className="space-y-3 p-4">
      <div className="flex flex-wrap items-start justify-between gap-2">
        <div>
          <p className="flex items-center gap-2 font-semibold"><Lock className="h-4 w-4 text-muted-foreground" />Private network {w.enabled ? <Badge variant="success">On</Badge> : <Badge variant="muted">Off</Badge>}</p>
          <p className="text-xs text-muted-foreground">An encrypted WireGuard mesh between every server (10.88.0.0/24, UDP 51888). Group files, databases and sessions travel over it instead of the public network; only servers holding a cluster key can use it.</p>
        </div>
        <div className="flex gap-2">
          <Button size="sm" onClick={() => onOp(w.enabled ? 'wg-on' : 'wg-on')} disabled={busy}>{busy ? <Loader2 className="animate-spin" /> : <Lock />}{w.enabled ? 'Sync' : 'Turn on'}</Button>
          {w.enabled && <Button size="sm" variant="ghost" onClick={() => onOp('wg-off')} disabled={busy}>Turn off</Button>}
        </div>
      </div>
      {w.enabled && (
        <div className="grid gap-2 sm:grid-cols-3">
          {w.members.map((m) => {
            const fresh = m.self || (m.last_handshake && now - m.last_handshake < 180);
            return (
              <div key={m.server} className="rounded-md border p-2 text-xs">
                <p className="flex items-center justify-between font-medium">{m.name}<span className={cn('h-2 w-2 rounded-full', fresh ? 'bg-success' : 'bg-destructive')} /></p>
                <p className="font-mono text-muted-foreground">{m.address} · {m.endpoint}</p>
                <p className="text-muted-foreground">{m.self ? 'this server' : m.last_handshake ? `handshake ${Math.round(now - m.last_handshake)}s ago` : 'no handshake yet'}</p>
              </div>
            );
          })}
        </div>
      )}
    </Card>
  );
}

/** ServersPage: the multi-server cluster (create, join, add, remove, health). */
export default function ServersPage() {
  const qc = useQueryClient();
  const q = useQuery({ queryKey: ['cluster'], queryFn: () => api.get('/api/cluster').then((r) => r.data), refetchInterval: 30000 });
  const [init, setInit] = useState({ name: '', address: '', region: '' });
  const [join, setJoin] = useState({ code: '', address: '' });
  const [adding, setAdding] = useState(false);
  const [add, setAdd] = useState({ name: '', ip: '', region: '' });
  const [code, setCode] = useState(null);
  const [removing, setRemoving] = useState(null);
  const [confirm, setConfirm] = useState('');
  useEffect(() => {
    if (q.data?.self && !init.address) setInit((v) => ({ ...v, name: q.data.self.hostname || '', address: q.data.self.ipv4 || '' }));
    if (q.data?.self && !join.address) setJoin((v) => ({ ...v, address: q.data.self.ipv4 || '' }));
  }, [q.data]); // eslint-disable-line react-hooks/exhaustive-deps

  const op = useMutation({
    mutationFn: ({ name, body }) => api.post(`/api/cluster/${name}`, body || {}),
    onSuccess: (r, v) => {
      if (v.name === 'join-code') { setCode(r.data); setAdding(false); setAdd({ name: '', ip: '', region: '' }); } else toast.success(r.message);
      setRemoving(null); setConfirm('');
      qc.invalidateQueries({ queryKey: ['cluster'] });
    },
    onError: (e) => toast.error(e.message, { duration: 12000 }),
  });

  if (q.isLoading) return <Skeleton className="h-96" />;
  const d = q.data;
  const cfg = d.config;
  const busy = op.isPending;

  return (
    <div className="space-y-6">
      <PageHeader
        title="Servers"
        description="Run several servers as one: a primary that keeps the list, places new accounts on the best server and forwards every account action to the server it lives on, and nodes that host them. Servers talk only over mutual TLS on port 2090, with certificates from the cluster's own authority."
        actions={cfg.role === 'primary' && (
          <div className="flex gap-2">
            <Button variant="outline" onClick={() => op.mutate({ name: 'poll' })} disabled={busy}><RefreshCw />Check now</Button>
            <Button onClick={() => setAdding(true)}><Plus />Add server</Button>
          </div>
        )}
      />

      {cfg.role === 'standalone' && (
        <div className="grid gap-4 lg:grid-cols-2">
          <Card className="space-y-3 p-4">
            <p className="flex items-center gap-2 font-medium"><Crown className="h-4 w-4 text-warning" />Make this server the primary</p>
            <p className="text-xs text-muted-foreground">Starts a cluster with this server at its head. Then add the other servers from here with a one-time join code.</p>
            <div className="grid gap-2 sm:grid-cols-3">
              <div className="space-y-1"><Label className="text-xs">Name</Label><Input value={init.name} onChange={(e) => setInit({ ...init, name: e.target.value })} /></div>
              <div className="space-y-1"><Label className="text-xs">Address the others reach</Label><Input value={init.address} onChange={(e) => setInit({ ...init, address: e.target.value.trim() })} className="font-mono text-xs" /></div>
              <div className="space-y-1"><Label className="text-xs">Region</Label><Input value={init.region} onChange={(e) => setInit({ ...init, region: e.target.value })} placeholder="e.g. Germany" /></div>
            </div>
            <Button onClick={() => op.mutate({ name: 'init', body: init })} disabled={busy}>{busy ? <Loader2 className="animate-spin" /> : <Crown />}Create cluster</Button>
          </Card>
          <Card className="space-y-3 p-4">
            <p className="flex items-center gap-2 font-medium"><Link2 className="h-4 w-4 text-primary" />Join a cluster</p>
            <p className="text-xs text-muted-foreground">On the primary: Servers → Add server, with this server's IP. Paste the code here. The server must not host accounts yet.</p>
            <div className="space-y-1"><Label className="text-xs">Join code</Label><Textarea value={join.code} onChange={(e) => setJoin({ ...join, code: e.target.value.trim() })} rows={3} className="font-mono text-xs" placeholder="akpj1.…" /></div>
            <div className="space-y-1"><Label className="text-xs">This server's address (as the primary reaches it)</Label><Input value={join.address} onChange={(e) => setJoin({ ...join, address: e.target.value.trim() })} className="font-mono text-xs" /></div>
            <Button onClick={() => op.mutate({ name: 'join', body: join })} disabled={busy || !join.code}>{busy ? <Loader2 className="animate-spin" /> : <Link2 />}Join</Button>
          </Card>
        </div>
      )}

      {cfg.role === 'node' && (
        <ServerCard
          title={cfg.name}
          badge={<Badge variant="info">Node</Badge>}
          info={d.self}
          status={<Badge variant="success">Member of {cfg.primary_name || 'the cluster'}</Badge>}
          footer={(
            <div className="flex flex-wrap items-center justify-between gap-2 border-t pt-3 text-xs text-muted-foreground">
              <span>Primary at <span className="font-mono">{cfg.primary_addr}</span> · region {cfg.region || '—'} · since {new Date(cfg.since * 1000).toLocaleDateString()}</span>
              <Button size="sm" variant="outline" onClick={() => setConfirm('leave')}><LogOut />Leave cluster</Button>
            </div>
          )}
        />
      )}

      {cfg.role === 'primary' && <WGCard busy={busy} onOp={(name) => op.mutate({ name })} />}
      {cfg.role !== 'standalone' && <DNSCard dns={d.dns} isPrimary={cfg.role === 'primary'} busy={busy} onSync={() => op.mutate({ name: 'dns-sync' })} />}

      {cfg.role === 'primary' && (
        <Tabs defaultValue="servers">
        <TabsList>
          <TabsTrigger value="servers">Servers ({d.nodes.length + 1})</TabsTrigger>
          <TabsTrigger value="ha">High availability</TabsTrigger>
        </TabsList>
        <TabsContent value="ha" className="pt-3">
          <HAGroups servers={[{ id: 'primary', name: cfg.name, region: cfg.region, roles: cfg.roles || [] }, ...d.nodes.map((n) => ({ id: n.id, name: n.name, region: n.region, roles: n.roles || [] }))]} />
        </TabsContent>
        <TabsContent value="servers" className="pt-3">
        <div className="space-y-4">
          <ServerCard
            title={cfg.name}
            badge={<Badge variant="warning"><Crown className="mr-1 h-3 w-3" />Primary</Badge>}
            info={d.self}
            status={<Badge variant="success">This server</Badge>}
            footer={(
              <div className="flex flex-wrap items-center justify-between gap-2 text-xs text-muted-foreground">
                <span>Reached at <span className="font-mono">{cfg.address}:{d.port}</span> · region {cfg.region || '—'}</span>
                {d.nodes.length === 0 && <Button size="sm" variant="ghost" onClick={() => setConfirm('dissolve')}><Unplug />Dissolve cluster</Button>}
              </div>
            )}
          >
            <PrimarySettings cfg={cfg} busy={busy} onSave={(body) => op.mutate({ name: 'self', body })} />
          </ServerCard>
          {d.nodes.map((n) => (
            <ServerCard
              key={n.id}
              title={n.name}
              badge={<Badge variant="info">Node</Badge>}
              info={n.info}
              status={(
                <div className="text-right">
                  {n.status === 'online' ? <Badge variant="success">Online</Badge> : <Badge variant="danger">Offline</Badge>}
                  <p className="text-[11px] text-muted-foreground">seen {ago(n.last_seen)}</p>
                </div>
              )}
              footer={(
                <div className="flex flex-wrap items-center justify-between gap-2 text-xs text-muted-foreground">
                  <span><span className="font-mono">{n.address}</span>{!n.accepting && <Badge variant="muted" className="ml-2">No new accounts</Badge>}{n.error && <span className="ml-2 text-destructive">{n.error}</span>}</span>
                  <Button size="sm" variant="ghost" className="text-destructive" onClick={() => setRemoving(n)}><Trash2 />Remove</Button>
                </div>
              )}
            >
              <NodeEditor node={n} busy={busy} onSave={(body) => op.mutate({ name: 'node', body })} />
            </ServerCard>
          ))}
          {d.pending_joins.length > 0 && (
            <Card className="p-4 text-xs text-muted-foreground">
              Waiting to join: {d.pending_joins.map((j) => `${j.name} (${j.ip}, code valid until ${new Date(j.expires * 1000).toLocaleTimeString()})`).join(' · ')}
            </Card>
          )}
          {d.nodes.length === 0 && <Card className="p-6 text-sm text-muted-foreground">No other servers yet. Add one: install AKpanel on it, then use Add server here.</Card>}
        </div>
        </TabsContent>
        </Tabs>
      )}

      <Dialog open={adding} onOpenChange={setAdding}>
        <DialogContent className="sm:max-w-md">
          <DialogHeader>
            <DialogTitle>Add a server</DialogTitle>
            <DialogDescription>Install AKpanel on the new server first. The code works once, within an hour, and only from the IP you enter; that IP is also let through the firewall to port {d.port}.</DialogDescription>
          </DialogHeader>
          <div className="space-y-3">
            <div className="space-y-1"><Label className="text-xs">Name</Label><Input value={add.name} onChange={(e) => setAdd({ ...add, name: e.target.value })} placeholder="e.g. Frankfurt 2" /></div>
            <div className="space-y-1"><Label className="text-xs">Its IP address</Label><Input value={add.ip} onChange={(e) => setAdd({ ...add, ip: e.target.value.trim() })} className="font-mono" placeholder="203.0.113.20" /></div>
            <div className="space-y-1"><Label className="text-xs">Region</Label><Input value={add.region} onChange={(e) => setAdd({ ...add, region: e.target.value })} placeholder="e.g. Germany" /></div>
          </div>
          <DialogFooter>
            <Button variant="outline" onClick={() => setAdding(false)}>Cancel</Button>
            <Button onClick={() => op.mutate({ name: 'join-code', body: add })} disabled={busy || !add.name || !add.ip}>{busy ? <Loader2 className="animate-spin" /> : <Plus />}Create join code</Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>

      <Dialog open={!!code} onOpenChange={(o) => !o && setCode(null)}>
        <DialogContent className="sm:max-w-lg">
          <DialogHeader>
            <DialogTitle>Join code</DialogTitle>
            <DialogDescription>On the new server: Servers → Join a cluster, and paste it. It works once, until {code ? new Date(code.expires * 1000).toLocaleTimeString() : ''}.</DialogDescription>
          </DialogHeader>
          <Textarea readOnly value={code?.code || ''} rows={4} className="font-mono text-xs" onFocus={(e) => e.target.select()} />
          <DialogFooter>
            <Button onClick={() => { navigator.clipboard?.writeText(code.code); toast.success('Copied'); }}><Copy />Copy</Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>

      <ConfirmDialog
        open={!!removing}
        onOpenChange={(o) => !o && setRemoving(null)}
        title={`Remove ${removing?.name} from the cluster?`}
        description="It is told to leave and forgets the cluster's certificates. It keeps running as a standalone server. A server that still hosts accounts cannot be removed."
        actionLabel="Remove"
        onConfirm={() => op.mutate({ name: 'remove', body: { id: removing.id } })}
      />
      <ConfirmDialog
        open={confirm === 'leave'}
        onOpenChange={(o) => !o && setConfirm('')}
        title="Leave the cluster?"
        description="This server forgets the cluster and becomes standalone. The primary is told too."
        actionLabel="Leave"
        onConfirm={() => op.mutate({ name: 'leave' })}
      />
      <ConfirmDialog
        open={confirm === 'dissolve'}
        onOpenChange={(o) => !o && setConfirm('')}
        title="Dissolve the cluster?"
        description="The cluster's certificate authority is deleted and this server becomes standalone. Servers would have to join a new cluster."
        actionLabel="Dissolve"
        onConfirm={() => op.mutate({ name: 'dissolve' })}
      />
    </div>
  );
}
