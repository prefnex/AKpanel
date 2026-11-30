import { useEffect, useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { toast } from 'sonner';
import { Ban, Flame, Loader2, Plus, Save, ShieldCheck, ShieldOff, Trash2, Unlock } from 'lucide-react';
import { Button } from '@/components/ui/button';
import { Badge } from '@/components/ui/badge';
import { Card } from '@/components/ui/card';
import { Input } from '@/components/ui/input';
import { Label } from '@/components/ui/label';
import { Skeleton } from '@/components/ui/skeleton';
import { Switch } from '@/components/ui/switch';
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select';
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs';
import PageHeader from '@/components/app/PageHeader';
import ConfirmDialog from '@/components/app/ConfirmDialog';
import { api } from '@/lib/api';

const PRESETS = [
  { label: 'FTP (21 + passive)', rules: [{ port: '21', proto: 'tcp' }, { port: '30000:50000', proto: 'tcp' }] },
  { label: 'Mail (25, 465, 587, 993, 995, 143, 110)', rules: ['25', '465', '587', '993', '995', '143', '110'].map((p) => ({ port: p, proto: 'tcp' })) },
  { label: 'DNS (53)', rules: [{ port: '53', proto: 'tcp' }, { port: '53', proto: 'udp' }] },
];

export default function FirewallPage() {
  const qc = useQueryClient();
  const q = useQuery({ queryKey: ['security', 'fw'], queryFn: () => api.get('/api/security/fw').then((r) => r.data) });
  const [rule, setRule] = useState({ port: '', proto: 'tcp', action: 'allow', from: '', comment: '' });
  const [block, setBlock] = useState({ address: '', comment: '' });
  const [f2b, setF2b] = useState(null);
  const [confirmOff, setConfirmOff] = useState(false);
  useEffect(() => { if (q.data?.fail2ban_settings) setF2b(q.data.fail2ban_settings); }, [q.data]);
  const op = useMutation({
    mutationFn: ({ op: name, body }) => api.post(`/api/security/fw/${name}`, body || {}),
    onSuccess: (r) => { toast.success(r.message); qc.invalidateQueries({ queryKey: ['security'] }); },
    onError: (e) => toast.error(e.message, { duration: 12000 }),
  });
  if (q.isLoading) return <Skeleton className="h-96" />;
  const d = q.data;
  const busy = op.isPending;
  const exposed = (d.listening || []).filter((p) => p.allowed && ![80, 443, 2083, 2087, d.ssh_port].includes(p.port));

  return (
    <div className="space-y-6">
      <PageHeader
        title="Firewall"
        description="Incoming connections are refused unless a rule allows them. SSH, the websites and both panels are always kept open, so turning the firewall on cannot lock you out."
        actions={d.active
          ? <Button variant="outline" onClick={() => setConfirmOff(true)} disabled={busy}><ShieldOff />Turn off</Button>
          : <Button onClick={() => op.mutate({ op: 'enable' })} disabled={busy}>{busy ? <Loader2 className="animate-spin" /> : <ShieldCheck />}Turn on</Button>}
      />
      <div className="grid gap-3 sm:grid-cols-4">
        <Card className="p-4"><p className="text-xs text-muted-foreground">Firewall</p>{d.active ? <Badge variant="success">On · {d.default_incoming || 'deny'} incoming</Badge> : <Badge variant="danger">Off</Badge>}</Card>
        <Card className="p-4"><p className="text-xs text-muted-foreground">Brute-force protection</p>{d.fail2ban_active ? <Badge variant="success">fail2ban on</Badge> : <Badge variant="warning">{d.fail2ban_installed ? 'fail2ban stopped' : 'Not installed'}</Badge>}</Card>
        <Card className="p-4"><p className="text-xs text-muted-foreground">Banned now</p><p className="text-2xl font-semibold">{(d.jails || []).reduce((a, j) => a + j.banned.length, 0) + (d.blocked || []).length}</p></Card>
        <Card className="p-4"><p className="text-xs text-muted-foreground">SSH port</p><p className="font-mono text-2xl font-semibold">{d.ssh_port}</p></Card>
      </div>

      <Tabs defaultValue="rules">
        <TabsList>
          <TabsTrigger value="rules">Rules ({d.rules.length})</TabsTrigger>
          <TabsTrigger value="blocked">Blocked addresses</TabsTrigger>
          <TabsTrigger value="ports">Open ports{exposed.length ? ` (${exposed.length} extra)` : ''}</TabsTrigger>
          <TabsTrigger value="fail2ban">Brute-force protection</TabsTrigger>
        </TabsList>

        <TabsContent value="rules" className="space-y-4 pt-3">
          <Card className="space-y-3 p-4">
            <p className="text-sm font-medium">Add a rule</p>
            <form className="flex flex-wrap items-end gap-2" onSubmit={(e) => { e.preventDefault(); op.mutate({ op: 'rule', body: rule }, { onSuccess: () => setRule({ ...rule, port: '', from: '', comment: '' }) }); }}>
              <div className="space-y-1"><Label className="text-xs">Port or range</Label><Input value={rule.port} onChange={(e) => setRule({ ...rule, port: e.target.value.trim() })} placeholder="8080 or 30000:31000" className="w-40 font-mono" required /></div>
              <div className="space-y-1"><Label className="text-xs">Protocol</Label>
                <Select value={rule.proto} onValueChange={(v) => setRule({ ...rule, proto: v })}><SelectTrigger className="w-24"><SelectValue /></SelectTrigger><SelectContent><SelectItem value="tcp">TCP</SelectItem><SelectItem value="udp">UDP</SelectItem><SelectItem value="any">Both</SelectItem></SelectContent></Select></div>
              <div className="space-y-1"><Label className="text-xs">Action</Label>
                <Select value={rule.action} onValueChange={(v) => setRule({ ...rule, action: v })}><SelectTrigger className="w-40"><SelectValue /></SelectTrigger><SelectContent><SelectItem value="allow">Allow</SelectItem><SelectItem value="limit">Allow, rate-limited</SelectItem><SelectItem value="deny">Deny</SelectItem></SelectContent></Select></div>
              <div className="space-y-1"><Label className="text-xs">From (optional)</Label><Input value={rule.from} onChange={(e) => setRule({ ...rule, from: e.target.value.trim() })} placeholder="any address" className="w-44 font-mono" /></div>
              <div className="space-y-1"><Label className="text-xs">Note</Label><Input value={rule.comment} onChange={(e) => setRule({ ...rule, comment: e.target.value })} placeholder="what it is for" className="w-44" /></div>
              <Button type="submit" disabled={busy}><Plus />Add</Button>
            </form>
            <div className="flex flex-wrap gap-2">
              {PRESETS.map((p) => (
                <Button key={p.label} size="sm" variant="outline" disabled={busy} onClick={async () => {
                  for (const r of p.rules) await api.post('/api/security/fw/rule', { ...r, action: 'allow', comment: p.label.split(' (')[0] }).catch((e) => toast.error(e.message));
                  toast.success(`${p.label} opened`); qc.invalidateQueries({ queryKey: ['security'] });
                }}>Open {p.label}</Button>
              ))}
            </div>
          </Card>
          <Card className="divide-y">
            {d.rules.map((r) => (
              <div key={`${r.num}`} className="flex items-center gap-3 px-4 py-2 text-sm">
                <span className="w-8 text-xs text-muted-foreground">#{r.num}</span>
                <Badge variant={r.action.startsWith('ALLOW') ? 'success' : r.action.startsWith('LIMIT') ? 'info' : 'danger'} className="w-20 justify-center px-1.5 py-0 text-[11px]">{r.action.split(' ')[0]}</Badge>
                <span className="w-40 font-mono">{r.to}{r.v6 ? <span className="text-muted-foreground"> v6</span> : ''}</span>
                <span className="w-40 font-mono text-xs text-muted-foreground">from {r.from}</span>
                <span className="min-w-0 flex-1 truncate text-xs text-muted-foreground">{r.comment}</span>
                <Button size="icon" variant="ghost" className="h-7 w-7 text-muted-foreground hover:text-destructive" disabled={busy} onClick={() => op.mutate({ op: 'delete', body: { nums: [r.num] } })} aria-label={`Delete rule ${r.num}`}><Trash2 className="h-4 w-4" /></Button>
              </div>
            ))}
            {!d.rules.length && <p className="p-4 text-sm text-muted-foreground">No rules.</p>}
          </Card>
        </TabsContent>

        <TabsContent value="blocked" className="space-y-4 pt-3">
          <Card className="p-4">
            <form className="flex flex-wrap items-end gap-2" onSubmit={(e) => { e.preventDefault(); op.mutate({ op: 'block', body: block }, { onSuccess: () => setBlock({ address: '', comment: '' }) }); }}>
              <div className="space-y-1"><Label className="text-xs">IP address or range</Label><Input value={block.address} onChange={(e) => setBlock({ ...block, address: e.target.value.trim() })} placeholder="203.0.113.7 or 203.0.113.0/24" className="w-64 font-mono" required /></div>
              <div className="space-y-1"><Label className="text-xs">Reason</Label><Input value={block.comment} onChange={(e) => setBlock({ ...block, comment: e.target.value })} className="w-56" /></div>
              <Button type="submit" variant="destructive" disabled={busy}><Ban />Block on every port</Button>
            </form>
          </Card>
          <Card className="divide-y">
            {(d.blocked || []).map((r) => (
              <div key={r.num} className="flex items-center gap-3 px-4 py-2 text-sm">
                <span className="w-52 font-mono">{r.from}</span><span className="flex-1 text-xs text-muted-foreground">{r.comment || 'blocked by hand'}</span>
                <Button size="sm" variant="ghost" disabled={busy} onClick={() => op.mutate({ op: 'unblock', body: { address: r.from } })}><Unlock />Unblock</Button>
              </div>
            ))}
            {(d.jails || []).flatMap((j) => j.banned.map((ip) => (
              <div key={`${j.name}-${ip}`} className="flex items-center gap-3 px-4 py-2 text-sm">
                <span className="w-52 font-mono">{ip}</span><span className="flex-1 text-xs text-muted-foreground">banned by fail2ban ({j.name})</span>
                <Button size="sm" variant="ghost" disabled={busy} onClick={() => op.mutate({ op: 'unblock', body: { address: ip } })}><Unlock />Unban</Button>
              </div>
            )))}
            {!(d.blocked || []).length && !(d.jails || []).some((j) => j.banned.length) && <p className="p-4 text-sm text-muted-foreground">Nobody is blocked.</p>}
          </Card>
        </TabsContent>

        <TabsContent value="ports" className="pt-3">
          <Card className="divide-y">
            {(d.listening || []).map((p) => (
              <div key={`${p.proto}${p.port}`} className="flex items-center gap-3 px-4 py-2 text-sm">
                <span className="w-24 font-mono">{p.port}/{p.proto}</span>
                <span className="flex-1 text-muted-foreground">{p.process || 'unknown'}</span>
                {p.allowed ? <Badge variant={[80, 443, 2083, 2087, d.ssh_port].includes(p.port) ? 'success' : 'warning'} className="px-1.5 py-0 text-[11px]">Reachable</Badge> : <Badge variant="muted" className="px-1.5 py-0 text-[11px]">Blocked by firewall</Badge>}
              </div>
            ))}
          </Card>
          <p className="mt-2 text-xs text-muted-foreground">Services listening on 127.0.0.1 only are not listed: they cannot be reached from outside anyway.</p>
        </TabsContent>

        <TabsContent value="fail2ban" className="space-y-4 pt-3">
          {!d.fail2ban_installed ? (
            <Card className="flex items-center justify-between gap-3 p-4">
              <p className="text-sm">fail2ban bans addresses that keep failing to sign in to SSH, mail and both panels.</p>
              <Button onClick={() => op.mutate({ op: 'fail2ban-install' })} disabled={busy}>{busy ? <Loader2 className="animate-spin" /> : <Flame />}Install</Button>
            </Card>
          ) : f2b && (
            <Card className="space-y-4 p-4">
              <div className="grid gap-4 sm:grid-cols-3">
                <div className="space-y-1"><Label>Ban for</Label><div className="flex items-center gap-2"><Input type="number" value={f2b.ban_minutes} onChange={(e) => setF2b({ ...f2b, ban_minutes: Number(e.target.value) })} className="w-28" /><span className="text-xs text-muted-foreground">minutes</span></div></div>
                <div className="space-y-1"><Label>After failures</Label><Input type="number" value={f2b.max_retry} onChange={(e) => setF2b({ ...f2b, max_retry: Number(e.target.value) })} className="w-28" /></div>
                <div className="space-y-1"><Label>Within</Label><div className="flex items-center gap-2"><Input type="number" value={f2b.find_minutes} onChange={(e) => setF2b({ ...f2b, find_minutes: Number(e.target.value) })} className="w-28" /><span className="text-xs text-muted-foreground">minutes</span></div></div>
              </div>
              <label className="flex items-center gap-2 text-sm"><Switch checked={f2b.recidive} onCheckedChange={(v) => setF2b({ ...f2b, recidive: v })} />Ban repeat offenders for a week</label>
              <div className="flex justify-end"><Button onClick={() => op.mutate({ op: 'fail2ban', body: { fail2ban: f2b } })} disabled={busy}><Save />Save</Button></div>
              <div className="divide-y rounded-md border">
                {(d.jails || []).map((j) => (
                  <div key={j.name} className="flex items-center gap-3 px-3 py-2 text-sm">
                    <span className="w-36 font-mono">{j.name}</span>
                    <span className="flex-1 text-xs text-muted-foreground">{j.failed} failing now · {j.total_failed} failures · {j.total_banned} bans in total</span>
                    <Badge variant={j.banned.length ? 'warning' : 'muted'} className="px-1.5 py-0 text-[11px]">{j.banned.length} banned</Badge>
                  </div>
                ))}
              </div>
            </Card>
          )}
        </TabsContent>
      </Tabs>
      <ConfirmDialog
        open={confirmOff}
        onOpenChange={setConfirmOff}
        title="Turn the firewall off?"
        description="Every service listening on a public address becomes reachable from the internet."
        actionLabel="Turn off"
        onConfirm={() => { op.mutate({ op: 'disable' }); setConfirmOff(false); }}
      />
    </div>
  );
}
