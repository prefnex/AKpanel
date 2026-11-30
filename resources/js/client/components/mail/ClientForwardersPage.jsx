import { useEffect, useMemo, useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { toast } from 'sonner';
import { ArrowRight, Forward, Loader2, Plus, Trash2 } from 'lucide-react';
import { Button } from '@/components/ui/button';
import { Badge } from '@/components/ui/badge';
import { Card } from '@/components/ui/card';
import { Input } from '@/components/ui/input';
import { InputGroup } from '@/components/ui/input-group';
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
import { useDomains } from '../domains/shared';

export default function ClientForwardersPage() {
  const qc = useQueryClient();
  const list = useQuery({ queryKey: ['client', 'forwarders'], queryFn: () => api.get('/api/client/mail/forwarders').then((r) => r.data || []) });
  const domains = useDomains();
  const mailDomains = useMemo(() => (domains.data || []).filter((d) => d.kind !== 'subdomain').map((d) => d.domain), [domains.data]);
  const [open, setOpen] = useState(false);
  const [local, setLocal] = useState('');
  const [domain, setDomain] = useState('');
  const [catchAll, setCatchAll] = useState(false);
  const [dest, setDest] = useState('');
  useEffect(() => { if (!domain && mailDomains.length) setDomain(mailDomains[0]); }, [mailDomains, domain]);
  const refresh = () => qc.invalidateQueries({ queryKey: ['client', 'forwarders'] });

  const create = useMutation({
    mutationFn: () => api.post('/api/client/mail/forwarders', {
      source: catchAll ? `@${domain}` : `${local.trim().toLowerCase()}@${domain}`,
      destinations: dest.split(/[\s,;]+/).filter(Boolean),
    }),
    onSuccess: (r) => { toast.success(r.message); setOpen(false); setLocal(''); setDest(''); setCatchAll(false); refresh(); },
    onError: (e) => toast.error(e.message, { duration: 10000 }),
  });
  const remove = useMutation({
    mutationFn: (f) => api.post('/api/client/mail/forwarders/delete', { source: f.source, destination: f.destination }),
    onSuccess: (r) => { toast.success(r.message); refresh(); },
    onError: (e) => toast.error(e.message),
  });

  return (
    <div className="space-y-6">
      <PageHeader
        title="Forwarders"
        description="Send a copy of mail for an address to other addresses. An address does not need a mailbox to be forwarded; a catch-all forwards every address of a domain that has no mailbox."
        actions={<Button onClick={() => setOpen(true)} disabled={!mailDomains.length}><Plus />Add forwarder</Button>}
      />
      {list.isLoading ? <Skeleton className="h-40" /> : !(list.data || []).length ? (
        <EmptyState icon={Forward} title="No forwarders" description="Forward sales@ to your personal address, or a whole domain to one inbox." action={<Button size="sm" onClick={() => setOpen(true)} disabled={!mailDomains.length}><Plus />Add forwarder</Button>} />
      ) : (
        <Card className="divide-y">
          {list.data.map((f) => (
            <div key={`${f.source}>${f.destination}`} className="flex items-center gap-3 p-3.5">
              <div className="flex min-w-0 flex-1 flex-wrap items-center gap-2 font-mono text-sm">
                <span className="truncate">{f.source.startsWith('@') ? `*${f.source}` : f.source}</span>
                {f.source.startsWith('@') && <Badge variant="info" className="px-1.5 py-0 font-sans text-[11px]">Catch-all</Badge>}
                <ArrowRight className="h-3.5 w-3.5 shrink-0 text-muted-foreground" />
                <span className="truncate text-muted-foreground">{f.destination}</span>
              </div>
              <Button variant="ghost" size="icon" className="h-8 w-8 text-muted-foreground hover:text-destructive" disabled={remove.isPending} onClick={() => remove.mutate(f)} aria-label={`Remove forwarder ${f.source} to ${f.destination}`}>
                <Trash2 className="h-4 w-4" />
              </Button>
            </div>
          ))}
        </Card>
      )}

      <Dialog open={open} onOpenChange={setOpen}>
        <DialogContent className="sm:max-w-lg">
          <DialogHeader>
            <DialogTitle>Add a forwarder</DialogTitle>
            <DialogDescription>Mail sent to the address is delivered to every destination.</DialogDescription>
          </DialogHeader>
          <form onSubmit={(e) => { e.preventDefault(); create.mutate(); }} className="space-y-4">
            <div className="space-y-2">
              <Label htmlFor="fw-local">Address</Label>
              <div className="flex gap-2">
                <InputGroup id="fw-local" value={catchAll ? '*' : local} disabled={catchAll} onChange={(e) => setLocal(e.target.value.replace(/[\s@]/g, ''))} placeholder="sales" suffix={`@${domain}`} className="flex-1" required={!catchAll} />
                {mailDomains.length > 1 && (
                  <Select value={domain} onValueChange={setDomain}>
                    <SelectTrigger className="h-10 w-44"><SelectValue /></SelectTrigger>
                    <SelectContent>{mailDomains.map((d) => <SelectItem key={d} value={d}>{d}</SelectItem>)}</SelectContent>
                  </Select>
                )}
              </div>
              <label className="flex items-center gap-2 text-sm"><Switch checked={catchAll} onCheckedChange={setCatchAll} />Every address of {domain} without a mailbox (catch-all)</label>
            </div>
            <div className="space-y-2">
              <Label htmlFor="fw-dest">Forward to</Label>
              <Input id="fw-dest" value={dest} onChange={(e) => setDest(e.target.value)} placeholder="me@gmail.com, team@example.com" className="font-mono" required />
              <p className="text-xs text-muted-foreground">Separate several addresses with commas.</p>
            </div>
            <DialogFooter>
              <Button type="button" variant="outline" onClick={() => setOpen(false)}>Cancel</Button>
              <Button type="submit" disabled={create.isPending || !dest.trim() || (!catchAll && !local.trim())}>{create.isPending && <Loader2 className="animate-spin" />}Add forwarder</Button>
            </DialogFooter>
          </form>
        </DialogContent>
      </Dialog>
    </div>
  );
}
