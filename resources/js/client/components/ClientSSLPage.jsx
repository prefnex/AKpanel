import { useState } from 'react';
import { useMutation } from '@tanstack/react-query';
import { toast } from 'sonner';
import { Download, FileKey, Loader2, RefreshCw, ShieldCheck, Upload } from 'lucide-react';
import { Button } from '@/components/ui/button';
import { Badge } from '@/components/ui/badge';
import { Card } from '@/components/ui/card';
import { Label } from '@/components/ui/label';
import { Skeleton } from '@/components/ui/skeleton';
import { Textarea } from '@/components/ui/textarea';
import {
  Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle,
} from '@/components/ui/dialog';
import PageHeader from '@/components/app/PageHeader';
import { api } from '@/lib/api';
import { KindBadge, SSLBadge, useDomains, useRefreshDomains } from './domains/shared';

function InstallDialog({ domain, onClose }) {
  const refresh = useRefreshDomains();
  const [cert, setCert] = useState('');
  const [key, setKey] = useState('');
  const [chain, setChain] = useState('');
  const install = useMutation({
    mutationFn: () => api.post('/api/client/ssl/install', { domain, certificate: cert, private_key: key, ca_bundle: chain }),
    onSuccess: (r) => { toast.success(r.message); setCert(''); setKey(''); setChain(''); refresh(); onClose(); },
    onError: (e) => toast.error(e.message, { duration: 12000 }),
  });
  const fromFile = (setter) => (e) => {
    const f = e.target.files?.[0];
    if (f) f.text().then(setter);
    e.target.value = '';
  };
  const field = (id, label, value, setter, placeholder) => (
    <div className="space-y-1.5">
      <div className="flex items-center justify-between">
        <Label htmlFor={id}>{label}</Label>
        <label className="cursor-pointer text-xs text-primary hover:underline">
          Load file<input type="file" className="hidden" accept=".pem,.crt,.cer,.key,.txt,.ca-bundle" onChange={fromFile(setter)} />
        </label>
      </div>
      <Textarea id={id} value={value} onChange={(e) => setter(e.target.value)} placeholder={placeholder} className="h-28 font-mono text-[11px]" spellCheck={false} />
    </div>
  );
  return (
    <Dialog open={!!domain} onOpenChange={(o) => !o && onClose()}>
      <DialogContent className="max-h-[90vh] overflow-y-auto sm:max-w-2xl">
        <DialogHeader>
          <DialogTitle>Install a certificate · {domain}</DialogTitle>
          <DialogDescription>For a certificate you bought or made elsewhere. It is checked before it goes live: the key must match and the certificate must name {domain}. Automatic renewal stops for this domain until you request a free certificate again.</DialogDescription>
        </DialogHeader>
        <div className="space-y-3">
          {field('ssl-cert', 'Certificate (CRT)', cert, setCert, '-----BEGIN CERTIFICATE-----')}
          {field('ssl-key', 'Private key', key, setKey, '-----BEGIN PRIVATE KEY-----')}
          {field('ssl-chain', 'CA bundle (optional)', chain, setChain, '-----BEGIN CERTIFICATE----- (intermediate certificates)')}
        </div>
        <DialogFooter>
          <Button variant="outline" onClick={onClose}>Cancel</Button>
          <Button onClick={() => install.mutate()} disabled={install.isPending || !cert.trim() || !key.trim()}>{install.isPending ? <Loader2 className="animate-spin" /> : <Upload />}Install certificate</Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

export default function ClientSSLPage() {
  const domains = useDomains();
  const refresh = useRefreshDomains();
  const [installing, setInstalling] = useState(null);
  const issue = useMutation({
    mutationFn: (domain) => api.post('/api/client/ssl/issue', { domain }),
    onSuccess: (r) => { toast.success(r.message); refresh(); },
    onError: (e) => toast.error(e.message, { duration: 10000 }),
  });
  const download = async (domain) => {
    try {
      const r = await api.get(`/api/client/ssl/certificate?domain=${encodeURIComponent(domain)}`);
      const url = URL.createObjectURL(new Blob([r.data.certificate], { type: 'application/x-pem-file' }));
      const a = document.createElement('a');
      a.href = url;
      a.download = `${domain}.crt`;
      a.click();
      URL.revokeObjectURL(url);
    } catch (e) {
      toast.error(e.message);
    }
  };

  return (
    <div className="space-y-6">
      <PageHeader title="SSL/TLS" description="Every domain gets a free Let's Encrypt certificate that renews on its own. Install your own certificate when you need a specific one." />
      {domains.isLoading ? <Skeleton className="h-60" /> : (
        <Card className="divide-y">
          {(domains.data || []).map((d) => (
            <div key={d.domain} className="flex flex-col gap-3 p-4 md:flex-row md:items-center">
              <div className="min-w-0 flex-1 space-y-1">
                <div className="flex flex-wrap items-center gap-2">
                  <span className="font-medium">{d.domain}</span>
                  <KindBadge kind={d.kind} />
                  <SSLBadge ssl={d.ssl} />
                  {d.ssl?.custom && <Badge variant="outline" className="px-1.5 py-0 text-[11px]">Custom</Badge>}
                </div>
                {d.ssl?.status && d.ssl.status !== 'none' ? (
                  <p className="text-xs text-muted-foreground">
                    {d.ssl.issuer} · expires {d.ssl.expires} ({d.ssl.days_left} days)
                    {d.ssl.names?.length ? <span className="block truncate font-mono" title={d.ssl.names.join(', ')}>Covers {d.ssl.names.join(', ')}</span> : null}
                  </p>
                ) : <p className="text-xs text-muted-foreground">No certificate yet.</p>}
                {d.ssl?.last_error && !d.ssl.pending && <p className="text-xs text-destructive">{d.ssl.last_error}</p>}
              </div>
              <div className="flex flex-wrap gap-2">
                <Button size="sm" variant="outline" disabled={d.ssl?.pending || (issue.isPending && issue.variables === d.domain)} onClick={() => issue.mutate(d.domain)}>
                  {d.ssl?.pending ? <Loader2 className="animate-spin" /> : d.ssl?.status === 'valid' ? <RefreshCw /> : <ShieldCheck />}
                  {d.ssl?.pending ? 'Requesting…' : d.ssl?.status === 'valid' && !d.ssl?.custom ? 'Renew' : 'Get free SSL'}
                </Button>
                <Button size="sm" variant="ghost" onClick={() => setInstalling(d.domain)}><FileKey />Install custom</Button>
                {d.ssl?.status && d.ssl.status !== 'none' && <Button size="icon" variant="ghost" className="h-8 w-8" onClick={() => download(d.domain)} aria-label={`Download certificate of ${d.domain}`}><Download className="h-4 w-4" /></Button>}
              </div>
            </div>
          ))}
        </Card>
      )}
      <p className="text-xs text-muted-foreground">A free certificate needs the domain's DNS to point at this server. cpanel., webmail. and mail. of each domain are covered too.</p>
      <InstallDialog domain={installing} onClose={() => setInstalling(null)} />
    </div>
  );
}
