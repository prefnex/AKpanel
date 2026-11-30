import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { Link } from 'react-router-dom';
import { toast } from 'sonner';
import { AlertTriangle, ArrowRight, CheckCircle2, Info, Loader2, RefreshCw, ShieldAlert, Wrench } from 'lucide-react';
import { Button } from '@/components/ui/button';
import { Badge } from '@/components/ui/badge';
import { Card } from '@/components/ui/card';
import { Skeleton } from '@/components/ui/skeleton';
import PageHeader from '@/components/app/PageHeader';
import { api } from '@/lib/api';
import { cn } from '@/lib/utils';

const STATUS = {
  critical: { icon: ShieldAlert, cls: 'text-destructive', badge: 'danger', label: 'Critical' },
  warn: { icon: AlertTriangle, cls: 'text-warning', badge: 'warning', label: 'Attention' },
  info: { icon: Info, cls: 'text-info', badge: 'info', label: 'Tip' },
  ok: { icon: CheckCircle2, cls: 'text-success', badge: 'success', label: 'OK' },
};
const ORDER = { critical: 0, warn: 1, info: 2, ok: 3 };

export default function SecurityCenterPage() {
  const qc = useQueryClient();
  const q = useQuery({ queryKey: ['security', 'advisor'], queryFn: () => api.get('/api/security/advisor').then((r) => r.data || []) });
  const fix = useMutation({
    mutationFn: (id) => api.post('/api/security/advisor/fix', { id }),
    onSuccess: (r) => { toast.success(r.message); qc.invalidateQueries({ queryKey: ['security'] }); },
    onError: (e) => toast.error(e.message, { duration: 12000 }),
  });
  const checks = [...(q.data || [])].sort((a, b) => ORDER[a.status] - ORDER[b.status]);
  const counts = checks.reduce((acc, c) => ({ ...acc, [c.status]: (acc[c.status] || 0) + 1 }), {});
  const score = checks.length ? Math.round((100 * ((counts.ok || 0) + 0.5 * (counts.info || 0))) / checks.length) : 0;

  return (
    <div className="space-y-6">
      <PageHeader
        title="Security center"
        description="Checks this server against the problems that get hosting servers taken over. Fixes the panel can apply safely have a button; the rest link to the page that handles them."
        actions={<Button variant="outline" onClick={() => q.refetch()} disabled={q.isFetching}>{q.isFetching ? <Loader2 className="animate-spin" /> : <RefreshCw />}Check again</Button>}
      />
      {q.isLoading ? <Skeleton className="h-96" /> : (
        <>
          <div className="grid gap-3 sm:grid-cols-4">
            <Card className="p-4">
              <p className="text-xs text-muted-foreground">Score</p>
              <p className={cn('text-3xl font-semibold', score >= 85 ? 'text-success' : score >= 60 ? 'text-warning' : 'text-destructive')}>{score}</p>
            </Card>
            {['critical', 'warn', 'ok'].map((k) => (
              <Card key={k} className="p-4">
                <p className="text-xs text-muted-foreground">{STATUS[k].label}</p>
                <p className={cn('text-3xl font-semibold', STATUS[k].cls)}>{counts[k] || 0}</p>
              </Card>
            ))}
          </div>
          <Card className="divide-y">
            {checks.map((c) => {
              const S = STATUS[c.status] || STATUS.info;
              return (
                <div key={c.id} className="flex flex-col gap-3 p-4 md:flex-row md:items-center">
                  <S.icon className={cn('h-5 w-5 shrink-0', S.cls)} />
                  <div className="min-w-0 flex-1">
                    <p className="flex flex-wrap items-center gap-2 font-medium">{c.title}<Badge variant="outline" className="px-1.5 py-0 text-[11px]">{c.category}</Badge></p>
                    <p className="text-sm text-muted-foreground">{c.detail}</p>
                  </div>
                  <div className="flex shrink-0 gap-2">
                    {c.fix && c.status !== 'ok' && (
                      <Button size="sm" onClick={() => fix.mutate(c.fix)} disabled={fix.isPending}>
                        {fix.isPending && fix.variables === c.fix ? <Loader2 className="animate-spin" /> : <Wrench />}Fix
                      </Button>
                    )}
                    {c.link && <Button size="sm" variant="ghost" asChild><Link to={c.link}>Open<ArrowRight /></Link></Button>}
                  </div>
                </div>
              );
            })}
          </Card>
        </>
      )}
    </div>
  );
}
