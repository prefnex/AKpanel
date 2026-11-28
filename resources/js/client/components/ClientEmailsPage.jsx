import { useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { toast } from 'sonner';
import { Copy, ExternalLink, KeyRound, Loader2, Mail, MoreHorizontal, Plus, Settings2, Trash2 } from 'lucide-react';
import { Button } from '@/components/ui/button';
import { Card } from '@/components/ui/card';
import { Input } from '@/components/ui/input';
import { Label } from '@/components/ui/label';
import { Skeleton } from '@/components/ui/skeleton';
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select';
import {
  Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle,
} from '@/components/ui/dialog';
import {
  DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuSeparator, DropdownMenuTrigger,
} from '@/components/ui/dropdown-menu';
import PageHeader from '@/components/app/PageHeader';
import EmptyState from '@/components/app/EmptyState';
import ConfirmDialog from '@/components/app/ConfirmDialog';
import { api } from '@/lib/api';
import { CopyButton, DetailRow, PasswordInput, UsageBar } from './clientUI';

function domainOf(email) {
  return String(email || '').split('@')[1] || '';
}

export default function ClientEmailsPage() {
  const qc = useQueryClient();
  const [adding, setAdding] = useState(false);
  const [form, setForm] = useState({ user: '', domain: '', password: '', quota: 1024 });
  const [passFor, setPassFor] = useState(null);
  const [newPass, setNewPass] = useState('');
  const [settingsFor, setSettingsFor] = useState(null);
  const [deleting, setDeleting] = useState(null);
  const [opening, setOpening] = useState('');

  const mail = useQuery({ queryKey: ['client', 'emails'], queryFn: () => api.get('/api/client/emails').then((r) => r.data || []) });
  const sites = useQuery({ queryKey: ['client', 'websites'], queryFn: () => api.get('/api/client/websites').then((r) => r.data || []) });
  const domains = (sites.data || []).map((s) => s.domain);
  const refresh = () => qc.invalidateQueries({ queryKey: ['client'] });

  const create = useMutation({
    mutationFn: () => api.post('/api/client/emails', { email_user: form.user.trim(), domain: form.domain || domains[0], password: form.password, quota_mb: Number(form.quota) || 1024 }),
    onSuccess: (r) => { toast.success(r.message); setAdding(false); setForm({ user: '', domain: '', password: '', quota: 1024 }); refresh(); },
    onError: (e) => toast.error(e.message),
  });
  const changePass = useMutation({
    mutationFn: () => api.post('/api/client/emails/password', { email: passFor, new_password: newPass }),
    onSuccess: (r) => { toast.success(r.message); setPassFor(null); setNewPass(''); },
    onError: (e) => toast.error(e.message),
  });

  const openWebmail = async (email) => {
    setOpening(email);
    const win = window.open('about:blank', '_blank');
    try {
      const r = await api.get(`/api/client/emails/webmail-sso?email=${encodeURIComponent(email)}`);
      if (win) { win.opener = null; win.location.href = r.url; } else window.open(r.url, '_blank', 'noopener');
    } catch (e) {
      if (win) win.close();
      toast.error(e.message);
    } finally {
      setOpening('');
    }
  };

  const sd = domainOf(settingsFor);
  return (
    <div className="space-y-6">
      <PageHeader
        title="Email accounts"
        description="Mailboxes on your domains. Open webmail with one click or connect Outlook, Apple Mail or your phone."
        actions={<Button onClick={() => setAdding(true)} disabled={!domains.length}><Plus />New mailbox</Button>}
      />

      {mail.isLoading ? <Skeleton className="h-40" /> : !(mail.data || []).length ? (
        <EmptyState icon={Mail} title="No mailboxes yet" description="Create addresses like info@ or sales@ on your domains." action={domains.length ? <Button size="sm" onClick={() => setAdding(true)}><Plus />New mailbox</Button> : null} />
      ) : (
        <Card className="divide-y">
          {mail.data.map((m) => (
            <div key={m.email} className="flex flex-col gap-3 p-4 sm:flex-row sm:items-center">
              <div className="flex min-w-0 flex-1 items-center gap-3">
                <div className="flex h-10 w-10 shrink-0 items-center justify-center rounded-full bg-primary/10 text-sm font-semibold uppercase text-primary">{m.email.slice(0, 1)}</div>
                <div className="min-w-0 flex-1">
                  <p className="flex items-center gap-1 truncate text-sm font-medium">{m.email}<CopyButton value={m.email} label="Copy address" className="h-6 w-6" /></p>
                  <UsageBar used={Number(m.used_mb) || 0} total={Number(m.quota_mb) || 0} unit="MB" className="max-w-xs" />
                </div>
              </div>
              <div className="flex items-center gap-2">
                <Button size="sm" onClick={() => openWebmail(m.email)} disabled={opening === m.email}>
                  {opening === m.email ? <Loader2 className="animate-spin" /> : <ExternalLink />}Webmail
                </Button>
                <DropdownMenu>
                  <DropdownMenuTrigger asChild><Button variant="ghost" size="icon" className="h-8 w-8" aria-label="More"><MoreHorizontal className="h-4 w-4" /></Button></DropdownMenuTrigger>
                  <DropdownMenuContent align="end">
                    <DropdownMenuItem onSelect={() => setSettingsFor(m.email)}><Settings2 />Connect a mail app</DropdownMenuItem>
                    <DropdownMenuItem onSelect={() => { setPassFor(m.email); setNewPass(''); }}><KeyRound />Change password</DropdownMenuItem>
                    <DropdownMenuSeparator />
                    <DropdownMenuItem className="text-destructive focus:text-destructive" onSelect={() => setDeleting(m.email)}><Trash2 />Delete mailbox</DropdownMenuItem>
                  </DropdownMenuContent>
                </DropdownMenu>
              </div>
            </div>
          ))}
        </Card>
      )}

      <Dialog open={adding} onOpenChange={setAdding}>
        <DialogContent className="sm:max-w-md">
          <DialogHeader>
            <DialogTitle>New mailbox</DialogTitle>
            <DialogDescription>The password is used for webmail and mail apps.</DialogDescription>
          </DialogHeader>
          <form onSubmit={(e) => { e.preventDefault(); create.mutate(); }} className="space-y-3">
            <div className="space-y-1.5">
              <Label htmlFor="m-user">Address</Label>
              <div className="flex gap-2">
                <Input id="m-user" value={form.user} onChange={(e) => setForm({ ...form, user: e.target.value.replace(/[^A-Za-z0-9._+-]/g, '').toLowerCase() })} placeholder="info" className="font-mono" required autoFocus />
                <Select value={form.domain || domains[0] || ''} onValueChange={(v) => setForm({ ...form, domain: v })}>
                  <SelectTrigger className="w-52 font-mono text-xs"><span className="text-muted-foreground">@</span><SelectValue /></SelectTrigger>
                  <SelectContent>{domains.map((d) => <SelectItem key={d} value={d} className="font-mono text-xs">{d}</SelectItem>)}</SelectContent>
                </Select>
              </div>
            </div>
            <div className="space-y-1.5"><Label htmlFor="m-pass">Password</Label><PasswordInput id="m-pass" value={form.password} onChange={(v) => setForm({ ...form, password: v })} required /></div>
            <div className="space-y-1.5">
              <Label htmlFor="m-quota">Mailbox size</Label>
              <Select value={String(form.quota)} onValueChange={(v) => setForm({ ...form, quota: Number(v) })}>
                <SelectTrigger id="m-quota" className="w-40"><SelectValue /></SelectTrigger>
                <SelectContent>{[250, 500, 1024, 2048, 5120, 10240].map((q) => <SelectItem key={q} value={String(q)}>{q >= 1024 ? `${q / 1024} GB` : `${q} MB`}</SelectItem>)}</SelectContent>
              </Select>
            </div>
            <DialogFooter className="pt-2">
              <Button type="button" variant="outline" onClick={() => setAdding(false)}>Cancel</Button>
              <Button type="submit" disabled={create.isPending || !form.user || form.password.length < 8}>{create.isPending && <Loader2 className="animate-spin" />}Create mailbox</Button>
            </DialogFooter>
          </form>
        </DialogContent>
      </Dialog>

      <Dialog open={!!passFor} onOpenChange={(o) => !o && setPassFor(null)}>
        <DialogContent className="sm:max-w-md">
          <DialogHeader><DialogTitle>Change password</DialogTitle><DialogDescription>{passFor} — mail apps will ask for the new password.</DialogDescription></DialogHeader>
          <PasswordInput value={newPass} onChange={setNewPass} />
          <DialogFooter>
            <Button variant="outline" onClick={() => setPassFor(null)}>Cancel</Button>
            <Button onClick={() => changePass.mutate()} disabled={changePass.isPending || newPass.length < 8}>{changePass.isPending && <Loader2 className="animate-spin" />}Save password</Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>

      <Dialog open={!!settingsFor} onOpenChange={(o) => !o && setSettingsFor(null)}>
        <DialogContent className="sm:max-w-md">
          <DialogHeader><DialogTitle>Mail app settings</DialogTitle><DialogDescription>For Outlook, Apple Mail, Thunderbird or a phone.</DialogDescription></DialogHeader>
          <div className="divide-y rounded-lg border px-3">
            <DetailRow label="Username" value={settingsFor} />
            <DetailRow label="Incoming (IMAP)" value={`mail.${sd}`} />
            <DetailRow label="IMAP port" value="993 (SSL/TLS)" copy={false} />
            <DetailRow label="POP3 port" value="995 (SSL/TLS)" copy={false} />
            <DetailRow label="Outgoing (SMTP)" value={`mail.${sd}`} />
            <DetailRow label="SMTP port" value="465 (SSL/TLS) or 587 (STARTTLS)" copy={false} />
          </div>
          <p className="text-xs text-muted-foreground">Use the full address as the username and the mailbox password for both servers.</p>
          <DialogFooter>
            <Button
              variant="outline"
              onClick={() => navigator.clipboard.writeText(`Username: ${settingsFor}\nIMAP: mail.${sd}:993 (SSL)\nPOP3: mail.${sd}:995 (SSL)\nSMTP: mail.${sd}:465 (SSL) or 587 (STARTTLS)`).then(() => toast.success('Settings copied'))}
            >
              <Copy />Copy all
            </Button>
            <Button onClick={() => setSettingsFor(null)}>Done</Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>

      <ConfirmDialog
        open={!!deleting}
        onOpenChange={(v) => !v && setDeleting(null)}
        title={`Delete ${deleting}?`}
        description="All mail in this mailbox is deleted permanently."
        confirmText={deleting}
        actionLabel="Delete mailbox"
        onConfirm={async () => {
          try { const r = await api.del(`/api/client/emails?email=${encodeURIComponent(deleting)}`); toast.success(r.message); refresh(); } catch (e) { toast.error(e.message); }
          setDeleting(null);
        }}
      />
    </div>
  );
}
