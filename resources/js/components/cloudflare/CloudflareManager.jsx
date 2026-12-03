import { useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { toast } from 'sonner';
import { Cloud, CloudOff, Eraser, ExternalLink, Eye, Loader2, Plus, ShieldCheck, Trash2 } from 'lucide-react';
import { Button } from '@/components/ui/button';
import { Badge } from '@/components/ui/badge';
import { Card } from '@/components/ui/card';
import { Input } from '@/components/ui/input';
import { Label } from '@/components/ui/label';
import { Skeleton } from '@/components/ui/skeleton';
import { Switch } from '@/components/ui/switch';
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select';
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from '@/components/ui/dialog';
import ConfirmDialog from '@/components/app/ConfirmDialog';
import { api } from '@/lib/api';

const SSL = { flexible: 'Flexible', full: 'Full', strict: 'Full (strict)' };
const TYPES = ['A', 'AAAA', 'CNAME', 'MX', 'TXT', 'SRV', 'CAA'];

function Connect({ base, tokenURL, onDone }) {
  const [token, setToken] = useState('');
  const connect = useMutation({
    mutationFn: () => api.post(`${base}/connect`, { token }),
    onSuccess: (r) => { toast.success(r.message); setToken(''); onDone(); },
    onError: (e) => toast.error(e.message, { duration: 10000 }),
  });
  return (
    <Card className="max-w-2xl space-y-4 p-5">
      <div>
        <p className="flex items-center gap-2 font-medium"><Cloud className="h-4 w-4 text-[#f38020]" />Connect Cloudflare</p>
        <ol className="mt-2 list-decimal space-y-1 pl-5 text-sm text-muted-foreground">
          <li>Open Cloudflare with the token already set up (sign in if asked).</li>
          <li>Check the zones it may use (or All zones), then Continue → Create token.</li>
          <li>Copy the token and paste it here. It is stored privately on this server.</li>
        </ol>
        <p className="mt-2 text-xs text-muted-foreground">Permissions: Zone (edit), DNS (edit), Zone Settings (edit), Cache Purge, Account Settings (read).</p>
      </div>
      <Button asChild variant="outline"><a href={tokenURL} target="_blank" rel="noopener noreferrer"><ExternalLink />Create the token on Cloudflare</a></Button>
      <form onSubmit={(e) => { e.preventDefault(); connect.mutate(); }} className="flex flex-col gap-2 sm:flex-row">
        <Input type="password" value={token} onChange={(e) => setToken(e.target.value.trim())} placeholder="Paste the API token" className="font-mono" autoComplete="off" />
        <Button type="submit" disabled={connect.isPending || token.length < 30}>{connect.isPending ? <Loader2 className="animate-spin" /> : <Cloud />}Connect</Button>
      </form>
    </Card>
  );
}

function RecordsDialog({ base, zoneURL, domain, onClose }) {
  const qc = useQueryClient();
  const key = ['cloudflare', zoneURL, domain];
  const q = useQuery({ queryKey: key, queryFn: () => api.get(`${zoneURL}?domain=${encodeURIComponent(domain)}`).then((r) => r.data), enabled: !!domain });
  const [r, setR] = useState({ type: 'A', name: '', content: '', proxied: false });
  const refresh = () => qc.invalidateQueries({ queryKey: key });
  const onError = (e) => toast.error(e.message, { duration: 10000 });
  const add = useMutation({
    mutationFn: () => api.post(`${base}/record`, { domain, record: { ...r, name: !r.name || r.name === '@' ? domain : `${r.name}.${domain}`, ttl: 1, priority: ['MX', 'SRV'].includes(r.type) ? 10 : undefined } }),
    onSuccess: (x) => { toast.success(x.message); setR({ ...r, name: '', content: '' }); refresh(); },
    onError,
  });
  const del = useMutation({ mutationFn: (id) => api.post(`${base}/record-delete`, { domain, id }), onSuccess: () => refresh(), onError });
  const setting = useMutation({ mutationFn: (body) => api.post(`${base}/setting`, { domain, ...body }), onSuccess: (x) => { toast.success(x.message); refresh(); }, onError });
  const recs = q.data?.records || [];
  const st = q.data?.settings || {};
  return (
    <Dialog open={!!domain} onOpenChange={(o) => !o && onClose()}>
      <DialogContent className="max-h-[90vh] overflow-y-auto sm:max-w-3xl">
        <DialogHeader>
          <DialogTitle>{domain} on Cloudflare</DialogTitle>
          <DialogDescription>Records and settings at Cloudflare (Cloudflare answers for the domain once its nameservers point there).</DialogDescription>
        </DialogHeader>
        {q.isLoading ? <Skeleton className="h-64" /> : (
          <div className="space-y-4">
            <div className="grid gap-3 sm:grid-cols-3">
              <div className="space-y-1">
                <Label className="text-xs">SSL mode</Label>
                <Select value={st.ssl || ''} onValueChange={(v) => setting.mutate({ setting: 'ssl', value: v })}>
                  <SelectTrigger><SelectValue placeholder="—" /></SelectTrigger>
                  <SelectContent>{Object.entries(SSL).map(([k, v]) => <SelectItem key={k} value={k}>{v}</SelectItem>)}</SelectContent>
                </Select>
              </div>
              <label className="flex items-center justify-between gap-2 text-sm">Always HTTPS<Switch checked={!!st.always_use_https} onCheckedChange={(v) => setting.mutate({ setting: 'always_use_https', value: v ? 'on' : 'off' })} /></label>
              <label className="flex items-center justify-between gap-2 text-sm">Development mode<Switch checked={!!st.development_mode} onCheckedChange={(v) => setting.mutate({ setting: 'development_mode', value: v ? 'on' : 'off' })} /></label>
            </div>
            <form className="flex flex-wrap items-end gap-2" onSubmit={(e) => { e.preventDefault(); add.mutate(); }}>
              <Select value={r.type} onValueChange={(v) => setR({ ...r, type: v })}><SelectTrigger className="w-24"><SelectValue /></SelectTrigger><SelectContent>{TYPES.map((t) => <SelectItem key={t} value={t}>{t}</SelectItem>)}</SelectContent></Select>
              <Input value={r.name} onChange={(e) => setR({ ...r, name: e.target.value })} placeholder="name or @" className="w-36 font-mono text-xs" />
              <Input value={r.content} onChange={(e) => setR({ ...r, content: e.target.value })} placeholder="value" className="min-w-48 flex-1 font-mono text-xs" />
              {['A', 'AAAA', 'CNAME'].includes(r.type) && <label className="flex items-center gap-1 text-xs"><Switch checked={r.proxied} onCheckedChange={(v) => setR({ ...r, proxied: v })} />Proxy</label>}
              <Button type="submit" size="sm" disabled={add.isPending || !r.content}><Plus />Add</Button>
            </form>
            <Card className="divide-y">
              {recs.map((x) => (
                <div key={x.id} className="flex items-center gap-3 px-3 py-2 text-xs">
                  <Badge variant="muted" className="w-14 justify-center">{x.type}</Badge>
                  <span className="w-48 truncate font-mono">{x.name}</span>
                  <span className="min-w-0 flex-1 truncate font-mono text-muted-foreground" title={x.content}>{x.content}</span>
                  {x.proxied ? <Badge variant="warning" className="gap-1"><Cloud className="h-3 w-3" />Proxied</Badge> : <Badge variant="muted">DNS only</Badge>}
                  <Button size="icon" variant="ghost" className="h-7 w-7 text-destructive" onClick={() => del.mutate(x.id)} aria-label="Delete record"><Trash2 className="h-3.5 w-3.5" /></Button>
                </div>
              ))}
              {!recs.length && <p className="p-4 text-sm text-muted-foreground">No records.</p>}
            </Card>
          </div>
        )}
      </DialogContent>
    </Dialog>
  );
}

/**
 * CloudflareManager: connect a Cloudflare account and move domains behind it with one
 * click. base is /api/cloudflare (root, every domain) or /api/client/cloudflare.
 */
export default function CloudflareManager({ base, zoneURL, isRoot = false }) {
  const qc = useQueryClient();
  const key = ['cloudflare', base];
  const q = useQuery({ queryKey: key, queryFn: () => api.get(base).then((r) => r.data) });
  const [adding, setAdding] = useState(null);
  const [proxyOnAdd, setProxyOnAdd] = useState(true);
  const [result, setResult] = useState(null);
  const [records, setRecords] = useState('');
  const [disconnect, setDisconnect] = useState(false);
  const refresh = () => qc.invalidateQueries({ queryKey: key });
  const onError = (e) => toast.error(e.message, { duration: 12000 });
  const op = useMutation({
    mutationFn: ({ name, body }) => api.post(`${base}/${name}`, body || {}),
    onSuccess: (r, v) => {
      if (v.name === 'add') { setResult({ domain: v.body.domain, ...r.data, message: r.message }); setAdding(null); } else toast.success(r.message);
      refresh();
    },
    onError,
  });
  if (q.isLoading) return <Skeleton className="h-96" />;
  const d = q.data || {};
  if (!d.connected) return <Connect base={base} tokenURL={d.token_url} onDone={refresh} />;
  const busy = op.isPending;

  return (
    <div className="space-y-4">
      <Card className="flex flex-wrap items-center justify-between gap-3 p-4">
        <div>
          <p className="flex items-center gap-2 font-medium"><Cloud className="h-4 w-4 text-[#f38020]" />Cloudflare connected{d.account ? ` · ${d.account}` : ''}</p>
          <p className="text-xs text-muted-foreground">Since {d.connected_at}. {d.real_ip ? 'The web server sees visitors\' real addresses behind Cloudflare.' : 'Proxying a domain also makes the web server see visitors\' real addresses.'}</p>
        </div>
        <div className="flex gap-2">
          {isRoot && <Button size="sm" variant="outline" onClick={() => op.mutate({ name: 'realip', body: { on: !d.real_ip } })} disabled={busy}><Eye />{d.real_ip ? 'Stop restoring real IPs' : 'Restore real IPs'}</Button>}
          <Button size="sm" variant="ghost" onClick={() => setDisconnect(true)}><CloudOff />Disconnect</Button>
        </div>
      </Card>
      {d.warning && <Card className="border-warning/40 p-3 text-xs text-warning">{d.warning}</Card>}

      <Card className="divide-y">
        {d.domains.map((x) => (
          <div key={x.domain} className="flex flex-wrap items-center gap-3 px-4 py-3 text-sm">
            <div className="min-w-0 flex-1">
              <p className="font-medium">{x.domain}</p>
              {x.on_cloudflare && x.status !== 'active' && (x.name_servers || []).length > 0 && (
                <p className="text-xs text-warning">Waiting for the nameservers at the registrar: {x.name_servers.join(', ')}</p>
              )}
              {!x.on_cloudflare && <p className="text-xs text-muted-foreground">Not on Cloudflare{x.local_dns ? '' : ' · its DNS is not on this server'}</p>}
            </div>
            {x.on_cloudflare && (
              <>
                {x.status === 'active' ? <Badge variant="success">Active</Badge> : <Badge variant="warning">{x.status}</Badge>}
                {x.web_records > 0 && (
                  <label className="flex items-center gap-2 text-xs" title="Hide the server's IP behind Cloudflare (web records only; mail and FTP stay direct)">
                    <Switch checked={x.proxied > 0} disabled={busy} onCheckedChange={(on) => op.mutate({ name: 'proxy', body: { domain: x.domain, on } })} />
                    {x.proxied > 0 ? `Proxied (${x.proxied}/${x.web_records})` : 'DNS only'}
                  </label>
                )}
                <Button size="sm" variant="ghost" onClick={() => op.mutate({ name: 'purge', body: { domain: x.domain } })} disabled={busy}><Eraser />Purge cache</Button>
                <Button size="sm" variant="outline" onClick={() => setRecords(x.domain)}>Records & SSL</Button>
              </>
            )}
            {!x.on_cloudflare && <Button size="sm" onClick={() => { setProxyOnAdd(true); setAdding(x.domain); }}><Plus />Add to Cloudflare</Button>}
          </div>
        ))}
        {!d.domains.length && <p className="p-6 text-sm text-muted-foreground">No domains yet.</p>}
      </Card>

      <Dialog open={!!adding} onOpenChange={(o) => !o && setAdding(null)}>
        <DialogContent className="sm:max-w-md">
          <DialogHeader>
            <DialogTitle>Add {adding} to Cloudflare</DialogTitle>
            <DialogDescription>Creates the zone in your Cloudflare account and copies this server's DNS records. HTTPS is forced, and the SSL mode is set to match the server's certificate.</DialogDescription>
          </DialogHeader>
          <label className="flex items-start justify-between gap-3 text-sm">
            <span><span className="font-medium">Proxy the websites</span><span className="block text-xs text-muted-foreground">Hides the server's IP and puts Cloudflare's cache and protection in front. Mail and FTP stay direct.</span></span>
            <Switch checked={proxyOnAdd} onCheckedChange={setProxyOnAdd} />
          </label>
          <DialogFooter>
            <Button variant="outline" onClick={() => setAdding(null)}>Cancel</Button>
            <Button onClick={() => op.mutate({ name: 'add', body: { domain: adding, proxy: proxyOnAdd } })} disabled={busy}>{busy ? <Loader2 className="animate-spin" /> : <Cloud />}Add</Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>

      <Dialog open={!!result} onOpenChange={(o) => !o && setResult(null)}>
        <DialogContent className="sm:max-w-md">
          <DialogHeader>
            <DialogTitle className="flex items-center gap-2"><ShieldCheck className="h-5 w-5 text-success" />{result?.domain} added</DialogTitle>
            <DialogDescription>{result?.message}</DialogDescription>
          </DialogHeader>
          <div className="space-y-2">
            <p className="text-sm font-medium">At your domain registrar, set the nameservers to:</p>
            {(result?.name_servers || []).map((ns) => <p key={ns} className="rounded-md bg-muted px-3 py-2 font-mono text-sm">{ns}</p>)}
            <p className="text-xs text-muted-foreground">Cloudflare takes over once the registrar has the change (minutes to a day). Until then the domain keeps working from this server.</p>
          </div>
          <DialogFooter><Button onClick={() => setResult(null)}>Done</Button></DialogFooter>
        </DialogContent>
      </Dialog>

      {records && <RecordsDialog base={base} zoneURL={zoneURL} domain={records} onClose={() => setRecords('')} />}
      <ConfirmDialog
        open={disconnect}
        onOpenChange={setDisconnect}
        title="Disconnect Cloudflare?"
        description="The token is deleted from this server. Your domains stay on Cloudflare as they are."
        actionLabel="Disconnect"
        onConfirm={() => op.mutate({ name: 'disconnect' })}
      />
    </div>
  );
}
