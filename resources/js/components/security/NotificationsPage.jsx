import { useEffect, useMemo, useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { toast } from 'sonner';
import { Bell, CheckCircle2, Clock, Mail, Plus, Save, Search, Send, Trash2, TriangleAlert, XCircle } from 'lucide-react';
import { Button } from '@/components/ui/button';
import { Badge } from '@/components/ui/badge';
import { Card } from '@/components/ui/card';
import { Input } from '@/components/ui/input';
import { Label } from '@/components/ui/label';
import { Skeleton } from '@/components/ui/skeleton';
import { Switch } from '@/components/ui/switch';
import PageHeader from '@/components/app/PageHeader';
import SegmentedControl from '@/components/app/SegmentedControl';
import { api } from '@/lib/api';

const SECURITY = [
  { value: 'starttls', label: 'STARTTLS' },
  { value: 'tls', label: 'TLS' },
  { value: 'none', label: 'None' },
];

const STATUS = {
  delivered: { variant: 'success', icon: CheckCircle2, label: 'Delivered' },
  sent: { variant: 'success', icon: CheckCircle2, label: 'Sent' },
  queued: { variant: 'muted', icon: Clock, label: 'Queued' },
  deferred: { variant: 'warning', icon: Clock, label: 'Retrying' },
  bounced: { variant: 'danger', icon: XCircle, label: 'Bounced' },
  failed: { variant: 'danger', icon: XCircle, label: 'Failed' },
};

function StatusBadge({ status }) {
  const s = STATUS[status] || STATUS.queued;
  return <Badge variant={s.variant}><s.icon className="h-3 w-3" />{s.label}</Badge>;
}

export default function NotificationsPage() {
  const qc = useQueryClient();
  const q = useQuery({ queryKey: ['notifications'], queryFn: () => api.get('/api/notifications').then((r) => r.data), refetchInterval: 15000 });
  const [form, setForm] = useState(null);
  const [smtpPass, setSmtpPass] = useState('');
  const [tgToken, setTgToken] = useState('');
  const [chats, setChats] = useState(null);

  useEffect(() => { if (q.data && !form) setForm(q.data.settings); }, [q.data, form]);

  const save = useMutation({
    mutationFn: () => api.post('/api/notifications', { ...form, smtp: { ...form.smtp, password: smtpPass }, telegram_token: tgToken }),
    onSuccess: (r) => { toast.success(r.message); setForm(r.data.settings); setSmtpPass(''); setTgToken(''); qc.setQueryData(['notifications'], r.data); },
    onError: (e) => toast.error(e.message, { duration: 10000 }),
  });
  const test = useMutation({
    mutationFn: () => api.post('/api/notifications/test', {}),
    onSuccess: (r) => {
      (r.data?.results || []).forEach((e) => (e.status === 'failed' ? toast.error(`${e.channel} → ${e.to}: ${e.detail}`, { duration: 12000 }) : toast.success(`${e.channel} → ${e.to}: ${e.detail}`)));
      qc.invalidateQueries({ queryKey: ['notifications'] });
    },
    onError: (e) => toast.error(e.message, { duration: 10000 }),
  });
  const detect = useMutation({
    mutationFn: () => api.post('/api/notifications/telegram/detect', { token: tgToken }),
    onSuccess: (r) => {
      setChats(r.data);
      if (!r.data.chats?.length) toast.message(`No chats yet: send /start to @${r.data.bot}, then try again.`);
    },
    onError: (e) => toast.error(e.message, { duration: 10000 }),
  });

  const groups = useMemo(() => {
    const out = {};
    (q.data?.events || []).forEach((e) => { (out[e.group] ||= []).push(e); });
    return out;
  }, [q.data]);

  if (q.isLoading || !form) return <Skeleton className="h-96" />;
  if (q.isError) return <Card className="p-6 text-sm text-destructive">{q.error.message}</Card>;
  const set = (patch) => setForm({ ...form, ...patch });
  const setSMTP = (patch) => setForm({ ...form, smtp: { ...form.smtp, ...patch } });
  const log = q.data.log || [];
  const lastMailProblem = log.find((e) => e.channel === 'email' && ['failed', 'bounced', 'deferred'].includes(e.status));

  return (
    <div className="space-y-6">
      <PageHeader
        title="Notifications"
        description="Where the server tells you about updates, sign-ins, failed backups and problems. Mail is sent as high priority and followed until the recipient's mail server accepts it."
        actions={(
          <>
            <Button variant="outline" onClick={() => test.mutate()} disabled={test.isPending}><Send />Send test</Button>
            <Button onClick={() => save.mutate()} disabled={save.isPending}><Save />Save</Button>
          </>
        )}
      />

      {lastMailProblem && (
        <Card className="flex items-start gap-3 border-warning/40 bg-warning/5 p-4 text-sm">
          <TriangleAlert className="mt-0.5 h-4 w-4 shrink-0 text-warning" />
          <p>The last e-mail to <span className="font-medium">{lastMailProblem.to}</span> was not delivered ({lastMailProblem.detail}). Mail from a new server's address is often refused or filtered: use an SMTP relay below (your mail provider, or a service such as Amazon SES, Brevo or Mailgun).</p>
        </Card>
      )}

      <Card className="space-y-4 p-5">
        <div className="flex items-center gap-3">
          <Mail className="h-5 w-5 text-muted-foreground" />
          <div className="flex-1">
            <p className="font-medium">E-mail</p>
            <p className="text-sm text-muted-foreground">The contact e-mail is also used for SSL certificates (Server settings).</p>
          </div>
          <Switch checked={form.email_on} onCheckedChange={(v) => set({ email_on: v })} />
        </div>
        <div className="grid gap-4 sm:grid-cols-2">
          <div className="space-y-1">
            <Label htmlFor="ce">Contact e-mail</Label>
            <Input id="ce" type="email" value={form.contact_email || ''} onChange={(e) => set({ contact_email: e.target.value })} placeholder="you@example.com" />
          </div>
          <div className="space-y-1">
            <Label>Also send to</Label>
            {(form.extra_emails || []).map((a, i) => (
              <div key={i} className="flex gap-2">
                <Input type="email" value={a} onChange={(e) => set({ extra_emails: form.extra_emails.map((x, j) => (j === i ? e.target.value : x)) })} />
                <Button variant="ghost" size="icon" onClick={() => set({ extra_emails: form.extra_emails.filter((_, j) => j !== i) })}><Trash2 /></Button>
              </div>
            ))}
            <Button variant="outline" size="sm" onClick={() => set({ extra_emails: [...(form.extra_emails || []), ''] })}><Plus />Add address</Button>
          </div>
        </div>

        <div className="space-y-3 rounded-lg border p-4">
          <div className="flex items-center gap-3">
            <div className="flex-1">
              <p className="text-sm font-medium">Send through an SMTP relay</p>
              <p className="text-xs text-muted-foreground">Off: the server's own mail server sends it. On: more reliable delivery, and works where port 25 is blocked.</p>
            </div>
            <Switch checked={form.smtp.on} onCheckedChange={(v) => setSMTP({ on: v })} />
          </div>
          {form.smtp.on && (
            <div className="grid gap-3 sm:grid-cols-2">
              <div className="space-y-1"><Label htmlFor="sh">Server</Label><Input id="sh" value={form.smtp.host} onChange={(e) => setSMTP({ host: e.target.value })} placeholder="smtp.example.com" /></div>
              <div className="flex gap-3">
                <div className="w-24 space-y-1"><Label htmlFor="sp">Port</Label><Input id="sp" type="number" value={form.smtp.port} onChange={(e) => setSMTP({ port: Number(e.target.value) })} /></div>
                <div className="space-y-1"><Label>Security</Label><div><SegmentedControl value={form.smtp.security} onChange={(v) => setSMTP({ security: v })} options={SECURITY} /></div></div>
              </div>
              <div className="space-y-1"><Label htmlFor="su">User name</Label><Input id="su" value={form.smtp.username} onChange={(e) => setSMTP({ username: e.target.value })} autoComplete="off" /></div>
              <div className="space-y-1">
                <Label htmlFor="spw">Password</Label>
                <Input id="spw" type="password" value={smtpPass} onChange={(e) => setSmtpPass(e.target.value)} placeholder={form.smtp.has_password ? '•••••••• (stored — leave empty to keep)' : ''} autoComplete="new-password" />
              </div>
              <div className="space-y-1 sm:col-span-2"><Label htmlFor="sf">Sender address</Label><Input id="sf" type="email" value={form.smtp.from} onChange={(e) => setSMTP({ from: e.target.value })} placeholder="alerts@example.com (must be allowed by the relay)" /></div>
            </div>
          )}
        </div>
      </Card>

      <Card className="space-y-4 p-5">
        <div className="flex items-center gap-3">
          <Send className="h-5 w-5 text-muted-foreground" />
          <div className="flex-1">
            <p className="font-medium">Telegram</p>
            <p className="text-sm text-muted-foreground">Create a bot with @BotFather, paste its token, send /start to the bot (or add it to a group), then find the chat.</p>
          </div>
          <Switch checked={form.telegram_on} onCheckedChange={(v) => set({ telegram_on: v })} />
        </div>
        <div className="grid gap-3 sm:grid-cols-2">
          <div className="space-y-1">
            <Label htmlFor="tt">Bot token</Label>
            <Input id="tt" type="password" value={tgToken} onChange={(e) => setTgToken(e.target.value)} placeholder={form.has_telegram_token ? '•••••••• (stored — leave empty to keep)' : '123456789:AA…'} autoComplete="off" />
          </div>
          <div className="space-y-1">
            <Label htmlFor="tc">Chat</Label>
            <div className="flex gap-2">
              <Input id="tc" value={form.telegram_chat || ''} onChange={(e) => set({ telegram_chat: e.target.value })} placeholder="chat id or @channel" />
              <Button variant="outline" onClick={() => detect.mutate()} disabled={detect.isPending}><Search />Find</Button>
            </div>
          </div>
        </div>
        {chats?.chats?.length > 0 && (
          <div className="flex flex-wrap gap-2">
            {chats.chats.map((c) => (
              <Button key={c.id} size="sm" variant={form.telegram_chat === c.id ? 'default' : 'outline'} onClick={() => set({ telegram_chat: c.id })}>
                {c.title || c.id} <span className="text-xs opacity-60">{c.type}</span>
              </Button>
            ))}
          </div>
        )}
      </Card>

      <Card className="space-y-4 p-5">
        <div className="flex items-center gap-3">
          <Bell className="h-5 w-5 text-muted-foreground" />
          <p className="font-medium">What to send</p>
        </div>
        <div className="grid gap-6 md:grid-cols-3">
          {Object.entries(groups).map(([g, evs]) => (
            <div key={g} className="space-y-2">
              <p className="text-xs font-medium uppercase tracking-wide text-muted-foreground">{g}</p>
              {evs.map((e) => (
                <label key={e.key} className="flex items-start gap-2 text-sm">
                  <Switch className="mt-0.5" checked={!!form.events?.[e.key]} onCheckedChange={(v) => set({ events: { ...form.events, [e.key]: v } })} />
                  <span>{e.title}</span>
                </label>
              ))}
            </div>
          ))}
        </div>
      </Card>

      <Card className="space-y-3 p-5">
        <p className="font-medium">Sent recently</p>
        <div className="divide-y rounded border text-sm">
          {log.slice(0, 40).map((e) => (
            <div key={e.id} className="flex flex-wrap items-center gap-3 px-3 py-2">
              <span className="w-36 shrink-0 text-xs text-muted-foreground">{new Date(e.time * 1000).toLocaleString()}</span>
              <Badge variant="outline">{e.channel}</Badge>
              <span className="min-w-0 flex-1 truncate" title={e.subject}>{e.subject}</span>
              <span className="text-xs text-muted-foreground">{e.to}</span>
              <span title={e.detail}><StatusBadge status={e.status} /></span>
            </div>
          ))}
          {log.length === 0 && <p className="px-3 py-2 text-muted-foreground">Nothing sent yet. Save, then send a test.</p>}
        </div>
      </Card>
    </div>
  );
}
