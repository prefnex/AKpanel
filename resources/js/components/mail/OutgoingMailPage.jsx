import { useEffect, useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { toast } from 'sonner';
import { Ban, Loader2, Play, RefreshCw, Save, ScanSearch, Trash2 } from 'lucide-react';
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
import DomainAuthPanel from './DomainAuthPanel';

const KIND = {
  limit: ['warning', 'Limit'],
  recipients: ['warning', 'Too many recipients'],
  spam: ['danger', 'Spam refused'],
  suspended: ['danger', 'Suspended'],
  auto_suspend: ['danger', 'Auto-suspended'],
  blacklist: ['danger', 'Blacklist'],
};
const when = (t) => (t ? new Date(t * 1000).toLocaleString() : '');

export function MailEvents({ events }) {
  if (!events?.length) return <Card className="p-6 text-sm text-muted-foreground">Nothing refused or limited yet.</Card>;
  return (
    <Card className="divide-y">
      {events.map((e, i) => {
        const [variant, label] = KIND[e.kind] || ['muted', e.kind];
        return (
          <div key={`${e.time}-${i}`} className="flex flex-wrap items-start gap-x-3 gap-y-1 px-4 py-2.5 text-sm">
            <Badge variant={variant} className="shrink-0">{label}</Badge>
            <div className="min-w-0 flex-1">
              <p className="break-words">{e.detail}</p>
              <p className="text-xs text-muted-foreground">
                {e.sender}{e.account ? ` · ${e.account}` : ''}{e.rcpts ? ` · ${e.rcpts} recipient${e.rcpts > 1 ? 's' : ''}` : ''}{e.script ? ` · script ${e.script.replace(/^\d+:/, '')}` : ''}
              </p>
            </div>
            <span className="shrink-0 text-xs text-muted-foreground">{when(e.time)}</span>
          </div>
        );
      })}
    </Card>
  );
}

function NumberField({ label, hint, value, onChange, step = 1 }) {
  return (
    <div className="space-y-1">
      <Label className="text-xs">{label}</Label>
      <Input type="number" min={0} step={step} value={value} onChange={(e) => onChange(step === 1 ? Math.max(0, parseInt(e.target.value, 10) || 0) : Math.max(0, parseFloat(e.target.value) || 0))} className="font-mono" />
      {hint && <p className="text-[11px] text-muted-foreground">{hint}</p>}
    </div>
  );
}

function Toggle({ title, hint, checked, onChange }) {
  return (
    <label className="flex items-start justify-between gap-3 text-sm">
      <span><span className="font-medium">{title}</span><span className="block text-xs text-muted-foreground">{hint}</span></span>
      <Switch checked={!!checked} onCheckedChange={onChange} />
    </label>
  );
}

/** OutgoingMailPage: the root administrator's control over outgoing mail. */
export default function OutgoingMailPage() {
  const qc = useQueryClient();
  const q = useQuery({ queryKey: ['mail-guard'], queryFn: () => api.get('/api/mail-guard').then((r) => r.data), refetchInterval: 30000 });
  const queue = useQuery({ queryKey: ['mail-guard', 'queue'], queryFn: () => api.get('/api/mail-guard/queue').then((r) => r.data) });
  const domains = useQuery({ queryKey: ['mail-guard', 'domains'], queryFn: () => api.get('/api/mail-guard/domains').then((r) => r.data) });
  const [s, setS] = useState(null);
  const [suspend, setSuspend] = useState(null);
  const [delSender, setDelSender] = useState('');
  useEffect(() => { if (q.data && !s) setS(q.data.settings); }, [q.data, s]);
  const refresh = () => qc.invalidateQueries({ queryKey: ['mail-guard'] });
  const onError = (e) => toast.error(e.message, { duration: 12000 });
  const save = useMutation({ mutationFn: () => api.post('/api/mail-guard/settings', s), onSuccess: (r) => { toast.success(r.message); refresh(); }, onError });
  const account = useMutation({ mutationFn: (body) => api.post('/api/mail-guard/account', body), onSuccess: (r) => { toast.success(r.message); setSuspend(null); refresh(); }, onError });
  const rbl = useMutation({ mutationFn: () => api.post('/api/mail-guard/blacklist'), onSuccess: (r) => { toast[r.data?.listed ? 'error' : 'success'](r.message); refresh(); }, onError });
  const delQueue = useMutation({ mutationFn: (sender) => api.post('/api/mail-guard/queue/delete', { sender }), onSuccess: (r) => { toast.success(r.message); setDelSender(''); refresh(); }, onError });

  if (q.isLoading || !s) return <Skeleton className="h-96" />;
  const d = q.data;
  const st = d.status || {};
  const bl = d.blacklist;
  const listed = (bl?.results || []).filter((r) => r.listed);
  const set = (k) => (v) => setS({ ...s, [k]: v });

  return (
    <div className="space-y-6">
      <PageHeader
        title="Outgoing mail"
        description="Keeps this server's mail out of spam folders: hourly sending limits per account and mailbox, a spam check on everything that leaves, PHP mail() under the same rules, no forged senders, and a watch on the mail blacklists."
      />

      <div className="grid gap-3 sm:grid-cols-2 lg:grid-cols-4">
        <Card className="p-4"><p className="text-xs text-muted-foreground">Sending checks</p>{st.milter && st.sendmail ? <Badge variant="success">Active (SMTP and PHP)</Badge> : <Badge variant="warning">{st.milter ? 'SMTP only' : 'Not running'}</Badge>}</Card>
        <Card className="p-4"><p className="text-xs text-muted-foreground">Spam check of outgoing mail</p>{s.scan_outgoing ? (st.spamassassin ? <Badge variant="success">On · refuse at {s.spam_score}</Badge> : <Badge variant="warning">SpamAssassin not running</Badge>) : <Badge variant="muted">Off</Badge>}</Card>
        <Card className="p-4"><p className="text-xs text-muted-foreground">Relay without login</p>{st.local_relay ? <Badge variant="danger">Open to local programs</Badge> : <Badge variant="success">Closed</Badge>}</Card>
        <Card className="p-4">
          <p className="text-xs text-muted-foreground">Blacklists</p>
          {!bl ? <Badge variant="muted">Not checked yet</Badge> : !(bl.ips || []).length ? <Badge variant="muted">No public IPv4 to check</Badge> : listed.length ? <Badge variant="danger">Listed on {listed.length}</Badge> : <Badge variant="success">Clean · {when(bl.checked)}</Badge>}
        </Card>
      </div>

      <Tabs defaultValue="accounts">
        <TabsList className="flex-wrap">
          <TabsTrigger value="accounts">Accounts</TabsTrigger>
          <TabsTrigger value="rules">Rules and limits</TabsTrigger>
          <TabsTrigger value="events">Refused ({d.events.length})</TabsTrigger>
          <TabsTrigger value="queue">Queue{queue.data ? ` (${queue.data.total})` : ''}</TabsTrigger>
          <TabsTrigger value="blacklists">Blacklists</TabsTrigger>
          <TabsTrigger value="domains">Domain authentication</TabsTrigger>
        </TabsList>

        <TabsContent value="accounts" className="space-y-3 pt-3">
          <p className="text-xs text-muted-foreground">Recipients in the last hour against each account's limit. The limit comes from the package (Hourly emails), the account's own limits (Users → Limits) or, when neither sets one, the server default under Rules.</p>
          <Card className="divide-y">
            {d.accounts.map((a) => (
              <div key={a.account} className="flex flex-wrap items-center gap-x-4 gap-y-2 px-4 py-3 text-sm">
                <div className="min-w-0 flex-1">
                  <p className="font-medium">{a.account} <span className="font-normal text-muted-foreground">{a.main_domain}</span></p>
                  <p className="text-xs text-muted-foreground">Today {a.today.sent || 0} sent ({a.today.php_sent || 0} by PHP) · {a.today.refused || 0} refused{a.today.spam ? ` · ${a.today.spam} spam` : ''}{a.last_send ? ` · last ${a.last_send}` : ''}</p>
                  {a.state.suspended && <p className="text-xs text-destructive">Suspended{a.state.by === 'auto' ? ' automatically' : ''}: {a.state.reason}</p>}
                </div>
                <div className="w-48">
                  <div className="flex justify-between text-xs"><span>{a.last_hour} / {a.limit || '∞'} an hour</span><span className="text-muted-foreground">{a.limit_from}</span></div>
                  <div className="mt-1 h-1.5 overflow-hidden rounded bg-muted"><div className={a.limit && a.last_hour >= a.limit ? 'h-full bg-destructive' : 'h-full bg-primary'} style={{ width: `${a.limit ? Math.min(100, (a.last_hour / a.limit) * 100) : 0}%` }} /></div>
                </div>
                {a.state.suspended
                  ? <Button size="sm" variant="outline" onClick={() => account.mutate({ account: a.account, suspend: false })} disabled={account.isPending}><Play />Resume</Button>
                  : <Button size="sm" variant="outline" onClick={() => setSuspend({ account: a.account, reason: '' })}><Ban />Suspend sending</Button>}
              </div>
            ))}
            {!d.accounts.length && <p className="p-6 text-sm text-muted-foreground">No hosting accounts yet.</p>}
          </Card>
        </TabsContent>

        <TabsContent value="rules" className="space-y-4 pt-3">
          <Card className="grid gap-4 p-4 md:grid-cols-2">
            <div className="space-y-1">
              <Label className="text-xs">Who may send as an address</Label>
              <Select value={s.sender_check} onValueChange={set('sender_check')}>
                <SelectTrigger><SelectValue /></SelectTrigger>
                <SelectContent>
                  <SelectItem value="account">Any address on the account's own domains (recommended)</SelectItem>
                  <SelectItem value="strict">Only the mailbox itself and its forwarders</SelectItem>
                  <SelectItem value="off">Anyone logged in, any address (not recommended)</SelectItem>
                </SelectContent>
              </Select>
              <p className="text-[11px] text-muted-foreground">A logged-in mailbox can never send as gmail.com or another customer's domain.</p>
            </div>
            <div className="space-y-3">
              <Toggle title="Local programs must log in to send out" hint="Closes relaying through port 25 from scripts on this server." checked={s.block_local_relay} onChange={set('block_local_relay')} />
              <Toggle title="PHP mail() under the same limits" hint="PHP's mail() goes through the panel; accounts cannot run sendmail directly." checked={s.php_mail_guard} onChange={set('php_mail_guard')} />
            </div>
          </Card>
          <Card className="grid gap-4 p-4 sm:grid-cols-2 lg:grid-cols-3">
            <NumberField label="Default limit per account (recipients / hour)" hint="Used when the package and the account set none. 0 = no limit." value={s.account_per_hour} onChange={set('account_per_hour')} />
            <NumberField label="Limit per mailbox (recipients / hour)" hint="One stolen mailbox password cannot use the whole account's limit. 0 = no limit." value={s.mailbox_per_hour} onChange={set('mailbox_per_hour')} />
            <NumberField label="Recipients in one message" hint="0 = no limit." value={s.max_recipients} onChange={set('max_recipients')} />
          </Card>
          <Card className="grid gap-4 p-4 sm:grid-cols-3">
            <Toggle title="Spam check of outgoing mail" hint="SpamAssassin scores every message before it leaves." checked={s.scan_outgoing} onChange={set('scan_outgoing')} />
            <NumberField label="Refuse at spam score" hint="5–8 is usual; lower refuses more." value={s.spam_score} step={0.5} onChange={set('spam_score')} />
            <NumberField label="Suspend sending after … spam messages in an hour" hint="A hacked account stops itself. 0 = never." value={s.auto_suspend_spam} onChange={set('auto_suspend_spam')} />
          </Card>
          <Button onClick={() => save.mutate()} disabled={save.isPending}>{save.isPending ? <Loader2 className="animate-spin" /> : <Save />}Save and apply</Button>
        </TabsContent>

        <TabsContent value="events" className="pt-3"><MailEvents events={d.events} /></TabsContent>

        <TabsContent value="queue" className="space-y-3 pt-3">
          <div className="flex items-center justify-between">
            <p className="text-xs text-muted-foreground">Mail waiting to be delivered, by sender. After an account was abused, delete its queued spam here so it stops retrying.</p>
            <Button size="sm" variant="outline" onClick={() => queue.refetch()} disabled={queue.isFetching}>{queue.isFetching ? <Loader2 className="animate-spin" /> : <RefreshCw />}Refresh</Button>
          </div>
          {queue.isLoading ? <Skeleton className="h-32" /> : !queue.data?.senders.length ? <Card className="p-6 text-sm text-muted-foreground">The queue is empty.</Card> : (
            <Card className="divide-y">
              {queue.data.senders.map((x) => (
                <div key={x.sender} className="flex flex-wrap items-center gap-3 px-4 py-2.5 text-sm">
                  <div className="min-w-0 flex-1">
                    <p className="font-mono text-xs">{x.sender}{x.account && <span className="ml-2 font-sans text-muted-foreground">{x.account}</span>}</p>
                    {x.reason && <p className="truncate text-xs text-muted-foreground" title={x.reason}>{x.reason}</p>}
                  </div>
                  <span className="text-xs">{x.messages} messages · {x.recipients} recipients{x.deferred ? ` · ${x.deferred} deferred` : ''}</span>
                  <Button size="sm" variant="ghost" className="text-destructive" onClick={() => setDelSender(x.sender)}><Trash2 />Delete</Button>
                </div>
              ))}
            </Card>
          )}
        </TabsContent>

        <TabsContent value="blacklists" className="space-y-3 pt-3">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <p className="text-xs text-muted-foreground">Checked every 6 hours{bl ? ` · last ${when(bl.checked)} for ${(bl.ips || []).join(', ') || 'no public IPv4 address'}` : ''}. A listing sends mail to spam on every big provider: find the cause (the Refused tab), fix it, then ask for removal.</p>
            <Button size="sm" onClick={() => rbl.mutate()} disabled={rbl.isPending}>{rbl.isPending ? <Loader2 className="animate-spin" /> : <ScanSearch />}Check now</Button>
          </div>
          {!bl?.results?.length ? <Card className="p-6 text-sm text-muted-foreground">{bl ? 'This server has no public IPv4 address to check.' : 'Not checked yet.'}</Card> : (
            <Card className="divide-y">
              {bl.results.slice().sort((a, b) => (b.listed - a.listed) || a.name.localeCompare(b.name)).map((r) => (
                <div key={`${r.ip}-${r.zone}`} className="flex flex-wrap items-center gap-3 px-4 py-2.5 text-sm">
                  {r.listed ? <Badge variant="danger">Listed</Badge> : r.error ? <Badge variant="muted">Unknown</Badge> : <Badge variant="success">Clean</Badge>}
                  <div className="min-w-0 flex-1">
                    <p className="font-medium">{r.name} <span className="font-mono text-xs font-normal text-muted-foreground">{r.ip}</span></p>
                    {(r.answer || r.error) && <p className="break-all text-xs text-muted-foreground">{r.answer || r.error}</p>}
                  </div>
                  {r.listed && <a href={r.delist} target="_blank" rel="noopener noreferrer" className="text-xs text-primary hover:underline">Removal request</a>}
                </div>
              ))}
            </Card>
          )}
        </TabsContent>

        <TabsContent value="domains" className="pt-3">
          <DomainAuthPanel domains={domains.data} authURL="/api/mail-guard/domain" dmarcURL="/api/mail-guard/dmarc" mtastsURL="/api/mail-guard/mta-sts" />
        </TabsContent>
      </Tabs>

      <ConfirmDialog
        open={!!suspend}
        onOpenChange={(o) => !o && setSuspend(null)}
        title={`Suspend outgoing mail of ${suspend?.account}?`}
        description="Every message from its mailboxes and its PHP scripts is refused until you resume it. Incoming mail keeps arriving."
        actionLabel="Suspend sending"
        onConfirm={() => account.mutate({ account: suspend.account, suspend: true, reason: 'suspended by the administrator' })}
      />
      <ConfirmDialog
        open={!!delSender}
        onOpenChange={(o) => !o && setDelSender('')}
        title={`Delete every queued message from ${delSender}?`}
        description="They are removed from the queue and will not be delivered. This cannot be undone."
        actionLabel="Delete"
        onConfirm={() => delQueue.mutate(delSender)}
      />
    </div>
  );
}
