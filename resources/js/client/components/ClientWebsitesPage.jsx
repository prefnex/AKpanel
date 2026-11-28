import { useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { toast } from 'sonner';
import {
  ExternalLink, FolderOpen, Globe, Loader2, Lock, LockOpen, MoreHorizontal, Pencil, Plus, Trash2,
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
import ConfirmDialog from '@/components/app/ConfirmDialog';
import { api } from '@/lib/api';
import { CopyButton } from './clientUI';

const FOLLOW = '__account__';

function PHPPicker({ site, versions, accountPHP }) {
  const qc = useQueryClient();
  const change = useMutation({
    mutationFn: (version) => api.post('/api/client/websites/php', { domain: site.domain, version }),
    onSuccess: (r) => { toast.success(r.message); qc.invalidateQueries({ queryKey: ['client', 'websites'] }); },
    onError: (e) => toast.error(e.message, { duration: 10000 }),
  });
  if (versions.length < 2) return <Badge variant="outline" className="font-mono">PHP {site.php_version}</Badge>;
  return (
    <Select value={site.php_override || FOLLOW} onValueChange={(v) => change.mutate(v === FOLLOW ? '' : v)} disabled={change.isPending}>
      <SelectTrigger className="h-8 w-[12rem] font-mono text-xs" aria-label={`PHP version for ${site.domain}`}>
        {change.isPending ? <span className="flex items-center gap-2"><Loader2 className="h-3.5 w-3.5 animate-spin" />Switching…</span> : <SelectValue />}
      </SelectTrigger>
      <SelectContent>
        <SelectItem value={FOLLOW} className="font-mono text-xs">PHP {accountPHP} · account default</SelectItem>
        {versions.filter((v) => v !== accountPHP).map((v) => <SelectItem key={v} value={v} className="font-mono text-xs">PHP {v}</SelectItem>)}
      </SelectContent>
    </Select>
  );
}

export default function ClientWebsitesPage({ onNavigateFiles }) {
  const qc = useQueryClient();
  const [adding, setAdding] = useState(false);
  const [domain, setDomain] = useState('');
  const [docrootSite, setDocrootSite] = useState(null);
  const [docroot, setDocroot] = useState('');
  const [deleting, setDeleting] = useState(null);

  const sites = useQuery({ queryKey: ['client', 'websites'], queryFn: () => api.get('/api/client/websites').then((r) => r.data || []) });
  const php = useQuery({ queryKey: ['client', 'php'], queryFn: () => api.get('/api/client/php/config').then((r) => r.data || {}) });
  const versions = php.data?.available_versions || [];
  const accountPHP = php.data?.active_version || '';
  const refresh = () => qc.invalidateQueries({ queryKey: ['client'] });

  const create = useMutation({
    mutationFn: () => api.post('/api/client/websites', { domain: domain.trim().toLowerCase() }),
    onSuccess: (r) => { toast.success(r.message); setAdding(false); setDomain(''); refresh(); },
    onError: (e) => toast.error(e.message),
  });
  const saveDocroot = useMutation({
    mutationFn: () => api.post('/api/client/websites/docroot', { domain: docrootSite.domain, document_root: docroot.trim() }),
    onSuccess: (r) => { toast.success(r.message); setDocrootSite(null); refresh(); },
    onError: (e) => toast.error(e.message),
  });

  return (
    <div className="space-y-6">
      <PageHeader
        title="Domains"
        description="Your websites, where their files live and the PHP version each one runs."
        actions={<Button onClick={() => setAdding(true)}><Plus />Add domain</Button>}
      />

      {sites.isLoading ? (
        <div className="space-y-2">{[0, 1].map((i) => <Skeleton key={i} className="h-20" />)}</div>
      ) : !(sites.data || []).length ? (
        <EmptyState icon={Globe} title="No domains yet" description="Add a domain or subdomain; it gets its own folder, DNS records and SSL." action={<Button size="sm" onClick={() => setAdding(true)}><Plus />Add domain</Button>} />
      ) : (
        <Card className="divide-y">
          {sites.data.map((site) => (
            <div key={site.domain} className="flex flex-col gap-3 p-4 md:flex-row md:items-center">
              <div className="flex min-w-0 flex-1 items-center gap-3">
                <div className="flex h-10 w-10 shrink-0 items-center justify-center rounded-lg border bg-muted/40"><Globe className="h-5 w-5 text-muted-foreground" /></div>
                <div className="min-w-0">
                  <div className="flex items-center gap-2">
                    <a href={`https://${site.domain}`} target="_blank" rel="noopener" className="truncate font-medium hover:underline">{site.domain}</a>
                    {site.ssl_enabled
                      ? <Badge variant="success" className="gap-1 px-1.5 py-0 text-[11px]"><Lock className="h-3 w-3" />SSL</Badge>
                      : <Badge variant="muted" className="gap-1 px-1.5 py-0 text-[11px]"><LockOpen className="h-3 w-3" />No SSL</Badge>}
                  </div>
                  <p className="flex items-center gap-0.5 font-mono text-xs text-muted-foreground"><span className="truncate">{site.document_root}</span><CopyButton value={site.document_root} label="Copy path" className="h-6 w-6" /></p>
                </div>
              </div>
              <div className="flex flex-wrap items-center gap-2">
                <PHPPicker site={site} versions={versions} accountPHP={accountPHP} />
                <Button variant="outline" size="sm" onClick={() => onNavigateFiles?.(site.document_root)}><FolderOpen />Files</Button>
                <DropdownMenu>
                  <DropdownMenuTrigger asChild><Button variant="ghost" size="icon" className="h-8 w-8" aria-label="More"><MoreHorizontal className="h-4 w-4" /></Button></DropdownMenuTrigger>
                  <DropdownMenuContent align="end">
                    <DropdownMenuItem asChild><a href={`https://${site.domain}`} target="_blank" rel="noopener"><ExternalLink />Open site</a></DropdownMenuItem>
                    <DropdownMenuItem onSelect={() => { setDocrootSite(site); setDocroot(site.document_root); }}><Pencil />Change document root</DropdownMenuItem>
                    <DropdownMenuSeparator />
                    <DropdownMenuItem className="text-destructive focus:text-destructive" onSelect={() => setDeleting(site)}><Trash2 />Delete domain</DropdownMenuItem>
                  </DropdownMenuContent>
                </DropdownMenu>
              </div>
            </div>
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
            <DialogDescription>Point the domain's DNS at this server, then add it here. It starts on your account's PHP version.</DialogDescription>
          </DialogHeader>
          <form onSubmit={(e) => { e.preventDefault(); create.mutate(); }} className="space-y-2">
            <Label htmlFor="new-domain">Domain or subdomain</Label>
            <Input id="new-domain" value={domain} onChange={(e) => setDomain(e.target.value)} placeholder="example.com or blog.example.com" className="font-mono" autoFocus required />
            <DialogFooter className="pt-3">
              <Button type="button" variant="outline" onClick={() => setAdding(false)}>Cancel</Button>
              <Button type="submit" disabled={create.isPending || !domain.trim()}>{create.isPending && <Loader2 className="animate-spin" />}Add domain</Button>
            </DialogFooter>
          </form>
        </DialogContent>
      </Dialog>

      <Dialog open={!!docrootSite} onOpenChange={(o) => !o && setDocrootSite(null)}>
        <DialogContent className="sm:max-w-md">
          <DialogHeader>
            <DialogTitle>Document root · {docrootSite?.domain}</DialogTitle>
            <DialogDescription>The folder the site serves files from, inside your home folder (for example a Laravel app's public folder).</DialogDescription>
          </DialogHeader>
          <Input value={docroot} onChange={(e) => setDocroot(e.target.value)} className="font-mono text-xs" />
          <DialogFooter>
            <Button variant="outline" onClick={() => setDocrootSite(null)}>Cancel</Button>
            <Button onClick={() => saveDocroot.mutate()} disabled={saveDocroot.isPending || !docroot.trim()}>{saveDocroot.isPending && <Loader2 className="animate-spin" />}Save</Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>

      <ConfirmDialog
        open={!!deleting}
        onOpenChange={(v) => !v && setDeleting(null)}
        title={`Delete ${deleting?.domain}?`}
        description="Its web server configuration and files are removed. Make sure you have a backup."
        confirmText={deleting?.domain}
        actionLabel="Delete domain"
        onConfirm={async () => {
          try { const r = await api.post('/api/client/websites/delete', { domain: deleting.domain }); toast.success(r.message); refresh(); } catch (e) { toast.error(e.message); }
          setDeleting(null);
        }}
      />
    </div>
  );
}
