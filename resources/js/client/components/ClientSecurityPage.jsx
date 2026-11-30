import { useEffect, useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { toast } from 'sonner';
import { Globe2, Loader2, Save } from 'lucide-react';
import { Button } from '@/components/ui/button';
import { Card } from '@/components/ui/card';
import { Skeleton } from '@/components/ui/skeleton';
import PageHeader from '@/components/app/PageHeader';
import { api } from '@/lib/api';
import { AllowlistEditor, HistoryCard, SessionsCard, TwoFactorCard } from '@/components/security/shared';

export default function ClientSecurityPage() {
  const qc = useQueryClient();
  const q = useQuery({ queryKey: ['client', 'security'], queryFn: () => api.get('/api/client/security').then((r) => r.data) });
  const [list, setList] = useState([]);
  useEffect(() => { if (q.data) setList(q.data.allowlist || []); }, [q.data]);
  const refresh = () => qc.invalidateQueries({ queryKey: ['client', 'security'] });
  const save = useMutation({
    mutationFn: () => api.post('/api/client/security/allowlist', { allowlist: list }),
    onSuccess: (r) => { toast.success(r.message); refresh(); },
    onError: (e) => toast.error(e.message, { duration: 10000 }),
  });
  if (q.isLoading) return <Skeleton className="h-96" />;
  const d = q.data;
  return (
    <div className="space-y-6">
      <PageHeader title="Security" description="Protect the sign-in to this panel: a second factor, the addresses allowed to sign in, and the browsers signed in now." />
      <TwoFactorCard enabled={d.two_factor} recoveryLeft={d.recovery_left} ops={{ begin: '/api/client/security/2fa-begin', confirm: '/api/client/security/2fa-confirm', disable: '/api/client/security/2fa-disable' }} onChange={refresh} />
      <Card className="space-y-3 p-5">
        <p className="flex items-center gap-2 font-medium"><Globe2 className="h-4 w-4" />Allowed addresses</p>
        <p className="text-sm text-muted-foreground">Leave empty to allow sign-in from anywhere. When set, only these addresses can use this panel (FTP, mail and SSH are not affected).</p>
        <AllowlistEditor value={d.allowlist} onChange={setList} yourIP={d.your_ip} />
        <div className="flex justify-end"><Button onClick={() => save.mutate()} disabled={save.isPending}>{save.isPending ? <Loader2 className="animate-spin" /> : <Save />}Save</Button></div>
      </Card>
      <SessionsCard sessions={d.sessions} current={d.current} revokeURL="/api/client/security/revoke" onChange={refresh} />
      <HistoryCard history={d.history} />
    </div>
  );
}
