import { useEffect, useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { toast } from 'sonner';
import { Cloud, CloudOff, Eraser, Loader2, Pencil, Plus, Trash2, Upload } from 'lucide-react';
import { Button } from '@/components/ui/button';
import { Badge } from '@/components/ui/badge';
import { Card } from '@/components/ui/card';
import { Input } from '@/components/ui/input';
import { Label } from '@/components/ui/label';
import { Skeleton } from '@/components/ui/skeleton';
import { Switch } from '@/components/ui/switch';
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select';
import {
  Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle,
} from '@/components/ui/dialog';
import PageHeader from '@/components/app/PageHeader';
import EmptyState from '@/components/app/EmptyState';
import ConfirmDialog from '@/components/app/ConfirmDialog';
import { api } from '@/lib/api';
import { CopyButton } from '../clientUI';

const TYPES = ['A', 'AAAA', 'CNAME', 'MX', 'TXT', 'SRV', 'CAA', 'NS'];
const SSL_MODES = { off: 'Off', flexible: 'Flexible', full: 'Full', strict: 'Full (strict)' };

function Connect() {
  const qc = useQueryClient();
  const [token, setToken] = useState('');
  const connect = useMutation({
    mutationFn: () => api.post('/api/client/cloudflare/connect', { token }),
    onSuccess: (r) => { toast.success(r.message); setToken(''); qc.invalidateQueries({ queryKey: ['client', 'cloudflare'] }); },
    onError: (e) => toast.error(e.message, { duration: 10000 }),
  });
  return (
    <Card className="max-w-2xl space-y-4 p-5">
      <div>
        <p className="font-medium">Connect your Cloudflare account</p>
        <p className="mt-1 text-sm text-muted-foreground">
          In Cloudflare open My Profile → API Tokens → Create Token, use the "Edit zone DNS" template and add the permissions Zone → Zone Settings: Edit and Zone → Cache Purge: Purge, for the zones you host here. The token is stored privately on this server.
        </p>
      </div>
      <form onSubmit={(e) => { e.preventDefault(); connect.mutate(); }} className="flex flex-col gap-2 sm:flex-row">
        <Input type="password" value={token} onChange={(e) => setToken(e.target.value)} placeholder="API token" className="font-mono" autoComplete="off" />
        <Button type="submit" disabled={connect.isPending || token.length < 30}>{connect.isPending ? <Loader2 className="animate-spin" /> : <Cloud />}Connect</Button>
      </form>
    </Card>
  );
}

function RecordDialog({ value, domain, onClose }) {
  const qc = useQueryClient();
  const [r, setR] = useState({ type: 'A', name: '', content: '', ttl: 1, proxied: false });
  useEffect(() => { if (value) setR({ type: 'A', name: '', content: '', ttl: 1, proxied: false, ...value, name: value.name ? value.name.replace(new RegExp(`\\.?${domain.replace(/\./g, '\\.')}$`), '') || '@' : '' }); }, [value, domain]);
  const set = (k) => (v) => setR((x) => ({ ...x, [k]: v }));
  const save = useMutation({
    mutationFn: () => api.post('/api/client/cloudflare/record', {
      domain,
      record: { ...r, name: !r.name || r.name === '@' ? domain : `${r.name}.${domain}`, ttl: Number(r.ttl) || 1, priority: ['MX', 'SRV'].includes(r.type) ? Number(r.priority ?? 10) : undefined },
    }),
    onSuccess: (x) => { toast.success(x.message); qc.invalidateQueries({ queryKey: ['client', 'cloudflare', 'zone', domain] }); onClose(); },
    onError: (e) => toast.error(e.message, { duration: 10000 }),
  });
  const proxiable = ['A', 'AAAA', 'CNAME'].includes(r.type);
  return (
    <Dialog open={!!value} onOpenChange={(o) => !o && onClose()}>
      <DialogContent className="sm:max-w-lg">
        <DialogHeader>
          <DialogTitle>{value?.id ? 'Edit record' : 'Add record'} · {domain}</DialogTitle>
          <DialogDescription>Saved straight to Cloudflare.</DialogDescription>
        </DialogHeader>
        <form onSubmit={(e) => { e.preventDefault(); save.mutate(); }} className="space-y-4">
          <div className="grid gap-3 sm:grid-cols-[8rem_1fr]">
            <div className="space-y-2">
              <Label>Type</Label>
              <Select value={r.type} onValueChange={set('type')}>
                <SelectTrigger><SelectValue /></SelectTrigger>
                <SelectContent>{TYPES.map((t) => <SelectItem key={t} value={t}>{t}</SelectItem>)}</SelectContent>
              </Select>
            </div>
            <div className="space-y-2">
              <Label htmlFor="cf-name">Name</Label>
              <Input id="cf-name" value={r.name} onChange={(e) => set('name')(e.target.value)} placeholder="@ or www" className="font-mono" />
            </div>
          </div>
          <div className="space-y-2">
            <Label htmlFor="cf-content">{r.type === 'CNAME' ? 'Target' : r.type === 'MX' ? 'Mail server' : 'Content'}</Label>
            <Input id="cf-content" value={r.content} onChange={(e) => set('content')(e.target.value)} className="font-mono" required />
          </div>
          <div className="grid gap-3 sm:grid-cols-2">
            <div className="space-y-2">
              <Label>TTL</Label>
              <Select value={String(r.ttl)} onValueChange={(v) => set('ttl')(Number(v))}>
                <SelectTrigger><SelectValue /></SelectTrigger>
                <SelectContent>{[[1, 'Auto'], [300, '5 min'], [3600, '1 hour'], [86400, '1 day']].map(([v, l]) => <SelectItem key={v} value={String(v)}>{l}</SelectItem>)}</SelectContent>
              </Select>
            </div>
            {['MX', 'SRV'].includes(r.type) && (
              <div className="space-y-2">
                <Label htmlFor="cf-prio">Priority</Label>
                <Input id="cf-prio" type="number" value={r.priority ?? 10} onChange={(e) => set('priority')(e.target.value)} />
              </div>
            )}
          </div>
          {proxiable && <label className="flex items-center gap-2 text-sm"><Switch checked={r.proxied} onCheckedChange={set('proxied')} />Proxied through Cloudflare (orange cloud)</label>}
          <DialogFooter>
            <Button type="button" variant="outline" onClick={onClose}>Cancel</Button>
            <Button type="submit" disabled={save.isPending}>{save.isPending && <Loader2 className="animate-spin" />}Save</Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}

function ZonePanel({ zone }) {
  const qc = useQueryClient();
  const domain = zone.name;
  const z = useQuery({ queryKey: ['client', 'cloudflare', 'zone', domain], queryFn: () => api.get(`/api/client/cloudflare/zone?domain=${encodeURIComponent(domain)}`).then((r) => r.data) });
  const [editing, setEditing] = useState(null);
  const refresh = () => qc.invalidateQueries({ queryKey: ['client', 'cloudflare', 'zone', domain] });
  const post = useMutation({
    mutationFn: ({ url, body }) => api.post(url, { domain, ...body }),
    onSuccess: (r) => { toast.success(r.message); refresh(); },
    onError: (e) => toast.error(e.message, { duration: 10000 }),
  });
  const s = z.data?.settings;
  const records = z.data?.records || [];
  const setSetting = (setting, value) => post.mutate({ url: '/api/client/cloudflare/setting', body: { setting, value } });

  return (
    <div className="space-y-4">
      {zone.status !== 'active' && (
        <Card className="space-y-2 border-warning/40 bg-warning/5 p-4 text-sm">
          <p className="font-medium">Cloudflare is waiting for the nameserver change ({zone.status})</p>
          <p className="text-muted-foreground">At your registrar, set the nameservers of {domain} to:</p>
          {zone.name_servers.map((ns) => <p key={ns} className="flex items-center gap-1 font-mono text-xs">{ns}<CopyButton value={ns} /></p>)}
        </Card>
      )}
      <Card className="grid gap-4 p-4 sm:grid-cols-2 lg:grid-cols-4">
        <div className="space-y-1.5">
          <Label>SSL mode</Label>
          <Select value={s?.ssl || ''} onValueChange={(v) => setSetting('ssl', v)} disabled={!s || post.isPending}>
            <SelectTrigger className="h-9"><SelectValue placeholder="…" /></SelectTrigger>
            <SelectContent>{Object.entries(SSL_MODES).map(([k, v]) => <SelectItem key={k} value={k}>{v}</SelectItem>)}</SelectContent>
          </Select>
          <p className="text-[11px] text-muted-foreground">Full (strict) works here: every domain has a valid certificate.</p>
        </div>
        <label className="flex items-center justify-between gap-2 text-sm">Always use HTTPS<Switch checked={!!s?.always_use_https} disabled={!s || post.isPending} onCheckedChange={(v) => setSetting('always_use_https', v ? 'on' : 'off')} /></label>
        <label className="flex items-center justify-between gap-2 text-sm">Development mode<Switch checked={!!s?.development_mode} disabled={!s || post.isPending} onCheckedChange={(v) => setSetting('development_mode', v ? 'on' : 'off')} /></label>
        <div className="flex flex-col gap-2">
          <Button size="sm" variant="outline" disabled={post.isPending} onClick={() => post.mutate({ url: '/api/client/cloudflare/purge', body: {} })}><Eraser />Purge all cache</Button>
          <Button size="sm" variant="outline" disabled={post.isPending} onClick={() => post.mutate({ url: '/api/client/cloudflare/push', body: {} })}><Upload />Copy records from this server</Button>
        </div>
      </Card>

      <div className="flex items-center justify-between">
        <p className="text-sm font-medium">DNS records on Cloudflare</p>
        <Button size="sm" onClick={() => setEditing({})}><Plus />Add record</Button>
      </div>
      {z.isLoading ? <Skeleton className="h-48" /> : z.isError ? <p className="text-sm text-destructive">{z.error.message}</p> : (
        <Card className="divide-y">
          {records.map((r) => (
            <div key={r.id} className="flex items-center gap-3 px-4 py-2.5 text-sm">
              <Badge variant="outline" className="w-14 justify-center font-mono text-[11px]">{r.type}</Badge>
              <span className="w-1/4 min-w-0 truncate font-mono text-xs" title={r.name}>{r.name}</span>
              <span className="min-w-0 flex-1 truncate font-mono text-xs text-muted-foreground" title={r.content}>{r.priority != null ? `${r.priority} ` : ''}{r.content}</span>
              {['A', 'AAAA', 'CNAME'].includes(r.type) && (
                <button type="button" onClick={() => post.mutate({ url: '/api/client/cloudflare/record', body: { record: { ...r, proxied: !r.proxied } } })} title={r.proxied ? 'Proxied — click for DNS only' : 'DNS only — click to proxy'} aria-label={r.proxied ? 'Turn proxy off' : 'Turn proxy on'}>
                  {r.proxied ? <Cloud className="h-5 w-5 fill-orange-400 text-orange-500" /> : <CloudOff className="h-5 w-5 text-muted-foreground" />}
                </button>
              )}
              <Button variant="ghost" size="icon" className="h-7 w-7" onClick={() => setEditing(r)} aria-label="Edit record"><Pencil className="h-3.5 w-3.5" /></Button>
              <Button variant="ghost" size="icon" className="h-7 w-7 text-muted-foreground hover:text-destructive" disabled={post.isPending} onClick={() => post.mutate({ url: '/api/client/cloudflare/record/delete', body: { id: r.id } })} aria-label="Delete record"><Trash2 className="h-3.5 w-3.5" /></Button>
            </div>
          ))}
          {!records.length && <p className="p-4 text-center text-sm text-muted-foreground">No records yet. Copy them from this server to start.</p>}
        </Card>
      )}
      <RecordDialog value={editing} domain={domain} onClose={() => setEditing(null)} />
    </div>
  );
}

export default function ClientCloudflarePage() {
  const qc = useQueryClient();
  const q = useQuery({ queryKey: ['client', 'cloudflare'], queryFn: () => api.get('/api/client/cloudflare') });
  const st = q.data?.data;
  const zones = st?.zones || [];
  const [domain, setDomain] = useState('');
  const [disconnecting, setDisconnecting] = useState(false);
  useEffect(() => { if ((!domain || !zones.some((z) => z.name === domain)) && zones.length) setDomain(zones[0].name); }, [zones, domain]);
  const zone = zones.find((z) => z.name === domain);

  return (
    <div className="space-y-6">
      <PageHeader
        title="Cloudflare"
        description="Manage the DNS of your domains on Cloudflare — proxy, SSL mode, cache — without leaving the panel."
        actions={st?.connected && (
          <div className="flex items-center gap-2">
            {zones.length > 0 && (
              <Select value={domain} onValueChange={setDomain}>
                <SelectTrigger className="w-56"><SelectValue /></SelectTrigger>
                <SelectContent>{zones.map((z) => <SelectItem key={z.id} value={z.name}>{z.name}</SelectItem>)}</SelectContent>
              </Select>
            )}
            <Button variant="ghost" onClick={() => setDisconnecting(true)}>Disconnect</Button>
          </div>
        )}
      />
      {q.data?.warning && <p className="text-sm text-destructive">{q.data.warning}</p>}
      {q.isLoading ? <Skeleton className="h-48" /> : !st?.connected ? <Connect /> : !zones.length ? (
        <EmptyState icon={Cloud} title="None of your domains are on this Cloudflare account" description="Add the domain in Cloudflare (Add a site), then reload this page. Only zones named like your domains are shown." />
      ) : zone && <ZonePanel key={zone.id} zone={zone} />}
      <ConfirmDialog
        open={disconnecting}
        onOpenChange={setDisconnecting}
        title="Disconnect Cloudflare?"
        description="The token is deleted from this server. Your Cloudflare zones and records stay as they are."
        actionLabel="Disconnect"
        onConfirm={async () => {
          try { const r = await api.post('/api/client/cloudflare/disconnect', {}); toast.success(r.message); qc.invalidateQueries({ queryKey: ['client', 'cloudflare'] }); } catch (e) { toast.error(e.message); }
          setDisconnecting(false);
        }}
      />
    </div>
  );
}
