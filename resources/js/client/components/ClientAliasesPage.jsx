import { useEffect, useState } from 'react';
import { useMutation } from '@tanstack/react-query';
import { toast } from 'sonner';
import { ArrowRight, Link2, Loader2, Plus } from 'lucide-react';
import { Button } from '@/components/ui/button';
import { Card } from '@/components/ui/card';
import { Input } from '@/components/ui/input';
import { Label } from '@/components/ui/label';
import { Skeleton } from '@/components/ui/skeleton';
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select';
import {
  Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle,
} from '@/components/ui/dialog';
import PageHeader from '@/components/app/PageHeader';
import EmptyState from '@/components/app/EmptyState';
import { api } from '@/lib/api';
import { DeleteDomainDialog, useDomains, useRefreshDomains } from './domains/shared';
import { DomainRow } from './ClientWebsitesPage';

export default function ClientAliasesPage() {
  const refresh = useRefreshDomains();
  const domains = useDomains();
  const [adding, setAdding] = useState(false);
  const [domain, setDomain] = useState('');
  const [target, setTarget] = useState('');
  const [deleting, setDeleting] = useState(null);

  const all = domains.data || [];
  const targets = all.filter((d) => d.kind !== 'alias' && d.site_type !== 'proxy');
  const aliases = all.filter((d) => d.kind === 'alias');
  useEffect(() => { if (!target && targets.length) setTarget(targets[0].domain); }, [targets, target]);

  const create = useMutation({
    mutationFn: () => api.post('/api/client/domains', { kind: 'alias', domain: domain.trim().toLowerCase(), target }),
    onSuccess: (r) => { toast.success(r.message, { duration: 8000 }); setAdding(false); setDomain(''); refresh(); },
    onError: (e) => toast.error(e.message, { duration: 10000 }),
  });

  return (
    <div className="space-y-6">
      <PageHeader
        title="Parked domains"
        description="Extra domains that show one of your sites — the same files, with their own DNS zone and certificate. To send visitors to another address instead, use Redirects."
        actions={<Button onClick={() => setAdding(true)} disabled={!targets.length}><Plus />Park a domain</Button>}
      />
      {domains.isLoading ? <Skeleton className="h-40" /> : !aliases.length ? (
        <EmptyState icon={Link2} title="No parked domains" description="Park example.net on example.com so both names show the same site." action={<Button size="sm" onClick={() => setAdding(true)} disabled={!targets.length}><Plus />Park a domain</Button>} />
      ) : (
        <Card className="divide-y">
          {aliases.map((a) => (
            <DomainRow
              key={a.domain}
              site={a}
              onDelete={setDeleting}
              extra={<p className="flex items-center gap-1.5 text-xs text-muted-foreground">Shows <ArrowRight className="h-3 w-3" /><span className="font-medium text-foreground">{a.alias_of}</span></p>}
            />
          ))}
        </Card>
      )}

      <Dialog open={adding} onOpenChange={setAdding}>
        <DialogContent className="sm:max-w-md">
          <DialogHeader>
            <DialogTitle>Park a domain</DialogTitle>
            <DialogDescription>Point the domain's nameservers or A record at this server first.</DialogDescription>
          </DialogHeader>
          <form onSubmit={(e) => { e.preventDefault(); create.mutate(); }} className="space-y-4">
            <div className="space-y-2">
              <Label htmlFor="alias-domain">Domain to park</Label>
              <Input id="alias-domain" value={domain} onChange={(e) => setDomain(e.target.value)} placeholder="example.net" className="font-mono" autoFocus required />
            </div>
            <div className="space-y-2">
              <Label>Shows the site of</Label>
              <Select value={target} onValueChange={setTarget}>
                <SelectTrigger><SelectValue /></SelectTrigger>
                <SelectContent>{targets.map((t) => <SelectItem key={t.domain} value={t.domain}>{t.domain}</SelectItem>)}</SelectContent>
              </Select>
            </div>
            <DialogFooter>
              <Button type="button" variant="outline" onClick={() => setAdding(false)}>Cancel</Button>
              <Button type="submit" disabled={create.isPending || !domain.trim() || !target}>{create.isPending && <Loader2 className="animate-spin" />}Park domain</Button>
            </DialogFooter>
          </form>
        </DialogContent>
      </Dialog>
      <DeleteDomainDialog domain={deleting} onClose={() => setDeleting(null)} />
    </div>
  );
}
