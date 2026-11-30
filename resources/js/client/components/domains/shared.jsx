import { useState } from 'react';
import { useQuery, useQueryClient } from '@tanstack/react-query';
import { toast } from 'sonner';
import { AlertTriangle, Loader2, Lock, LockOpen, ShieldAlert } from 'lucide-react';
import { Badge } from '@/components/ui/badge';
import { Button } from '@/components/ui/button';
import { Checkbox } from '@/components/ui/checkbox';
import { Label } from '@/components/ui/label';
import {
  Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle,
} from '@/components/ui/dialog';
import { api } from '@/lib/api';

/** useDomains: every domain of the account (main, addon, subdomain, alias). */
export function useDomains() {
  return useQuery({
    queryKey: ['client', 'domains'],
    queryFn: () => api.get('/api/client/domains').then((r) => r.data || []),
    // Poll while a certificate request is running.
    refetchInterval: (q) => ((q.state.data || []).some((d) => d.ssl?.pending) ? 5000 : false),
  });
}

export function useRefreshDomains() {
  const qc = useQueryClient();
  return () => qc.invalidateQueries({ queryKey: ['client'] });
}

const KIND = {
  main: { label: 'Main', variant: 'info' },
  addon: { label: 'Addon', variant: 'muted' },
  subdomain: { label: 'Subdomain', variant: 'muted' },
  alias: { label: 'Parked', variant: 'muted' },
};

export function KindBadge({ kind }) {
  const k = KIND[kind] || KIND.addon;
  return <Badge variant={k.variant} className="px-1.5 py-0 text-[11px]">{k.label}</Badge>;
}

/** SSLBadge: the certificate state of a domain in one badge. */
export function SSLBadge({ ssl }) {
  if (!ssl) return null;
  if (ssl.pending) return <Badge variant="info" className="gap-1 px-1.5 py-0 text-[11px]"><Loader2 className="h-3 w-3 animate-spin" />Requesting SSL</Badge>;
  switch (ssl.status) {
    case 'valid':
      return <Badge variant="success" className="gap-1 px-1.5 py-0 text-[11px]" title={`${ssl.issuer} · ${ssl.days_left} days left`}><Lock className="h-3 w-3" />SSL</Badge>;
    case 'expiring':
      return <Badge variant="warning" className="gap-1 px-1.5 py-0 text-[11px]" title={`${ssl.days_left} days left`}><AlertTriangle className="h-3 w-3" />SSL expiring</Badge>;
    case 'expired':
      return <Badge variant="danger" className="gap-1 px-1.5 py-0 text-[11px]"><ShieldAlert className="h-3 w-3" />SSL expired</Badge>;
    case 'self_signed':
      return <Badge variant="warning" className="gap-1 px-1.5 py-0 text-[11px]" title={ssl.last_error || 'Browsers will warn visitors'}><LockOpen className="h-3 w-3" />Self-signed</Badge>;
    default:
      return <Badge variant="muted" className="gap-1 px-1.5 py-0 text-[11px]" title={ssl.last_error}><LockOpen className="h-3 w-3" />No SSL</Badge>;
  }
}

/** DeleteDomainDialog: remove a domain, optionally with its files. */
export function DeleteDomainDialog({ domain, onClose }) {
  const refresh = useRefreshDomains();
  const [files, setFiles] = useState(false);
  const [busy, setBusy] = useState(false);
  const parked = domain?.kind === 'alias';
  const remove = async () => {
    setBusy(true);
    try {
      const r = await api.post('/api/client/domains/delete', { domain: domain.domain, delete_files: files && !parked });
      toast.success(r.message);
      refresh();
      onClose();
    } catch (e) {
      toast.error(e.message, { duration: 10000 });
    }
    setBusy(false);
  };
  return (
    <Dialog open={!!domain} onOpenChange={(o) => { if (!o) { setFiles(false); onClose(); } }}>
      <DialogContent className="sm:max-w-md">
        <DialogHeader>
          <DialogTitle>Remove {domain?.domain}?</DialogTitle>
          <DialogDescription>
            {parked
              ? `${domain?.domain} stops showing ${domain?.alias_of}. Its DNS zone and certificate are removed.`
              : 'The site stops being served and its DNS records and certificate are removed.'}
          </DialogDescription>
        </DialogHeader>
        {!parked && (
          <label className="flex items-start gap-3 rounded-md border p-3 text-sm">
            <Checkbox checked={files} onCheckedChange={(v) => setFiles(!!v)} className="mt-0.5" />
            <span>
              <Label className="cursor-pointer">Also delete its files</Label>
              <span className="block font-mono text-xs text-muted-foreground">{domain?.document_root}</span>
            </span>
          </label>
        )}
        <DialogFooter>
          <Button variant="outline" onClick={onClose}>Cancel</Button>
          <Button variant="destructive" onClick={remove} disabled={busy}>{busy && <Loader2 className="animate-spin" />}Remove domain</Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

/** relHome shows a path relative to the account home. */
export function relHome(path, username) {
  const home = `/home/${username}/`;
  return path?.startsWith(home) ? `~/${path.slice(home.length)}` : path;
}
