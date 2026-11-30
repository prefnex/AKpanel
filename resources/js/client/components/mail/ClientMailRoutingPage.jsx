import { useEffect, useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { toast } from 'sonner';
import { Loader2, Route, Save } from 'lucide-react';
import { Button } from '@/components/ui/button';
import { Card } from '@/components/ui/card';
import { Input } from '@/components/ui/input';
import { Skeleton } from '@/components/ui/skeleton';
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select';
import PageHeader from '@/components/app/PageHeader';
import EmptyState from '@/components/app/EmptyState';
import { api } from '@/lib/api';

const MODES = {
  local: 'Local — mailboxes on this server',
  remote: 'Remote — another mail server (Google, Microsoft…)',
  backup: 'Backup MX — hold mail, then pass it on',
};

function RouteRow({ route }) {
  const qc = useQueryClient();
  const [mode, setMode] = useState(route.mode);
  const [dest, setDest] = useState(route.destination || '');
  useEffect(() => { setMode(route.mode); setDest(route.destination || ''); }, [route]);
  const save = useMutation({
    mutationFn: () => api.post('/api/client/mail/routing', { domain: route.domain, mode, destination: dest }),
    onSuccess: (r) => { toast.success(r.message); qc.invalidateQueries({ queryKey: ['client', 'mailrouting'] }); },
    onError: (e) => toast.error(e.message, { duration: 10000 }),
  });
  const changed = mode !== route.mode || (mode !== 'local' && dest !== (route.destination || ''));
  return (
    <div className="flex flex-col gap-3 p-4 lg:flex-row lg:items-center">
      <p className="min-w-0 flex-1 font-medium">{route.domain}</p>
      <Select value={mode} onValueChange={setMode}>
        <SelectTrigger className="lg:w-80"><SelectValue /></SelectTrigger>
        <SelectContent>{Object.entries(MODES).map(([k, v]) => <SelectItem key={k} value={k}>{v}</SelectItem>)}</SelectContent>
      </Select>
      {mode !== 'local' && <Input value={dest} onChange={(e) => setDest(e.target.value)} placeholder="mx.example.com" className="font-mono lg:w-56" />}
      <Button size="sm" onClick={() => save.mutate()} disabled={!changed || save.isPending || (mode !== 'local' && !dest.trim())}>
        {save.isPending ? <Loader2 className="animate-spin" /> : <Save />}Save
      </Button>
    </div>
  );
}

export default function ClientMailRoutingPage() {
  const routes = useQuery({ queryKey: ['client', 'mailrouting'], queryFn: () => api.get('/api/client/mail/routing').then((r) => r.data || []) });
  return (
    <div className="space-y-6">
      <PageHeader
        title="Email routing"
        description="Where this server delivers mail for each domain. Choose Remote when the domain's mail is hosted elsewhere (and its MX records point there), so the website's own messages reach the right place."
      />
      {routes.isLoading ? <Skeleton className="h-40" /> : !(routes.data || []).length ? (
        <EmptyState icon={Route} title="No domains" description="Add a domain first." />
      ) : (
        <Card className="divide-y">{routes.data.map((r) => <RouteRow key={r.domain} route={r} />)}</Card>
      )}
    </div>
  );
}
