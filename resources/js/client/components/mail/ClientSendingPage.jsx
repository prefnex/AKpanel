import { useQuery } from '@tanstack/react-query';
import { AlertTriangle, Send } from 'lucide-react';
import { Badge } from '@/components/ui/badge';
import { Card } from '@/components/ui/card';
import { Skeleton } from '@/components/ui/skeleton';
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs';
import PageHeader from '@/components/app/PageHeader';
import { api } from '@/lib/api';
import DomainAuthPanel from '@/components/mail/DomainAuthPanel';
import { MailEvents } from '@/components/mail/OutgoingMailPage';

const SENDER = {
  account: 'Your mailboxes can send as any address on your own domains.',
  strict: 'Each mailbox sends only as itself and as forwarders that deliver to it.',
  off: 'Any address may be used.',
};

/** ClientSendingPage: the account's outgoing mail limits, usage, refusals and domain authentication. */
export default function ClientSendingPage() {
  const q = useQuery({ queryKey: ['client', 'mail-sending'], queryFn: () => api.get('/api/client/mail/sending').then((r) => r.data), refetchInterval: 30000 });
  if (q.isLoading) return <Skeleton className="h-96" />;
  const d = q.data || {};
  const s = d.sending || {};
  const u = s.usage || {};
  const today = u.today || {};
  const pct = u.limit ? Math.min(100, (u.last_hour / u.limit) * 100) : 0;

  return (
    <div className="space-y-6">
      <PageHeader
        title="Sending and deliverability"
        description="How much mail your account can send, what was refused and why, and the DNS records that keep your mail out of spam folders."
      />

      {u.state?.suspended && (
        <Card className="flex items-start gap-3 border-destructive/40 bg-destructive/5 p-4 text-sm">
          <AlertTriangle className="mt-0.5 h-4 w-4 shrink-0 text-destructive" />
          <div>
            <p className="font-medium text-destructive">Sending from this account is suspended</p>
            <p className="text-muted-foreground">{u.state.reason}. Incoming mail still arrives. Find the cause below (often a hacked contact form or plugin), fix it, then ask the server administrator to resume sending.</p>
          </div>
        </Card>
      )}

      <div className="grid gap-3 sm:grid-cols-2 lg:grid-cols-4">
        <Card className="p-4">
          <p className="text-xs text-muted-foreground">Last hour</p>
          <p className="text-2xl font-semibold">{u.last_hour || 0}<span className="text-sm font-normal text-muted-foreground"> / {u.limit || '∞'} recipients</span></p>
          <div className="mt-2 h-1.5 overflow-hidden rounded bg-muted"><div className={u.limit && u.last_hour >= u.limit ? 'h-full bg-destructive' : 'h-full bg-primary'} style={{ width: `${pct}%` }} /></div>
        </Card>
        <Card className="p-4"><p className="text-xs text-muted-foreground">Sent today</p><p className="text-2xl font-semibold">{today.sent || 0}</p><p className="text-xs text-muted-foreground">{today.php_sent || 0} by website scripts (PHP mail)</p></Card>
        <Card className="p-4"><p className="text-xs text-muted-foreground">Refused today</p><p className="text-2xl font-semibold">{today.refused || 0}</p><p className="text-xs text-muted-foreground">{today.spam || 0} looked like spam</p></Card>
        <Card className="p-4"><p className="text-xs text-muted-foreground">Waiting in the queue</p><p className="text-2xl font-semibold">{d.queue?.total || 0}</p><p className="text-xs text-muted-foreground">messages not delivered yet</p></Card>
      </div>

      <Card className="space-y-2 p-4 text-sm">
        <p className="flex items-center gap-2 font-medium"><Send className="h-4 w-4 text-muted-foreground" />Rules for your account</p>
        <ul className="list-disc space-y-1 pl-5 text-muted-foreground">
          <li>Up to <b className="text-foreground">{u.limit || 'unlimited'}</b> recipients an hour for the whole account{s.mailbox_per_hour ? <>, and <b className="text-foreground">{s.mailbox_per_hour}</b> per mailbox</> : null}. Past it, mail is held back and your mail program retries later.</li>
          {s.max_recipients ? <li>At most <b className="text-foreground">{s.max_recipients}</b> recipients in one message. For newsletters use a mailing service.</li> : null}
          <li>{SENDER[s.sender_check] || SENDER.account}</li>
          {s.scan_outgoing && <li>Every message is checked for spam before it leaves; spam is refused, and repeated spam stops the account's sending.</li>}
          <li>Website scripts (PHP mail()) count against the same limits.</li>
        </ul>
      </Card>

      <Tabs defaultValue="auth">
        <TabsList>
          <TabsTrigger value="auth">Domain authentication</TabsTrigger>
          <TabsTrigger value="events">Refused and limited{s.events?.length ? ` (${s.events.length})` : ''}</TabsTrigger>
          <TabsTrigger value="queue">Queue</TabsTrigger>
        </TabsList>
        <TabsContent value="auth" className="pt-3">
          <DomainAuthPanel domains={d.domains} authURL="/api/client/mail/auth" dmarcURL="/api/client/mail/dmarc" mtastsURL="/api/client/mail/mta-sts" />
        </TabsContent>
        <TabsContent value="events" className="pt-3"><MailEvents events={s.events} /></TabsContent>
        <TabsContent value="queue" className="pt-3">
          {!d.queue?.senders?.length ? <Card className="p-6 text-sm text-muted-foreground">Nothing waiting: every message was delivered or refused.</Card> : (
            <Card className="divide-y">
              {d.queue.senders.map((x) => (
                <div key={x.sender} className="flex flex-wrap items-center gap-3 px-4 py-2.5 text-sm">
                  <span className="font-mono text-xs">{x.sender}</span>
                  <Badge variant="muted">{x.messages} messages · {x.recipients} recipients</Badge>
                  {x.reason && <p className="w-full truncate text-xs text-muted-foreground" title={x.reason}>{x.reason}</p>}
                </div>
              ))}
            </Card>
          )}
        </TabsContent>
      </Tabs>
    </div>
  );
}
