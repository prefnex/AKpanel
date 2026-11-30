import { useEffect, useState } from 'react';
import { useMutation } from '@tanstack/react-query';
import { toast } from 'sonner';
import { Layers, Loader2, Plus } from 'lucide-react';
import { Button } from '@/components/ui/button';
import { Card } from '@/components/ui/card';
import { Input } from '@/components/ui/input';
import { InputGroup } from '@/components/ui/input-group';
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
import { DocrootDialog, DomainRow, usePHPVersions } from './ClientWebsitesPage';

export default function ClientSubdomainsPage({ onNavigateFiles }) {
  const refresh = useRefreshDomains();
  const domains = useDomains();
  const { versions, accountPHP } = usePHPVersions();
  const [adding, setAdding] = useState(false);
  const [label, setLabel] = useState('');
  const [parent, setParent] = useState('');
  const [root, setRoot] = useState('');
  const [rootTouched, setRootTouched] = useState(false);
  const [docrootSite, setDocrootSite] = useState(null);
  const [deleting, setDeleting] = useState(null);

  const all = domains.data || [];
  const parents = all.filter((d) => d.kind === 'main' || d.kind === 'addon');
  const subs = all.filter((d) => d.kind === 'subdomain');
  useEffect(() => { if (!parent && parents.length) setParent(parents[0].domain); }, [parents, parent]);
  // Default folder: next to the parent's public_html, named after the subdomain.
  useEffect(() => { if (!rootTouched) setRoot(label ? `domains/${parent}/${label}` : ''); }, [label, parent, rootTouched]);

  const create = useMutation({
    mutationFn: () => api.post('/api/client/domains', { kind: 'subdomain', label: label.trim().toLowerCase(), parent, document_root: root.trim() }),
    onSuccess: (r) => { toast.success(r.message, { duration: 8000 }); setAdding(false); setLabel(''); setRootTouched(false); refresh(); },
    onError: (e) => toast.error(e.message, { duration: 10000 }),
  });

  return (
    <div className="space-y-6">
      <PageHeader
        title="Subdomains"
        description="Sites such as blog.example.com under one of your domains. The DNS record is added for you when the domain's DNS is hosted here."
        actions={<Button onClick={() => setAdding(true)} disabled={!parents.length}><Plus />Create subdomain</Button>}
      />
      {domains.isLoading ? <Skeleton className="h-40" /> : !subs.length ? (
        <EmptyState icon={Layers} title="No subdomains" description="Create one to run a separate site, a staging copy or an app under your domain." action={<Button size="sm" onClick={() => setAdding(true)} disabled={!parents.length}><Plus />Create subdomain</Button>} />
      ) : (
        <Card className="divide-y">
          {subs.map((s) => <DomainRow key={s.domain} site={s} versions={versions} accountPHP={accountPHP} onFiles={onNavigateFiles} onDocroot={setDocrootSite} onDelete={setDeleting} />)}
        </Card>
      )}

      <Dialog open={adding} onOpenChange={setAdding}>
        <DialogContent className="sm:max-w-lg">
          <DialogHeader>
            <DialogTitle>Create a subdomain</DialogTitle>
            <DialogDescription>It gets its own folder, vhost and certificate, and runs on your account's PHP.</DialogDescription>
          </DialogHeader>
          <form onSubmit={(e) => { e.preventDefault(); create.mutate(); }} className="space-y-4">
            <div className="space-y-2">
              <Label htmlFor="sub-label">Subdomain</Label>
              <div className="flex gap-2">
                <InputGroup id="sub-label" value={label} onChange={(e) => setLabel(e.target.value.replace(/\s/g, ''))} placeholder="blog" suffix={`.${parent}`} autoFocus required className="flex-1" />
                {parents.length > 1 && (
                  <Select value={parent} onValueChange={setParent}>
                    <SelectTrigger className="h-10 w-44"><SelectValue /></SelectTrigger>
                    <SelectContent>{parents.map((p) => <SelectItem key={p.domain} value={p.domain}>{p.domain}</SelectItem>)}</SelectContent>
                  </Select>
                )}
              </div>
            </div>
            <div className="space-y-2">
              <Label htmlFor="sub-root">Document root</Label>
              <Input id="sub-root" value={root} onChange={(e) => { setRootTouched(true); setRoot(e.target.value); }} className="font-mono text-xs" placeholder={`domains/${parent}/blog`} />
              <p className="text-xs text-muted-foreground">Relative to your home folder. Point it at an existing folder to serve files you already have.</p>
            </div>
            <DialogFooter>
              <Button type="button" variant="outline" onClick={() => setAdding(false)}>Cancel</Button>
              <Button type="submit" disabled={create.isPending || !label.trim()}>{create.isPending && <Loader2 className="animate-spin" />}Create</Button>
            </DialogFooter>
          </form>
        </DialogContent>
      </Dialog>
      <DocrootDialog site={docrootSite} onClose={() => setDocrootSite(null)} />
      <DeleteDomainDialog domain={deleting} onClose={() => setDeleting(null)} />
    </div>
  );
}
