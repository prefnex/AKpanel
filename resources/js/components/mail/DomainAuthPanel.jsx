import { useEffect, useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { toast } from 'sonner';
import { CheckCircle2, Loader2, RefreshCw, Save, XCircle } from 'lucide-react';
import { Button } from '@/components/ui/button';
import { Badge } from '@/components/ui/badge';
import { Card } from '@/components/ui/card';
import { Input } from '@/components/ui/input';
import { Label } from '@/components/ui/label';
import { Skeleton } from '@/components/ui/skeleton';
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select';
import { api } from '@/lib/api';

const DMARC = {
  none: 'none — only report (start here)',
  quarantine: 'quarantine — failing mail goes to spam',
  reject: 'reject — failing mail is refused',
};
const MTASTS = {
  none: 'off',
  testing: 'testing — report TLS problems only',
  enforce: 'enforce — senders must use valid TLS',
};

function Check({ ok, title, value, hint }) {
  return (
    <div className="flex items-start gap-3 py-2.5">
      {ok ? <CheckCircle2 className="mt-0.5 h-4 w-4 shrink-0 text-success" /> : <XCircle className="mt-0.5 h-4 w-4 shrink-0 text-destructive" />}
      <div className="min-w-0 flex-1">
        <p className="text-sm font-medium">{title}</p>
        {value && <p className="break-all font-mono text-xs text-muted-foreground">{value}</p>}
        {!ok && hint && <p className="text-xs text-warning">{hint}</p>}
      </div>
    </div>
  );
}

/**
 * DomainAuthPanel: SPF, DKIM, DMARC, MX, reverse DNS and MTA-STS of one mail domain, with
 * the DMARC policy and MTA-STS mode that the panel can set. Shared by the root page and
 * the client panel (they pass their own API paths).
 */
export default function DomainAuthPanel({ domains, authURL, dmarcURL, mtastsURL }) {
  const qc = useQueryClient();
  const [domain, setDomain] = useState('');
  useEffect(() => { if (!domain && domains?.length) setDomain(domains[0]); }, [domains, domain]);
  const q = useQuery({
    queryKey: ['mail-auth', authURL, domain],
    queryFn: () => api.get(`${authURL}?domain=${encodeURIComponent(domain)}`).then((r) => r.data),
    enabled: !!domain,
  });
  const [dmarc, setDmarc] = useState({ policy: 'none', report_to: '' });
  const [sts, setSts] = useState({ mode: 'none', report_to: '' });
  useEffect(() => {
    if (!q.data) return;
    const rua = (q.data.health?.dmarc_record || '').match(/rua=mailto:([^;\s]+)/i);
    setDmarc({ policy: q.data.dmarc_policy || 'none', report_to: rua ? rua[1] : '' });
    setSts({ mode: q.data.mta_sts?.mode || 'none', report_to: q.data.mta_sts?.report_to || '' });
  }, [q.data]);
  const refresh = () => qc.invalidateQueries({ queryKey: ['mail-auth', authURL, domain] });
  const saveDmarc = useMutation({
    mutationFn: () => api.post(dmarcURL, { domain, ...dmarc }),
    onSuccess: (r) => { toast.success(r.message); refresh(); },
    onError: (e) => toast.error(e.message, { duration: 12000 }),
  });
  const saveSts = useMutation({
    mutationFn: () => api.post(mtastsURL, { domain, ...sts }),
    onSuccess: (r) => { toast.success(r.message, { duration: 8000 }); refresh(); },
    onError: (e) => toast.error(e.message, { duration: 12000 }),
  });

  if (!domains) return <Skeleton className="h-64" />;
  if (!domains.length) return <Card className="p-6 text-sm text-muted-foreground">No mail domains yet.</Card>;
  const d = q.data;
  const h = d?.health || {};

  return (
    <div className="space-y-4">
      <div className="flex flex-wrap items-center gap-2">
        <Select value={domain} onValueChange={setDomain}>
          <SelectTrigger className="w-72 font-mono text-xs"><SelectValue /></SelectTrigger>
          <SelectContent>{domains.map((x) => <SelectItem key={x} value={x} className="font-mono text-xs">{x}</SelectItem>)}</SelectContent>
        </Select>
        <Button variant="outline" size="sm" onClick={() => q.refetch()} disabled={q.isFetching}>{q.isFetching ? <Loader2 className="animate-spin" /> : <RefreshCw />}Check again</Button>
        {d && <Badge variant={h.deliverability_rate >= 80 ? 'success' : h.deliverability_rate >= 50 ? 'warning' : 'danger'}>{h.deliverability_rate}% of checks pass</Badge>}
      </div>

      {q.isLoading || !d ? <Skeleton className="h-64" /> : (
        <div className="grid gap-4 lg:grid-cols-2">
          <Card className="divide-y px-4 py-1">
            <Check ok={h.spf_valid} title="SPF" value={h.spf_record} hint="Lists the servers allowed to send for the domain." />
            <Check ok={h.dkim_valid} title="DKIM signature" value={h.dkim_record && h.dkim_record.length > 90 ? `${h.dkim_record.slice(0, 90)}…` : h.dkim_record} hint="Mail is signed; the public key must be in DNS." />
            <Check ok={h.dmarc_valid} title="DMARC" value={h.dmarc_record} hint="Tells receivers what to do with mail that fails SPF and DKIM." />
            <Check ok={h.mx_valid} title="MX" value={h.mx_record} hint="Where mail for the domain is delivered." />
            <Check ok={h.ptr_valid} title="Reverse DNS (PTR)" value={h.ptr_record} hint="Set it at your server provider (Hetzner, OVH…): the IP must point at the mail host name. Gmail and Outlook refuse or spam mail without it." />
            <Check ok={d.mta_sts?.mode && d.mta_sts.mode !== 'none'} title="MTA-STS / TLS-RPT" value={d.mta_sts?.mode && d.mta_sts.mode !== 'none' ? `${d.mta_sts.mode} · ${d.tls_rpt || 'TLS-RPT record not visible yet'}` : ''} hint="Optional: makes other servers deliver to you over valid TLS only." />
          </Card>

          <div className="space-y-4">
            <Card className="space-y-3 p-4">
              <div>
                <p className="text-sm font-medium">DMARC policy</p>
                <p className="text-xs text-muted-foreground">Start with “none” and move to quarantine, then reject, once SPF and DKIM pass. The panel refuses a stricter policy while they fail.</p>
              </div>
              <div className="grid gap-2 sm:grid-cols-2">
                <div className="space-y-1">
                  <Label className="text-xs">Policy</Label>
                  <Select value={dmarc.policy} onValueChange={(v) => setDmarc({ ...dmarc, policy: v })}>
                    <SelectTrigger><SelectValue /></SelectTrigger>
                    <SelectContent>{Object.entries(DMARC).map(([k, v]) => <SelectItem key={k} value={k}>{v}</SelectItem>)}</SelectContent>
                  </Select>
                </div>
                <div className="space-y-1">
                  <Label className="text-xs">Reports to (optional)</Label>
                  <Input value={dmarc.report_to} onChange={(e) => setDmarc({ ...dmarc, report_to: e.target.value.trim() })} placeholder={`dmarc@${domain}`} className="font-mono text-xs" />
                </div>
              </div>
              <Button size="sm" onClick={() => saveDmarc.mutate()} disabled={saveDmarc.isPending || !d.dns_local}>{saveDmarc.isPending ? <Loader2 className="animate-spin" /> : <Save />}Save DMARC</Button>
              {!d.dns_local && <p className="text-xs text-warning">The DNS of this domain is not hosted here: set the record at your DNS provider.</p>}
            </Card>

            <Card className="space-y-3 p-4">
              <div>
                <p className="text-sm font-medium">MTA-STS and TLS reports</p>
                <p className="text-xs text-muted-foreground">Publishes mta-sts.{domain} with its certificate and the DNS records. Run “testing” for a few weeks, read the reports, then enforce.</p>
              </div>
              <div className="grid gap-2 sm:grid-cols-2">
                <div className="space-y-1">
                  <Label className="text-xs">Mode</Label>
                  <Select value={sts.mode} onValueChange={(v) => setSts({ ...sts, mode: v })}>
                    <SelectTrigger><SelectValue /></SelectTrigger>
                    <SelectContent>{Object.entries(MTASTS).map(([k, v]) => <SelectItem key={k} value={k}>{v}</SelectItem>)}</SelectContent>
                  </Select>
                </div>
                <div className="space-y-1">
                  <Label className="text-xs">TLS reports to</Label>
                  <Input value={sts.report_to} onChange={(e) => setSts({ ...sts, report_to: e.target.value.trim() })} placeholder={`postmaster@${domain}`} className="font-mono text-xs" />
                </div>
              </div>
              <Button size="sm" onClick={() => saveSts.mutate()} disabled={saveSts.isPending || !d.dns_local}>{saveSts.isPending ? <Loader2 className="animate-spin" /> : <Save />}Save MTA-STS</Button>
            </Card>
          </div>
        </div>
      )}
    </div>
  );
}
