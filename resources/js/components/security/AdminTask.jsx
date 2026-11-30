import { useEffect } from 'react';
import { useQuery } from '@tanstack/react-query';
import { CheckCircle2, Loader2, XCircle } from 'lucide-react';
import { Card } from '@/components/ui/card';
import { Progress } from '@/components/ui/progress';
import { api } from '@/lib/api';

/** useAdminTask polls an admin background task until it ends. */
export function useAdminTask(id) {
  return useQuery({
    queryKey: ['admin-task', id],
    queryFn: () => api.get(`/api/security/task?id=${encodeURIComponent(id)}`).then((r) => r.data),
    enabled: !!id,
    refetchInterval: (q) => (['completed', 'failed'].includes(q.state.data?.status) ? false : 1500),
  });
}

/** AdminTask shows progress and the log of a background task; onDone runs once it ends. */
export default function AdminTask({ id, onDone }) {
  const t = useAdminTask(id).data;
  const ended = t?.status === 'completed' || t?.status === 'failed';
  useEffect(() => { if (ended) onDone?.(t); }, [ended]); // eslint-disable-line react-hooks/exhaustive-deps
  if (!id) return null;
  const done = t?.status === 'completed';
  const failed = t?.status === 'failed';
  return (
    <Card className="space-y-2 p-4">
      <div className="flex items-center gap-2 text-sm">
        {done ? <CheckCircle2 className="h-4 w-4 text-success" /> : failed ? <XCircle className="h-4 w-4 text-destructive" /> : <Loader2 className="h-4 w-4 animate-spin text-primary" />}
        <span className="font-medium">{t?.title || 'Starting…'}</span>
        <span className="ml-auto text-xs text-muted-foreground">{done ? 'Done' : failed ? 'Failed' : `${t?.progress ?? 0}%`}</span>
      </div>
      {!ended && <Progress value={t?.progress ?? 3} className="h-1.5" />}
      {failed && t?.error && <p className="text-sm text-destructive">{t.error}</p>}
      {t?.logs?.length > 0 && <pre className="max-h-56 overflow-auto rounded bg-muted/50 p-2 font-mono text-[11px] leading-relaxed text-muted-foreground">{t.logs.slice(-40).join('\n')}</pre>}
    </Card>
  );
}
