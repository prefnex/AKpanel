import { useEffect, useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { toast } from 'sonner';
import { Loader2, MailCheck, Pencil, Plus, Trash2 } from 'lucide-react';
import { Button } from '@/components/ui/button';
import { Badge } from '@/components/ui/badge';
import { Card } from '@/components/ui/card';
import { Input } from '@/components/ui/input';
import { Label } from '@/components/ui/label';
import { Skeleton } from '@/components/ui/skeleton';
import { Switch } from '@/components/ui/switch';
import { Textarea } from '@/components/ui/textarea';
import {
  Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle,
} from '@/components/ui/dialog';
import PageHeader from '@/components/app/PageHeader';
import EmptyState from '@/components/app/EmptyState';
import { api } from '@/lib/api';
import { MailboxPicker, useMailboxes } from './shared';

const EMPTY = { email: '', subject: 'Out of office', body: '', interval_days: 1, enabled: true, starts_at: '', ends_at: '' };

function AutoDialog({ value, mailboxes, onClose }) {
  const qc = useQueryClient();
  const [a, setA] = useState(EMPTY);
  useEffect(() => { if (value) setA({ ...EMPTY, email: mailboxes[0]?.email || '', ...value }); }, [value, mailboxes]);
  const set = (k) => (v) => setA((x) => ({ ...x, [k]: v }));
  const save = useMutation({
    mutationFn: () => api.post('/api/client/mail/autoresponders', { ...a, interval_days: Number(a.interval_days) || 1 }),
    onSuccess: (r) => { toast.success(r.message); qc.invalidateQueries({ queryKey: ['client', 'autoresponders'] }); onClose(); },
    onError: (e) => toast.error(e.message, { duration: 10000 }),
  });
  return (
    <Dialog open={!!value} onOpenChange={(o) => !o && onClose()}>
      <DialogContent className="sm:max-w-lg">
        <DialogHeader>
          <DialogTitle>{value?.email ? `Auto-reply · ${value.email}` : 'New auto-reply'}</DialogTitle>
          <DialogDescription>Answers mail automatically, once per sender every few days. Spam and mailing lists are not answered.</DialogDescription>
        </DialogHeader>
        <form onSubmit={(e) => { e.preventDefault(); save.mutate(); }} className="space-y-4">
          {!value?.email && (
            <div className="space-y-2">
              <Label>Mailbox</Label>
              <MailboxPicker list={mailboxes} value={a.email} onChange={set('email')} className="w-full" />
            </div>
          )}
          <div className="space-y-2">
            <Label htmlFor="ar-subject">Subject</Label>
            <Input id="ar-subject" value={a.subject} onChange={(e) => set('subject')(e.target.value)} required />
          </div>
          <div className="space-y-2">
            <Label htmlFor="ar-body">Message</Label>
            <Textarea id="ar-body" value={a.body} onChange={(e) => set('body')(e.target.value)} rows={6} placeholder="Thanks for your message. I'm away until…" required />
          </div>
          <div className="grid gap-3 sm:grid-cols-3">
            <div className="space-y-2">
              <Label htmlFor="ar-from">From</Label>
              <Input id="ar-from" type="date" value={a.starts_at} onChange={(e) => set('starts_at')(e.target.value)} />
            </div>
            <div className="space-y-2">
              <Label htmlFor="ar-to">Until</Label>
              <Input id="ar-to" type="date" value={a.ends_at} onChange={(e) => set('ends_at')(e.target.value)} />
            </div>
            <div className="space-y-2">
              <Label htmlFor="ar-days">Reply again after</Label>
              <div className="flex items-center gap-2"><Input id="ar-days" type="number" min={1} max={30} value={a.interval_days} onChange={(e) => set('interval_days')(e.target.value)} /><span className="text-xs text-muted-foreground">days</span></div>
            </div>
          </div>
          <label className="flex items-center justify-between rounded-md border p-3 text-sm">
            <span>Active<span className="block text-xs text-muted-foreground">Leave the dates empty to reply until you turn it off.</span></span>
            <Switch checked={a.enabled} onCheckedChange={set('enabled')} />
          </label>
          <DialogFooter>
            <Button type="button" variant="outline" onClick={onClose}>Cancel</Button>
            <Button type="submit" disabled={save.isPending || !a.email || !a.body.trim()}>{save.isPending && <Loader2 className="animate-spin" />}Save</Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}

export default function ClientAutorespondersPage() {
  const qc = useQueryClient();
  const mailboxes = useMailboxes();
  const list = useQuery({ queryKey: ['client', 'autoresponders'], queryFn: () => api.get('/api/client/mail/autoresponders').then((r) => r.data || []) });
  const [editing, setEditing] = useState(null);
  const remove = useMutation({
    mutationFn: (email) => api.post('/api/client/mail/autoresponders/delete', { email }),
    onSuccess: (r) => { toast.success(r.message); qc.invalidateQueries({ queryKey: ['client', 'autoresponders'] }); },
    onError: (e) => toast.error(e.message),
  });
  const boxes = mailboxes.data || [];
  const used = new Set((list.data || []).map((a) => a.email));
  const free = boxes.filter((m) => !used.has(m.email));

  return (
    <div className="space-y-6">
      <PageHeader
        title="Auto-replies"
        description="Out-of-office and other automatic answers, with optional start and end dates."
        actions={<Button onClick={() => setEditing({ ...EMPTY, email: '' })} disabled={!free.length}><Plus />Add auto-reply</Button>}
      />
      {list.isLoading ? <Skeleton className="h-40" /> : !(list.data || []).length ? (
        <EmptyState icon={MailCheck} title="No auto-replies" description={boxes.length ? 'Add one for a mailbox while you are away.' : 'Create a mailbox first.'} action={<Button size="sm" onClick={() => setEditing({ ...EMPTY, email: '' })} disabled={!free.length}><Plus />Add auto-reply</Button>} />
      ) : (
        <Card className="divide-y">
          {list.data.map((a) => (
            <div key={a.email} className="flex items-center gap-3 p-4">
              <div className="min-w-0 flex-1">
                <div className="flex flex-wrap items-center gap-2">
                  <span className="font-medium">{a.email}</span>
                  {a.enabled ? <Badge variant="success" className="px-1.5 py-0 text-[11px]">On</Badge> : <Badge variant="muted" className="px-1.5 py-0 text-[11px]">Off</Badge>}
                  {(a.starts_at || a.ends_at) && <Badge variant="outline" className="px-1.5 py-0 text-[11px]">{a.starts_at || '…'} → {a.ends_at || '…'}</Badge>}
                </div>
                <p className="truncate text-sm text-muted-foreground">{a.subject} — {a.body}</p>
              </div>
              <Button variant="ghost" size="icon" className="h-8 w-8" onClick={() => setEditing(a)} aria-label={`Edit auto-reply of ${a.email}`}><Pencil className="h-4 w-4" /></Button>
              <Button variant="ghost" size="icon" className="h-8 w-8 text-muted-foreground hover:text-destructive" onClick={() => remove.mutate(a.email)} disabled={remove.isPending} aria-label={`Remove auto-reply of ${a.email}`}><Trash2 className="h-4 w-4" /></Button>
            </div>
          ))}
        </Card>
      )}
      <AutoDialog value={editing} mailboxes={editing?.email ? boxes : free} onClose={() => setEditing(null)} />
    </div>
  );
}
