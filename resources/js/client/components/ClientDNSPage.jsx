import { useMemo, useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { toast } from 'sonner';
import { Loader2, Network, Pencil, Plus, RefreshCw, Search, Trash2 } from 'lucide-react';
import { Button } from '@/components/ui/button';
import { Badge } from '@/components/ui/badge';
import { Card } from '@/components/ui/card';
import { Input } from '@/components/ui/input';
import { Label } from '@/components/ui/label';
import { Skeleton } from '@/components/ui/skeleton';
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select';
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from '@/components/ui/table';
import {
  Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle,
} from '@/components/ui/dialog';
import PageHeader from '@/components/app/PageHeader';
import EmptyState from '@/components/app/EmptyState';
import ConfirmDialog from '@/components/app/ConfirmDialog';
import { api } from '@/lib/api';
import { CopyButton } from './clientUI';

const TYPES = ['A', 'AAAA', 'CNAME', 'MX', 'TXT', 'SRV', 'CAA'];
const TYPE_HELP = {
  A: 'IPv4 address, e.g. 203.0.113.10',
  AAAA: 'IPv6 address',
  CNAME: 'Another host name, e.g. example.com.',
  MX: 'Mail server host name; lower priority wins',
  TXT: 'Text, e.g. SPF or a verification code',
  SRV: 'priority weight port target',
  CAA: 'e.g. 0 issue "letsencrypt.org"',
};
const TYPE_TONE = { A: 'info', AAAA: 'info', CNAME: 'success', MX: 'warning', TXT: 'muted', NS: 'outline', SOA: 'outline' };
const EMPTY = { name: '@', type: 'A', value: '', ttl: 14400, priority: 10 };

export default function ClientDNSPage() {
  const qc = useQueryClient();
  const [domain, setDomain] = useState('');
  const [filter, setFilter] = useState('');
  const [editing, setEditing] = useState(null); // {index|null, record}
  const [deleting, setDeleting] = useState(null);

  const zones = useQuery({ queryKey: ['client', 'dns'], queryFn: () => api.get('/api/client/dns/zones').then((r) => r.data || []) });
  const list = zones.data || [];
  const current = list.find((z) => z.domain === domain) || list[0];
  const records = useMemo(() => (current?.records || []).map((r, index) => ({ ...r, index }))
    .filter((r) => !filter || `${r.name} ${r.type} ${r.value}`.toLowerCase().includes(filter.toLowerCase())), [current, filter]);

  const save = useMutation({
    mutationFn: ({ index, record }) => {
      const body = { domain: current.domain, ...record, ttl: Number(record.ttl) || 14400, priority: Number(record.priority) || 10 };
      return index == null ? api.post('/api/client/dns/record', body) : api.post('/api/client/dns/record/update', { ...body, index });
    },
    onSuccess: (r) => { toast.success(r.message); setEditing(null); qc.invalidateQueries({ queryKey: ['client', 'dns'] }); },
    onError: (e) => toast.error(e.message),
  });

  const rec = editing?.record || EMPTY;
  const setRec = (patch) => setEditing((e) => ({ ...e, record: { ...e.record, ...patch } }));

  return (
    <div className="space-y-6">
      <PageHeader
        title="DNS records"
        description="Where your domains point: websites (A/AAAA/CNAME), mail (MX) and verification or SPF/DKIM (TXT)."
        actions={
          <>
            {list.length > 1 && (
              <Select value={current?.domain || ''} onValueChange={setDomain}>
                <SelectTrigger className="w-56 font-mono text-xs"><SelectValue placeholder="Domain" /></SelectTrigger>
                <SelectContent>{list.map((z) => <SelectItem key={z.domain} value={z.domain} className="font-mono text-xs">{z.domain}</SelectItem>)}</SelectContent>
              </Select>
            )}
            <Button variant="outline" size="icon" onClick={() => zones.refetch()} aria-label="Reload"><RefreshCw className={zones.isFetching ? 'animate-spin' : ''} /></Button>
            <Button onClick={() => setEditing({ index: null, record: EMPTY })} disabled={!current}><Plus />Add record</Button>
          </>
        }
      />

      {zones.isLoading ? <Skeleton className="h-72" /> : !current ? (
        <EmptyState icon={Network} title="No DNS zones" description="Zones appear here for the domains on your account." />
      ) : (
        <Card>
          <div className="flex flex-wrap items-center justify-between gap-3 border-b p-3">
            <div className="flex items-center gap-2">
              <span className="font-mono text-sm font-medium">{current.domain}</span>
              <Badge variant="muted">{(current.records || []).length} records</Badge>
            </div>
            <div className="relative w-full sm:w-64">
              <Search className="absolute left-2.5 top-2.5 h-4 w-4 text-muted-foreground" />
              <Input value={filter} onChange={(e) => setFilter(e.target.value)} placeholder="Filter records…" className="pl-8" />
            </div>
          </div>
          <div className="overflow-x-auto">
            <Table>
              <TableHeader>
                <TableRow>
                  <TableHead>Name</TableHead>
                  <TableHead className="w-20">Type</TableHead>
                  <TableHead>Value</TableHead>
                  <TableHead className="w-24">TTL</TableHead>
                  <TableHead className="w-24 text-right">Actions</TableHead>
                </TableRow>
              </TableHeader>
              <TableBody>
                {records.length === 0 && <TableRow><TableCell colSpan={5} className="py-8 text-center text-sm text-muted-foreground">No records match.</TableCell></TableRow>}
                {records.map((r) => {
                  const locked = ['SOA', 'NS'].includes(String(r.type).toUpperCase());
                  return (
                    <TableRow key={`${r.index}-${r.name}-${r.type}`}>
                      <TableCell className="font-mono text-xs">{r.name}</TableCell>
                      <TableCell><Badge variant={TYPE_TONE[r.type] || 'muted'} className="font-mono">{r.type}</Badge></TableCell>
                      <TableCell className="max-w-[28rem]">
                        <span className="flex items-center gap-1">
                          {r.type === 'MX' && r.priority ? <span className="font-mono text-xs text-muted-foreground">{r.priority}</span> : null}
                          <span className="truncate font-mono text-xs" title={r.value}>{r.value}</span>
                          <CopyButton value={r.value} label="Copy value" className="h-6 w-6" />
                        </span>
                      </TableCell>
                      <TableCell className="font-mono text-xs text-muted-foreground">{r.ttl}s</TableCell>
                      <TableCell className="text-right">
                        {locked ? <span className="text-xs text-muted-foreground">managed</span> : (
                          <div className="flex justify-end gap-1">
                            <Button variant="ghost" size="icon" className="h-7 w-7" aria-label="Edit" onClick={() => setEditing({ index: r.index, record: { name: r.name || '@', type: r.type, value: r.value, ttl: r.ttl || 14400, priority: r.priority || 10 } })}><Pencil className="h-3.5 w-3.5" /></Button>
                            <Button variant="ghost" size="icon" className="h-7 w-7 text-muted-foreground hover:text-destructive" aria-label="Delete" onClick={() => setDeleting(r)}><Trash2 className="h-3.5 w-3.5" /></Button>
                          </div>
                        )}
                      </TableCell>
                    </TableRow>
                  );
                })}
              </TableBody>
            </Table>
          </div>
        </Card>
      )}

      <Dialog open={!!editing} onOpenChange={(o) => !o && setEditing(null)}>
        <DialogContent className="sm:max-w-md">
          <DialogHeader>
            <DialogTitle>{editing?.index == null ? 'Add record' : 'Edit record'}</DialogTitle>
            <DialogDescription>Changes are live within a few minutes; other DNS servers may cache the old value for up to the TTL.</DialogDescription>
          </DialogHeader>
          <form onSubmit={(e) => { e.preventDefault(); save.mutate({ index: editing.index, record: rec }); }} className="space-y-3">
            <div className="grid grid-cols-[1fr_7rem] gap-3">
              <div className="space-y-1.5">
                <Label htmlFor="r-name">Name</Label>
                <div className="flex items-center rounded-md border focus-within:ring-1 focus-within:ring-ring">
                  <input id="r-name" value={rec.name} onChange={(e) => setRec({ name: e.target.value })} className="h-9 min-w-0 flex-1 bg-transparent px-3 font-mono text-sm outline-none" required />
                  <span className="truncate pr-3 font-mono text-xs text-muted-foreground">.{current?.domain}</span>
                </div>
              </div>
              <div className="space-y-1.5">
                <Label>Type</Label>
                <Select value={rec.type} onValueChange={(v) => setRec({ type: v })}>
                  <SelectTrigger className="font-mono"><SelectValue /></SelectTrigger>
                  <SelectContent>{TYPES.map((t) => <SelectItem key={t} value={t} className="font-mono">{t}</SelectItem>)}</SelectContent>
                </Select>
              </div>
            </div>
            <div className="space-y-1.5">
              <Label htmlFor="r-value">Value</Label>
              <Input id="r-value" value={rec.value} onChange={(e) => setRec({ value: e.target.value })} className="font-mono" required />
              <p className="text-xs text-muted-foreground">{TYPE_HELP[rec.type]}. Use @ as the name for the domain itself.</p>
            </div>
            <div className="grid grid-cols-2 gap-3">
              <div className="space-y-1.5">
                <Label>TTL</Label>
                <Select value={String(rec.ttl)} onValueChange={(v) => setRec({ ttl: Number(v) })}>
                  <SelectTrigger><SelectValue /></SelectTrigger>
                  <SelectContent>{[[300, '5 minutes'], [3600, '1 hour'], [14400, '4 hours'], [86400, '1 day']].map(([v, l]) => <SelectItem key={v} value={String(v)}>{l}</SelectItem>)}</SelectContent>
                </Select>
              </div>
              {(rec.type === 'MX' || rec.type === 'SRV') && (
                <div className="space-y-1.5">
                  <Label htmlFor="r-prio">Priority</Label>
                  <Input id="r-prio" type="number" min={0} value={rec.priority} onChange={(e) => setRec({ priority: e.target.value })} />
                </div>
              )}
            </div>
            <DialogFooter className="pt-2">
              <Button type="button" variant="outline" onClick={() => setEditing(null)}>Cancel</Button>
              <Button type="submit" disabled={save.isPending}>{save.isPending && <Loader2 className="animate-spin" />}Save record</Button>
            </DialogFooter>
          </form>
        </DialogContent>
      </Dialog>

      <ConfirmDialog
        open={!!deleting}
        onOpenChange={(v) => !v && setDeleting(null)}
        title={`Delete this ${deleting?.type} record?`}
        description={`${deleting?.name} → ${deleting?.value}`}
        actionLabel="Delete record"
        onConfirm={async () => {
          try { const r = await api.post('/api/client/dns/record/delete', { domain: current.domain, index: deleting.index }); toast.success(r.message); qc.invalidateQueries({ queryKey: ['client', 'dns'] }); } catch (e) { toast.error(e.message); }
          setDeleting(null);
        }}
      />
    </div>
  );
}
