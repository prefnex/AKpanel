import { useEffect, useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { toast } from 'sonner';
import { ArrowRight, Loader2, Pencil, Plus, Shuffle, Trash2 } from 'lucide-react';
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
import { useDomains } from './domains/shared';

const EMPTY = { path: '/', match: 'exact', target: 'https://', code: 301, keep_path: false, hosts: 'both' };
const CODES = {
  301: 'Permanent (301)',
  302: 'Temporary (302)',
  307: 'Temporary, keep method (307)',
  308: 'Permanent, keep method (308)',
};
const HOSTS = { both: 'with and without www', bare: 'without www only', www: 'www only' };

function RedirectDialog({ value, domain, onSave, onClose }) {
  const [r, setR] = useState(EMPTY);
  useEffect(() => { if (value) setR({ ...EMPTY, ...value }); }, [value]);
  const set = (k) => (v) => setR((x) => ({ ...x, [k]: v }));
  const whole = r.path === '/' || r.path === '';
  return (
    <Dialog open={!!value} onOpenChange={(o) => !o && onClose()}>
      <DialogContent className="sm:max-w-lg">
        <DialogHeader>
          <DialogTitle>{value?.id ? 'Edit redirect' : 'Add a redirect'}</DialogTitle>
          <DialogDescription>Visitors of {domain}{whole ? '' : r.path} are sent to the destination.</DialogDescription>
        </DialogHeader>
        <form onSubmit={(e) => { e.preventDefault(); onSave(r); }} className="space-y-4">
          <div className="grid gap-3 sm:grid-cols-[1fr_9rem]">
            <div className="space-y-2">
              <Label htmlFor="rd-path">From path</Label>
              <Input id="rd-path" value={r.path} onChange={(e) => set('path')(e.target.value)} className="font-mono" placeholder="/old-page" />
            </div>
            <div className="space-y-2">
              <Label>Match</Label>
              <Select value={whole ? 'prefix' : r.match} onValueChange={set('match')} disabled={whole}>
                <SelectTrigger><SelectValue /></SelectTrigger>
                <SelectContent>
                  <SelectItem value="exact">Exactly</SelectItem>
                  <SelectItem value="prefix">And below</SelectItem>
                </SelectContent>
              </Select>
            </div>
          </div>
          <p className="-mt-2 text-xs text-muted-foreground">Use / for the whole site.</p>
          <div className="space-y-2">
            <Label htmlFor="rd-target">To URL</Label>
            <Input id="rd-target" value={r.target} onChange={(e) => set('target')(e.target.value)} className="font-mono" placeholder="https://example.com/new-page" required />
          </div>
          <div className="grid gap-3 sm:grid-cols-2">
            <div className="space-y-2">
              <Label>Type</Label>
              <Select value={String(r.code)} onValueChange={(v) => set('code')(Number(v))}>
                <SelectTrigger><SelectValue /></SelectTrigger>
                <SelectContent>{Object.entries(CODES).map(([k, v]) => <SelectItem key={k} value={k}>{v}</SelectItem>)}</SelectContent>
              </Select>
            </div>
            <div className="space-y-2">
              <Label>Applies to</Label>
              <Select value={r.hosts} onValueChange={set('hosts')}>
                <SelectTrigger><SelectValue /></SelectTrigger>
                <SelectContent>{Object.entries(HOSTS).map(([k, v]) => <SelectItem key={k} value={k}>{domain} {v}</SelectItem>)}</SelectContent>
              </Select>
            </div>
          </div>
          <label className="flex items-center justify-between gap-3 rounded-md border p-3">
            <span className="text-sm">
              <span className="font-medium">Keep the rest of the address</span>
              <span className="block text-xs text-muted-foreground">{whole ? `${domain}/about → destination/about` : `${r.path}/x → destination/x`}</span>
            </span>
            <Switch checked={r.keep_path} onCheckedChange={set('keep_path')} />
          </label>
          <DialogFooter>
            <Button type="button" variant="outline" onClick={onClose}>Cancel</Button>
            <Button type="submit">{value?.id ? 'Save' : 'Add'}</Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}

export default function ClientRedirectsPage() {
  const qc = useQueryClient();
  const domains = useDomains();
  const [domain, setDomain] = useState('');
  const [editing, setEditing] = useState(null);
  const list = domains.data || [];
  useEffect(() => { if (!domain && list.length) setDomain(list[0].domain); }, [list, domain]);

  const extras = useQuery({
    queryKey: ['client', 'redirects', domain],
    queryFn: () => api.get(`/api/client/domains/redirects?domain=${encodeURIComponent(domain)}`).then((r) => r.data || {}),
    enabled: !!domain,
  });
  const redirects = extras.data?.redirects || [];
  const force = !!extras.data?.force_https;
  const current = list.find((d) => d.domain === domain);

  const save = useMutation({
    mutationFn: (body) => api.post('/api/client/domains/redirects', { domain, ...body }),
    onSuccess: (r) => { toast.success(r.message); qc.invalidateQueries({ queryKey: ['client'] }); setEditing(null); },
    onError: (e) => toast.error(e.message, { duration: 10000 }),
  });
  const saveList = (next, forceHTTPS = force) => save.mutate({ force_https: forceHTTPS, redirects: next });
  const upsert = (r) => {
    const next = r.id ? redirects.map((x) => (x.id === r.id ? r : x)) : [...redirects, { ...r, id: `r${Date.now()}` }];
    saveList(next);
  };

  return (
    <div className="space-y-6">
      <PageHeader
        title="Redirects"
        description="Send visitors of a domain or a page somewhere else, and make every visit use HTTPS. Rules work with every web server setup and never block certificate renewal."
        actions={(
          <div className="flex items-center gap-2">
            <Select value={domain} onValueChange={setDomain}>
              <SelectTrigger className="w-56"><SelectValue placeholder="Domain" /></SelectTrigger>
              <SelectContent>{list.map((d) => <SelectItem key={d.domain} value={d.domain}>{d.domain}</SelectItem>)}</SelectContent>
            </Select>
            <Button onClick={() => setEditing({ ...EMPTY })} disabled={!domain}><Plus />Add redirect</Button>
          </div>
        )}
      />

      <Card className="flex flex-wrap items-center justify-between gap-3 p-4">
        <div>
          <p className="text-sm font-medium">Force HTTPS</p>
          <p className="text-xs text-muted-foreground">
            Send every http:// visit of {domain || 'the domain'} to https://.
            {current && current.ssl?.status !== 'valid' && current.ssl?.status !== 'expiring' && <span className="text-warning"> The domain has no trusted certificate yet — visitors would see a warning.</span>}
          </p>
        </div>
        <Switch checked={force} disabled={!domain || save.isPending || extras.isLoading} onCheckedChange={(v) => saveList(redirects, v)} />
      </Card>

      {extras.isLoading || domains.isLoading ? <Skeleton className="h-40" /> : !redirects.length ? (
        <EmptyState icon={Shuffle} title="No redirects" description={`Add one to send an old page, or all of ${domain || 'the domain'}, to a new address.`} action={<Button size="sm" onClick={() => setEditing({ ...EMPTY })} disabled={!domain}><Plus />Add redirect</Button>} />
      ) : (
        <Card className="divide-y">
          {redirects.map((r) => (
            <div key={r.id} className="flex flex-col gap-2 p-4 sm:flex-row sm:items-center">
              <div className="min-w-0 flex-1 space-y-1">
                <div className="flex min-w-0 flex-wrap items-center gap-2 font-mono text-sm">
                  <span className="truncate">{r.hosts === 'www' ? 'www.' : ''}{domain}{r.path === '/' ? '/*' : `${r.path}${r.match === 'prefix' ? '/*' : ''}`}</span>
                  <ArrowRight className="h-3.5 w-3.5 shrink-0 text-muted-foreground" />
                  <span className="truncate text-primary">{r.target}{r.keep_path ? '…' : ''}</span>
                </div>
                <div className="flex flex-wrap gap-1.5">
                  <Badge variant="muted" className="px-1.5 py-0 text-[11px]">{r.code}</Badge>
                  {r.hosts !== 'both' && <Badge variant="outline" className="px-1.5 py-0 text-[11px]">{HOSTS[r.hosts]}</Badge>}
                  {r.keep_path && <Badge variant="outline" className="px-1.5 py-0 text-[11px]">keeps path</Badge>}
                </div>
              </div>
              <div className="flex gap-1">
                <Button variant="ghost" size="icon" className="h-8 w-8" onClick={() => setEditing(r)} aria-label="Edit redirect"><Pencil className="h-4 w-4" /></Button>
                <Button variant="ghost" size="icon" className="h-8 w-8 text-muted-foreground hover:text-destructive" disabled={save.isPending} onClick={() => saveList(redirects.filter((x) => x.id !== r.id))} aria-label="Delete redirect">
                  {save.isPending ? <Loader2 className="h-4 w-4 animate-spin" /> : <Trash2 className="h-4 w-4" />}
                </Button>
              </div>
            </div>
          ))}
        </Card>
      )}
      <RedirectDialog value={editing} domain={domain} onSave={upsert} onClose={() => setEditing(null)} />
    </div>
  );
}
