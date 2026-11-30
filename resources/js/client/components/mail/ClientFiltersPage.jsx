import { useEffect, useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { toast } from 'sonner';
import { ArrowDown, ArrowUp, Filter, Loader2, Pencil, Plus, Trash2, X } from 'lucide-react';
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
import { api } from '@/lib/api';
import { MailboxPicker, useMailboxes, useSelectedMailbox } from './shared';

const FIELDS = { from: 'From', to: 'To / Cc', subject: 'Subject', 'reply-to': 'Reply-To', 'list-id': 'Mailing list (List-Id)', header: 'Other header…', size: 'Size', any: 'Every message' };
const OPS = { contains: 'contains', not_contains: 'does not contain', is: 'is', not_is: 'is not', starts: 'starts with', ends: 'ends with', matches: 'matches (* ?)' };
const ACTIONS = { fileinto: 'Move to folder', copy: 'Send a copy to', redirect: 'Forward to (no copy kept)', mark_read: 'Mark as read', flag: 'Flag', discard: 'Delete', reject: 'Reject with message', stop: 'Stop processing more filters' };
const NEEDS_VALUE = { fileinto: 'Folder, e.g. Invoices or Work/Clients', copy: 'name@example.com', redirect: 'name@example.com', reject: 'Message sent back to the sender' };

const newFilter = () => ({ name: '', enabled: true, match: 'all', conditions: [{ field: 'from', op: 'contains', value: '' }], actions: [{ type: 'fileinto', value: '' }] });

/** useMailRules loads and saves the rules (filters and spam) of a mailbox. */
export function useMailRules(email) {
  const qc = useQueryClient();
  const q = useQuery({
    queryKey: ['client', 'mailrules', email],
    queryFn: () => api.get(`/api/client/mail/rules?email=${encodeURIComponent(email)}`).then((r) => r.data),
    enabled: !!email,
  });
  const save = useMutation({
    mutationFn: (rules) => api.post('/api/client/mail/rules', { email, rules }),
    onSuccess: (r) => { toast.success(r.message); qc.invalidateQueries({ queryKey: ['client', 'mailrules', email] }); },
    onError: (e) => toast.error(e.message, { duration: 12000 }),
  });
  return { q, rules: q.data?.rules, spamActive: q.data?.spam_filtering, save };
}

function FilterDialog({ value, onSave, onClose, saving }) {
  const [f, setF] = useState(newFilter());
  useEffect(() => { if (value) setF(JSON.parse(JSON.stringify(value))); }, [value]);
  const setCond = (i, k, v) => setF((x) => ({ ...x, conditions: x.conditions.map((c, j) => (j === i ? { ...c, [k]: v, ...(k === 'field' && v === 'size' ? { op: 'over', value: '5M' } : {}), ...(k === 'field' && v !== 'size' && c.field === 'size' ? { op: 'contains', value: '' } : {}) } : c)) }));
  const setAct = (i, k, v) => setF((x) => ({ ...x, actions: x.actions.map((a, j) => (j === i ? { ...a, [k]: v } : a)) }));
  return (
    <Dialog open={!!value} onOpenChange={(o) => !o && onClose()}>
      <DialogContent className="max-h-[90vh] overflow-y-auto sm:max-w-2xl">
        <DialogHeader>
          <DialogTitle>{value?.id ? 'Edit filter' : 'New filter'}</DialogTitle>
          <DialogDescription>Runs on every incoming message, before it reaches the inbox.</DialogDescription>
        </DialogHeader>
        <form onSubmit={(e) => { e.preventDefault(); onSave(f); }} className="space-y-5">
          <div className="space-y-2">
            <Label htmlFor="flt-name">Name</Label>
            <Input id="flt-name" value={f.name} onChange={(e) => setF({ ...f, name: e.target.value })} placeholder="Invoices to their folder" required />
          </div>
          <div className="space-y-2">
            <div className="flex items-center gap-2 text-sm">
              When
              <Select value={f.match} onValueChange={(v) => setF({ ...f, match: v })}>
                <SelectTrigger className="h-8 w-28"><SelectValue /></SelectTrigger>
                <SelectContent><SelectItem value="all">all</SelectItem><SelectItem value="any">any</SelectItem></SelectContent>
              </Select>
              of these are true
            </div>
            {f.conditions.map((c, i) => (
              <div key={i} className="flex flex-wrap items-center gap-2">
                <Select value={c.field} onValueChange={(v) => setCond(i, 'field', v)}>
                  <SelectTrigger className="h-9 w-44"><SelectValue /></SelectTrigger>
                  <SelectContent>{Object.entries(FIELDS).map(([k, v]) => <SelectItem key={k} value={k}>{v}</SelectItem>)}</SelectContent>
                </Select>
                {c.field === 'header' && <Input value={c.header || ''} onChange={(e) => setCond(i, 'header', e.target.value)} placeholder="X-Mailer" className="h-9 w-32 font-mono text-xs" />}
                {c.field === 'size' ? (
                  <>
                    <Select value={c.op} onValueChange={(v) => setCond(i, 'op', v)}>
                      <SelectTrigger className="h-9 w-28"><SelectValue /></SelectTrigger>
                      <SelectContent><SelectItem value="over">is over</SelectItem><SelectItem value="under">is under</SelectItem></SelectContent>
                    </Select>
                    <Input value={c.value} onChange={(e) => setCond(i, 'value', e.target.value)} placeholder="10M" className="h-9 w-24 font-mono" />
                  </>
                ) : c.field !== 'any' && (
                  <>
                    <Select value={c.op} onValueChange={(v) => setCond(i, 'op', v)}>
                      <SelectTrigger className="h-9 w-40"><SelectValue /></SelectTrigger>
                      <SelectContent>{Object.entries(OPS).map(([k, v]) => <SelectItem key={k} value={k}>{v}</SelectItem>)}</SelectContent>
                    </Select>
                    <Input value={c.value} onChange={(e) => setCond(i, 'value', e.target.value)} className="h-9 min-w-40 flex-1" required />
                  </>
                )}
                {f.conditions.length > 1 && <Button type="button" variant="ghost" size="icon" className="h-8 w-8" onClick={() => setF({ ...f, conditions: f.conditions.filter((_, j) => j !== i) })} aria-label="Remove condition"><X className="h-4 w-4" /></Button>}
              </div>
            ))}
            <Button type="button" variant="ghost" size="sm" onClick={() => setF({ ...f, conditions: [...f.conditions, { field: 'subject', op: 'contains', value: '' }] })}><Plus />Condition</Button>
          </div>
          <div className="space-y-2">
            <p className="text-sm">Then</p>
            {f.actions.map((a, i) => (
              <div key={i} className="flex flex-wrap items-center gap-2">
                <Select value={a.type} onValueChange={(v) => setAct(i, 'type', v)}>
                  <SelectTrigger className="h-9 w-56"><SelectValue /></SelectTrigger>
                  <SelectContent>{Object.entries(ACTIONS).map(([k, v]) => <SelectItem key={k} value={k}>{v}</SelectItem>)}</SelectContent>
                </Select>
                {NEEDS_VALUE[a.type] && <Input value={a.value} onChange={(e) => setAct(i, 'value', e.target.value)} placeholder={NEEDS_VALUE[a.type]} className="h-9 min-w-48 flex-1" required={a.type !== 'reject'} />}
                {f.actions.length > 1 && <Button type="button" variant="ghost" size="icon" className="h-8 w-8" onClick={() => setF({ ...f, actions: f.actions.filter((_, j) => j !== i) })} aria-label="Remove action"><X className="h-4 w-4" /></Button>}
              </div>
            ))}
            <Button type="button" variant="ghost" size="sm" onClick={() => setF({ ...f, actions: [...f.actions, { type: 'mark_read', value: '' }] })}><Plus />Action</Button>
          </div>
          <DialogFooter>
            <Button type="button" variant="outline" onClick={onClose}>Cancel</Button>
            <Button type="submit" disabled={saving}>{saving && <Loader2 className="animate-spin" />}Save filter</Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}

function describe(f) {
  const c = f.conditions.map((x) => (x.field === 'any' ? 'every message' : x.field === 'size' ? `size ${x.op} ${x.value}` : `${x.field === 'header' ? x.header : FIELDS[x.field]} ${OPS[x.op] || x.op} "${x.value}"`)).join(f.match === 'any' ? ' or ' : ' and ');
  const a = f.actions.map((x) => `${ACTIONS[x.type]}${x.value ? ` ${x.value}` : ''}`).join(', ');
  return `If ${c} → ${a}`;
}

export default function ClientFiltersPage() {
  const mailboxes = useMailboxes();
  const boxes = mailboxes.data || [];
  const [email, setEmail] = useSelectedMailbox(boxes);
  const { q, rules, save } = useMailRules(email);
  const [editing, setEditing] = useState(null);
  const filters = rules?.filters || [];
  const persist = (next, after) => save.mutate({ ...rules, filters: next }, { onSuccess: after });
  const move = (i, d) => {
    const next = [...filters];
    [next[i], next[i + d]] = [next[i + d], next[i]];
    persist(next);
  };

  return (
    <div className="space-y-6">
      <PageHeader
        title="Email filters"
        description="Sort, forward or delete incoming mail by sender, subject, size or any header. Filters run top to bottom."
        actions={(
          <div className="flex items-center gap-2">
            <MailboxPicker list={boxes} value={email} onChange={setEmail} />
            <Button onClick={() => setEditing(newFilter())} disabled={!email}><Plus />New filter</Button>
          </div>
        )}
      />
      {mailboxes.isLoading || q.isLoading ? <Skeleton className="h-40" /> : !boxes.length ? (
        <EmptyState icon={Filter} title="No mailboxes" description="Create a mailbox first; filters belong to a mailbox." />
      ) : !filters.length ? (
        <EmptyState icon={Filter} title="No filters" description={`Mail to ${email} lands in the inbox as it is.`} action={<Button size="sm" onClick={() => setEditing(newFilter())}><Plus />New filter</Button>} />
      ) : (
        <Card className="divide-y">
          {filters.map((f, i) => (
            <div key={f.id} className="flex items-center gap-3 p-3.5">
              <Switch checked={f.enabled} onCheckedChange={(v) => persist(filters.map((x) => (x.id === f.id ? { ...x, enabled: v } : x)))} aria-label={`Enable ${f.name}`} />
              <div className="min-w-0 flex-1">
                <p className="flex items-center gap-2 text-sm font-medium">{f.name}{!f.enabled && <Badge variant="muted" className="px-1.5 py-0 text-[11px]">Off</Badge>}</p>
                <p className="truncate text-xs text-muted-foreground" title={describe(f)}>{describe(f)}</p>
              </div>
              <div className="flex">
                <Button variant="ghost" size="icon" className="h-8 w-8" disabled={i === 0 || save.isPending} onClick={() => move(i, -1)} aria-label="Move up"><ArrowUp className="h-4 w-4" /></Button>
                <Button variant="ghost" size="icon" className="h-8 w-8" disabled={i === filters.length - 1 || save.isPending} onClick={() => move(i, 1)} aria-label="Move down"><ArrowDown className="h-4 w-4" /></Button>
                <Button variant="ghost" size="icon" className="h-8 w-8" onClick={() => setEditing(f)} aria-label={`Edit ${f.name}`}><Pencil className="h-4 w-4" /></Button>
                <Button variant="ghost" size="icon" className="h-8 w-8 text-muted-foreground hover:text-destructive" disabled={save.isPending} onClick={() => persist(filters.filter((x) => x.id !== f.id))} aria-label={`Delete ${f.name}`}><Trash2 className="h-4 w-4" /></Button>
              </div>
            </div>
          ))}
        </Card>
      )}
      <FilterDialog
        value={editing}
        saving={save.isPending}
        onClose={() => setEditing(null)}
        onSave={(f) => persist(f.id ? filters.map((x) => (x.id === f.id ? f : x)) : [...filters, f], () => setEditing(null))}
      />
    </div>
  );
}
