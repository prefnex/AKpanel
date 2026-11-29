import { useEffect, useState } from 'react';
import { Link } from 'react-router-dom';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { toast } from 'sonner';
import { Code2, Globe, Info, Loader2, Lock, Save } from 'lucide-react';
import { Button } from '@/components/ui/button';
import { Badge } from '@/components/ui/badge';
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from '@/components/ui/card';
import { Skeleton } from '@/components/ui/skeleton';
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select';
import PageHeader from '@/components/app/PageHeader';
import { api } from '@/lib/api';
import { cn } from '@/lib/utils';

const MB = (v) => parseInt(String(v || '').replace(/[^0-9]/g, ''), 10) || 0;

function Row({ label, help, children }) {
  return (
    <div className="flex flex-col gap-2 py-4 sm:flex-row sm:items-center sm:justify-between sm:gap-6">
      <div className="min-w-0 space-y-0.5">
        <p className="text-sm font-medium">{label}</p>
        {help && <p className="text-xs text-muted-foreground">{help}</p>}
      </div>
      <div className="shrink-0 sm:w-56">{children}</div>
    </div>
  );
}

export default function ClientPHPPage() {
  const qc = useQueryClient();
  const cfg = useQuery({ queryKey: ['client', 'php'], queryFn: () => api.get('/api/client/php/config').then((r) => r.data || {}) });
  const d = cfg.data || {};
  const [version, setVersion] = useState('');
  const [upload, setUpload] = useState(64);
  const [exec, setExec] = useState(300);

  useEffect(() => {
    if (!cfg.data) return;
    setVersion(d.active_version || '');
    setUpload(MB(d.upload_max_filesize) || 64);
    setExec(Number(d.max_execution_time) || 300);
  }, [cfg.data]); // eslint-disable-line react-hooks/exhaustive-deps

  const cap = Number(d.ram_limit_mb) || 0;
  const accountMem = Number(d.account_memory_mb) || 0;
  const dirty = cfg.data && (version !== d.active_version || upload !== MB(d.upload_max_filesize) || exec !== Number(d.max_execution_time));

  const save = useMutation({
    mutationFn: () => api.post('/api/client/php/config', { version, upload_max_filesize: `${upload}M`, max_execution_time: exec }),
    onSuccess: (r) => { toast.success(r.message || 'Saved'); qc.invalidateQueries({ queryKey: ['client'] }); },
    onError: (e) => toast.error(e.message, { duration: 10000 }),
  });

  return (
    <div className="space-y-6">
      <PageHeader
        title="PHP settings"
        description="The PHP version for your account and the limits your sites run with."
        actions={<Button onClick={() => save.mutate()} disabled={!dirty || save.isPending}>{save.isPending ? <Loader2 className="animate-spin" /> : <Save />}Save changes</Button>}
      />

      {cfg.isLoading ? <Skeleton className="h-96" /> : (
        <div className="grid gap-4 lg:grid-cols-[1fr_20rem]">
          <div className="space-y-4">
            <Card>
              <CardHeader className="pb-2">
                <CardTitle className="flex items-center gap-2 text-base"><Code2 className="h-4 w-4" />PHP version</CardTitle>
                <CardDescription>Used by every site that has not picked its own version, and by the <span className="font-mono">php</span> command over SSH.</CardDescription>
              </CardHeader>
              <CardContent>
                <div className="grid gap-2 sm:grid-cols-3">
                  {(d.available_versions || []).map((v) => (
                    <button
                      type="button"
                      key={v}
                      onClick={() => setVersion(v)}
                      className={cn('flex items-center justify-between rounded-lg border p-3 text-left transition-colors', version === v ? 'border-primary bg-primary/5 ring-1 ring-primary/40' : 'hover:bg-muted/50')}
                    >
                      <span className="font-mono text-lg font-semibold">{v}</span>
                      <span className="flex flex-col items-end gap-1">
                        {v === d.active_version && <Badge variant="success">Current</Badge>}
                        {v === d.server_default && <Badge variant="muted">Server default</Badge>}
                      </span>
                    </button>
                  ))}
                </div>
              </CardContent>
            </Card>

            <Card>
              <CardHeader className="pb-0"><CardTitle className="text-base">Limits</CardTitle></CardHeader>
              <CardContent className="divide-y">
                <Row label="Memory per request" help="memory_limit — set by your plan; a .user.ini or ini_set() cannot raise it.">
                  <div className="flex h-10 items-center justify-between rounded-md border bg-muted/30 px-3 font-mono text-sm">
                    <span>{cap ? (cap >= 1024 ? `${cap / 1024} GB` : `${cap} MB`) : 'No cap'}</span>
                    <Lock className="h-3.5 w-3.5 text-muted-foreground" />
                  </div>
                </Row>
                <Row label="Largest upload" help="upload_max_filesize and post_max_size">
                  <Select value={String(upload)} onValueChange={(v) => setUpload(Number(v))}>
                    <SelectTrigger className="font-mono"><SelectValue /></SelectTrigger>
                    <SelectContent>{[8, 16, 32, 64, 128, 256, 512, 1024].map((m) => <SelectItem key={m} value={String(m)} className="font-mono">{m >= 1024 ? '1 GB' : `${m} MB`}</SelectItem>)}</SelectContent>
                  </Select>
                </Row>
                <Row label="Max execution time" help="max_execution_time — long imports may need more">
                  <Select value={String(exec)} onValueChange={(v) => setExec(Number(v))}>
                    <SelectTrigger className="font-mono"><SelectValue /></SelectTrigger>
                    <SelectContent>{[30, 60, 120, 300, 600, 900].map((s) => <SelectItem key={s} value={String(s)} className="font-mono">{s >= 60 ? `${s / 60} min` : `${s} s`}</SelectItem>)}</SelectContent>
                  </Select>
                </Row>
              </CardContent>
            </Card>
          </div>

          <Card className="h-fit">
            <CardHeader className="pb-2"><CardTitle className="flex items-center gap-2 text-base"><Info className="h-4 w-4" />Good to know</CardTitle></CardHeader>
            <CardContent className="space-y-3 text-sm text-muted-foreground">
              <p>Need a different version for one site only? Pick it on the site's card.</p>
              <Button variant="outline" size="sm" asChild><Link to="/websites"><Globe />Per-site PHP on Domains</Link></Button>
              <p>Limits are written to each site's <span className="font-mono">.user.ini</span>; lines you added yourself are kept. PHP picks up changes within five minutes.</p>
              {d.max_php_children > 0 && <p>Your plan runs up to <span className="font-medium text-foreground">{d.max_php_children}</span> PHP requests at the same time.</p>}
              {accountMem > 0 && <p>All your PHP requests and processes together can use up to <span className="font-medium text-foreground">{accountMem >= 1024 ? `${(accountMem / 1024).toFixed(1)} GB` : `${accountMem} MB`}</span> of RAM{d.cpu_percent ? <> and <span className="font-medium text-foreground">{d.cpu_percent}%</span> CPU</> : null}.</p>}
            </CardContent>
          </Card>
        </div>
      )}
    </div>
  );
}
