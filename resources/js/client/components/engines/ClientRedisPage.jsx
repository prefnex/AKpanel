import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { toast } from 'sonner';
import { Eraser, Loader2, Lock, Power, PowerOff, Zap } from 'lucide-react';
import { Button } from '@/components/ui/button';
import { Badge } from '@/components/ui/badge';
import { Card } from '@/components/ui/card';
import { Skeleton } from '@/components/ui/skeleton';
import PageHeader from '@/components/app/PageHeader';
import EmptyState from '@/components/app/EmptyState';
import { api } from '@/lib/api';
import { CopyButton } from '../clientUI';

function Snippet({ title, code }) {
  return (
    <div className="space-y-1.5">
      <div className="flex items-center justify-between"><p className="text-sm font-medium">{title}</p><CopyButton value={code} label={`Copy ${title}`} /></div>
      <pre className="overflow-x-auto rounded-md bg-muted/50 p-3 font-mono text-[11px] leading-relaxed">{code}</pre>
    </div>
  );
}

export default function ClientRedisPage() {
  const qc = useQueryClient();
  const q = useQuery({ queryKey: ['client', 'redis'], queryFn: () => api.get('/api/client/redis').then((r) => r.data), refetchInterval: 15000 });
  const act = useMutation({
    mutationFn: (action) => api.post('/api/client/redis', { action }),
    onSuccess: (r) => { toast.success(r.message); qc.invalidateQueries({ queryKey: ['client', 'redis'] }); },
    onError: (e) => toast.error(e.message, { duration: 10000 }),
  });
  const s = q.data;
  if (q.isLoading) return <Skeleton className="h-64" />;
  if (!s?.available) {
    return (
      <div className="space-y-6">
        <PageHeader title="Redis" description="An in-memory cache and data store for your applications." />
        <EmptyState icon={Zap} title="Redis is not available on this server" description="Ask your hosting provider to install it." />
      </div>
    );
  }
  return (
    <div className="space-y-6">
      <PageHeader
        title="Redis"
        description="Your own Redis, private to this account: it listens only on a socket inside your home folder, so no other account can reach it, and it uses your plan's memory."
        actions={s.running
          ? <Button variant="outline" onClick={() => act.mutate('disable')} disabled={act.isPending}><PowerOff />Stop</Button>
          : <Button onClick={() => act.mutate('enable')} disabled={act.isPending}>{act.isPending ? <Loader2 className="animate-spin" /> : <Power />}Start Redis</Button>}
      />
      <Card className="grid gap-4 p-5 sm:grid-cols-4">
        <div><p className="text-xs text-muted-foreground">Status</p>{s.running ? <Badge variant="success">Running{s.version ? ` · ${s.version}` : ''}</Badge> : <Badge variant="muted">{s.enabled ? 'Stopped (crashed?)' : 'Off'}</Badge>}</div>
        <div><p className="text-xs text-muted-foreground">Memory</p><p className="font-medium">{s.used_mb} MB of {s.max_mb} MB</p></div>
        <div><p className="text-xs text-muted-foreground">Keys</p><p className="font-medium">{s.keys}</p></div>
        <div className="flex items-start justify-end">
          {s.running && <Button size="sm" variant="ghost" className="text-destructive hover:text-destructive" disabled={act.isPending} onClick={() => { if (window.confirm('Delete every key?')) act.mutate('flush'); }}><Eraser />Empty</Button>}
        </div>
        <div className="sm:col-span-4">
          <p className="text-xs text-muted-foreground">Socket</p>
          <p className="flex items-center gap-1 font-mono text-sm">{s.socket}<CopyButton value={s.socket} /></p>
          <p className="mt-1 flex items-center gap-1.5 text-xs text-muted-foreground"><Lock className="h-3 w-3" />No password needed: only your account can open the socket. When memory is full, the least used keys are removed.</p>
        </div>
      </Card>
      {s.running && (
        <Card className="space-y-4 p-5">
          <Snippet title="PHP (phpredis)" code={`$redis = new Redis();\n$redis->connect('${s.socket}');`} />
          <Snippet title="Laravel (.env)" code={`REDIS_CLIENT=phpredis\nREDIS_HOST=${s.socket}\nREDIS_PORT=0\nREDIS_PASSWORD=null`} />
          <Snippet title="WordPress (wp-config.php, Redis Object Cache)" code={`define('WP_REDIS_SCHEME', 'unix');\ndefine('WP_REDIS_PATH', '${s.socket}');`} />
          <Snippet title="Node.js (ioredis)" code={`const Redis = require('ioredis');\nconst redis = new Redis({ path: '${s.socket}' });`} />
        </Card>
      )}
    </div>
  );
}
