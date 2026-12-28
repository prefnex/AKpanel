import { useEffect, useState } from 'react';
import { useQuery } from '@tanstack/react-query';
import { CheckCircle2, Loader2, XCircle } from 'lucide-react';
import { Progress } from '@/components/ui/progress';
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select';
import { api } from '@/lib/api';

/** useMailboxes: the account's mailboxes. */
export function useMailboxes() {
  return useQuery({ queryKey: ['client', 'emails'], queryFn: () => api.get('/api/client/emails').then((r) => r.data || []) });
}

/** useSelectedMailbox keeps a mailbox picked once the list has loaded. */
export function useSelectedMailbox(list) {
  const [email, setEmail] = useState('');
  useEffect(() => {
    if ((!email || !list.some((m) => m.email === email)) && list.length) setEmail(list[0].email);
  }, [list, email]);
  return [email, setEmail];
}

export function MailboxPicker({ list, value, onChange, className = 'w-64' }) {
  return (
    <Select value={value} onValueChange={onChange} disabled={!list.length}>
      <SelectTrigger className={className}><SelectValue placeholder="Mailbox" /></SelectTrigger>
      <SelectContent>{list.map((m) => <SelectItem key={m.email} value={m.email}>{m.email}</SelectItem>)}</SelectContent>
    </Select>
  );
}

/** useClientTask polls a background task of the account until it ends. */
export function useClientTask(id) {
  return useQuery({
    queryKey: ['client', 'task', id],
    queryFn: () => api.poll(`/api/client/tasks?id=${encodeURIComponent(id)}`).then((r) => r.data),
    enabled: !!id,
    refetchInterval: (q) => (['completed', 'failed'].includes(q.state.data?.status) ? false : 1500),
  });
}

/** TaskProgress shows the state, progress and log of a background task. */
export function TaskProgress({ id }) {
  const t = useClientTask(id).data;
  if (!id) return null;
  const done = t?.status === 'completed';
  const failed = t?.status === 'failed';
  return (
    <div className="space-y-2 rounded-lg border p-3">
      <div className="flex items-center gap-2 text-sm">
        {done ? <CheckCircle2 className="h-4 w-4 text-success" /> : failed ? <XCircle className="h-4 w-4 text-destructive" /> : <Loader2 className="h-4 w-4 animate-spin text-primary" />}
        <span className="font-medium">{t?.title || 'Starting…'}</span>
        <span className="ml-auto text-xs text-muted-foreground">{done ? 'Done' : failed ? 'Failed' : `${t?.progress ?? 0}%`}</span>
      </div>
      {!done && !failed && <Progress value={t?.progress ?? 0} className="h-1.5" />}
      {failed && t?.error && <p className="text-sm text-destructive">{t.error}</p>}
      {t?.logs?.length > 0 && (
        <pre className="max-h-48 overflow-auto rounded bg-muted/50 p-2 font-mono text-[11px] leading-relaxed text-muted-foreground">{t.logs.slice(-40).join('\n')}</pre>
      )}
    </div>
  );
}
