import { useEffect, useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { toast } from 'sonner';
import {
  ExternalLink, FolderOpen, Globe, Loader2, MoreHorizontal, Pencil, Plus, Trash2,
} from 'lucide-react';
import { Button } from '@/components/ui/button';
import { Badge } from '@/components/ui/badge';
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
import { api } from '@/lib/api';
import { CopyButton } from './clientUI';
import { DeleteDomainDialog, KindBadge, SSLBadge, useDomains, useRefreshDomains } from './domains/shared';

const FOLLOW = '__account__';

function PHPPicker({ site, versions, accountPHP }) {
  const qc = useQueryClient();
  const change = useMutation({
    mutationFn: (version) => api.post('/api/client/websites/php', { domain: site.domain, version }),
    onSuccess: (r) => { toast.success(r.message); qc.invalidateQueries({ queryKey: ['client'] }); },
    onError: (e) => toast.error(e.message, { duration: 10000 }),
  });
  if (site.site_type === 'proxy') return <Badge variant="outline">Application</Badge>;
  if (versions.length < 2) return <Badge variant="outline" className="font-mono">PHP {site.php_version}</Badge>;
  return (
    <Select value={site.php_override || FOLLOW} onValueChange={(v) => change.mutate(v === FOLLOW ? '' : v)} disabled={change.isPending}>
      <SelectTrigger className="h-8 w-[12rem] font-mono text-xs" aria-label={`PHP version for ${site.domain}`}>
        {change.isPending ? <span className="flex items-center gap-2"><Loader2 className="h-3.5 w-3.5 animate-spin" />Switching…</span> : <SelectValue />}
      </SelectTrigger>
      <SelectContent>
        <SelectItem value={FOLLOW} className="font-mono text-xs">PHP {accountPHP} · account default</SelectItem>
        {/* A site pinned to the same version as the account still needs its own entry, or the picker shows blank. */}
        {versions.filter((v) => v !== accountPHP || v === site.php_override).map((v) => (
          <SelectItem key={v} value={v} className="font-mono text-xs">PHP {v}{v === accountPHP ? ' · pinned' : ''}</SelectItem>
        ))}
      </SelectContent>
    </Select>
  );
}

/** DomainRow: one site with SSL, PHP and actions; shared by the domain pages. */
export function DomainRow({ site, versions, accountPHP, onFiles, onDocroot, onDelete, extra }) {
  return (
    <div className="flex flex-col gap-3 p-4 md:flex-row md:items-center">
      <div className="flex min-w-0 flex-1 items-center gap-3">
        <div className="flex h-10 w-10 shrink-0 items-center justify-center rounded-lg border bg-muted/40"><Globe className="h-5 w-5 text-muted-foreground" /></div>
        <div className="min-w-0">
          <div className="flex flex-wrap items-center gap-2">
            <a href={`https://${site.domain}`} target="_blank" rel="noopener" className="truncate font-medium hover:underline">{site.domain}</a>
            <KindBadge kind={site.kind} />
            <SSLBadge ssl={site.ssl} />
            {site.redirects > 0 && <Badge variant="outline" className="px-1.5 py-0 text-[11px]">{site.redirects} redirect{site.redirects > 1 ? 's' : ''}</Badge>}
          </div>
          {extra || (
            <p className="flex items-center gap-0.5 font-mono text-xs text-muted-foreground"><span className="truncate">{site.document_root}</span><CopyButton value={site.document_root} label="Copy path" className="h-6 w-6" /></p>
          )}
        </div>
      </div>
      <div className="flex flex-wrap items-center gap-2">
        {versions && <PHPPicker site={site} versions={versions} accountPHP={accountPHP} />}
        {onFiles && <Button variant="outline" size="sm" onClick={() => onFiles(site.document_root)}><FolderOpen />Files</Button>}
        <DropdownMenu>
          <DropdownMenuTrigger asChild><Button variant="ghost" size="icon" className="h-8 w-8" aria-label="More"><MoreHorizontal className="h-4 w-4" /></Button></DropdownMenuTrigger>
          <DropdownMenuContent align="end">
            <DropdownMenuItem asChild><a href={`https://${site.domain}`} target="_blank" rel="noopener"><ExternalLink />Open site</a></DropdownMenuItem>
            {onDocroot && <DropdownMenuItem onSelect={() => onDocroot(site)}><Pencil />Change document root</DropdownMenuItem>}
            {site.kind !== 'main' && onDelete && (
              <>
                <DropdownMenuSeparator />
                <DropdownMenuItem className="text-destructive focus:text-destructive" onSelect={() => onDelete(site)}><Trash2 />Remove</DropdownMenuItem>
              </>
            )}
          </DropdownMenuContent>
        </DropdownMenu>
      </div>
    </div>
  );
}

/** usePHPVersions: the versions a site can pick and the account default. */
export function usePHPVersions() {
  const php = useQuery({ queryKey: ['client', 'php'], queryFn: () => api.get('/api/client/php/config').then((r) => r.data || {}) });
  return { versions: php.data?.available_versions || [], accountPHP: php.data?.active_version || '' };
}

/** DocrootDialog: move a site to another folder of the home. */
export function DocrootDialog({ site, onClose }) {
  const refresh = useRefreshDomains();
  const [docroot, setDocroot] = useState('');
  useEffect(() => { if (site) setDocroot(site.document_root || ''); }, [site]);
  const save = useMutation({
    mutationFn: () => api.post('/api/client/websites/docroot', { domain: site.domain, document_root: docroot.trim() }),
    onSuccess: (r) => { toast.success(r.message); onClose(); refresh(); },
    onError: (e) => toast.error(e.message),
  });
  return (
    <Dialog open={!!site} onOpenChange={(o) => !o && onClose()}>
      <DialogContent className="sm:max-w-md">
        <DialogHeader>
          <DialogTitle>Document root · {site?.domain}</DialogTitle>
          <DialogDescription>The folder the site serves files from, inside your home folder (for example a Laravel app's public folder).</DialogDescription>
        </DialogHeader>
        <Input value={docroot} onChange={(e) => setDocroot(e.target.value)} className="font-mono text-xs" />
        <DialogFooter>
          <Button variant="outline" onClick={onClose}>Cancel</Button>
          <Button onClick={() => save.mutate()} disabled={save.isPending || !docroot.trim()}>{save.isPending && <Loader2 className="animate-spin" />}Save</Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

export default function ClientWebsitesPage({ onNavigateFiles }) {
  const refresh = useRefreshDomains();
  const [adding, setAdding] = useState(false);
  const [domain, setDomain] = useState('');
  const [root, setRoot] = useState('');
  const [docrootSite, setDocrootSite] = useState(null);
  const [deleting, setDeleting] = useState(null);

  const domains = useDomains();
  const { versions, accountPHP } = usePHPVersions();
  const sites = (domains.data || []).filter((d) => d.kind === 'main' || d.kind === 'addon');

  const create = useMutation({
    mutationFn: () => api.post('/api/client/domains', { kind: 'addon', domain: domain.trim().toLowerCase(), document_root: root.trim() }),
    onSuccess: (r) => { toast.success(r.message, { duration: 8000 }); setAdding(false); setDomain(''); setRoot(''); refresh(); },
    onError: (e) => toast.error(e.message, { duration: 10000 }),
  });

  return (
    <div className="space-y-6">
      <PageHeader
        title="Domains"
        description="Your main domain and addon domains: each has its own folder, DNS zone and certificate. Subdomains, parked domains and redirects have their own pages."
        actions={<Button onClick={() => setAdding(true)}><Plus />Add domain</Button>}
      />

      {domains.isLoading ? (
        <div className="space-y-2">{[0, 1].map((i) => <Skeleton key={i} className="h-20" />)}</div>
      ) : !sites.length ? (
        <EmptyState icon={Globe} title="No domains yet" description="Add a domain; it gets its own folder, DNS zone and SSL certificate." action={<Button size="sm" onClick={() => setAdding(true)}><Plus />Add domain</Button>} />
      ) : (
        <Card className="divide-y">
          {sites.map((site) => (
            <DomainRow key={site.domain} site={site} versions={versions} accountPHP={accountPHP} onFiles={onNavigateFiles} onDocroot={setDocrootSite} onDelete={setDeleting} />
          ))}
        </Card>
      )}
      {versions.length > 1 && (
        <p className="text-xs text-muted-foreground">Sites on "account default" follow the version set on the PHP settings page; picking a version pins that site only. Switching takes effect without downtime.</p>
      )}

      <Dialog open={adding} onOpenChange={setAdding}>
        <DialogContent className="sm:max-w-md">
          <DialogHeader>
            <DialogTitle>Add a domain</DialogTitle>
            <DialogDescription>Point the domain's nameservers or A record at this server, then add it. A certificate is requested automatically.</DialogDescription>
          </DialogHeader>
          <form onSubmit={(e) => { e.preventDefault(); create.mutate(); }} className="space-y-4">
            <div className="space-y-2">
              <Label htmlFor="new-domain">Domain</Label>
              <Input id="new-domain" value={domain} onChange={(e) => setDomain(e.target.value)} placeholder="example.com" className="font-mono" autoFocus required />
            </div>
            <div className="space-y-2">
              <Label htmlFor="new-root">Document root <span className="font-normal text-muted-foreground">(optional)</span></Label>
              <Input id="new-root" value={root} onChange={(e) => setRoot(e.target.value)} placeholder={`domains/${domain.trim() || 'example.com'}/public_html`} className="font-mono text-xs" />
              <p className="text-xs text-muted-foreground">Relative to your home folder.</p>
            </div>
            <DialogFooter className="pt-1">
              <Button type="button" variant="outline" onClick={() => setAdding(false)}>Cancel</Button>
              <Button type="submit" disabled={create.isPending || !domain.trim()}>{create.isPending && <Loader2 className="animate-spin" />}Add domain</Button>
            </DialogFooter>
          </form>
        </DialogContent>
      </Dialog>

      <DocrootDialog site={docrootSite} onClose={() => setDocrootSite(null)} />
      <DeleteDomainDialog domain={deleting} onClose={() => setDeleting(null)} />
    </div>
  );
}
