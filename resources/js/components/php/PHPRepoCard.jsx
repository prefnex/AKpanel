import React from 'react';
import { useQuery } from '@tanstack/react-query';
import { AlertTriangle, Clock, Loader2, PackageCheck, PackageX, RefreshCw } from 'lucide-react';
import { Button } from '@/components/ui/button';
import { Badge } from '@/components/ui/badge';
import { Card } from '@/components/ui/card';
import { Skeleton } from '@/components/ui/skeleton';
import { api } from '@/lib/api';
import { usePHPRuntime } from './PHPRuntimeContext';

function ago(iso) {
  if (!iso || iso.startsWith('0001')) return 'never';
  const s = Math.max(0, (Date.now() - new Date(iso).getTime()) / 1000);
  if (s < 90) return 'just now';
  if (s < 5400) return `${Math.round(s / 60)} min ago`;
  if (s < 129600) return `${Math.round(s / 3600)} h ago`;
  return `${Math.round(s / 86400)} days ago`;
}

export function usePHPRepo() {
  return useQuery({
    queryKey: ['php', 'repo'],
    queryFn: () => api.get('/api/php/repo').then((r) => r.data),
    staleTime: 30_000,
  });
}

// PHPRepoCard: where PHP packages come from on this server, what the release can get,
// and a button that re-checks / repairs the repository (live log in the task dialog).
export default function PHPRepoCard() {
  const repo = usePHPRepo();
  const { startRepoCheck, task } = usePHPRuntime();
  const checking = task?.status === 'running' && task?.title === 'PHP repository check';

  if (repo.isLoading) return <Skeleton className="h-28" />;
  if (repo.isError || !repo.data) return null;
  const r = repo.data;
  const sury = r.source === 'sury';
  const pending = r.pending || [];

  return (
    <Card className={`p-4 ${sury ? '' : 'border-warning/50'}`}>
      <div className="flex flex-col gap-4 sm:flex-row sm:items-start sm:justify-between">
        <div className="flex min-w-0 gap-3">
          <div className={`mt-0.5 flex h-9 w-9 shrink-0 items-center justify-center rounded-lg ${sury ? 'bg-success/10 text-success' : 'bg-warning/10 text-warning'}`}>
            {sury ? <PackageCheck className="h-5 w-5" /> : <PackageX className="h-5 w-5" />}
          </div>
          <div className="min-w-0 space-y-1">
            <div className="flex flex-wrap items-center gap-2">
              <span className="text-sm font-semibold">Package source</span>
              <Badge variant={sury ? 'success' : 'warning'}>{sury ? 'packages.sury.org' : 'Distro only'}</Badge>
              {r.migrated && <Badge variant="info">Moved off the old PPA</Badge>}
            </div>
            <p className="text-xs text-muted-foreground">
              {r.os?.name || 'Unknown OS'}
              {r.os?.codename && <span className="font-mono"> · {r.os.codename}</span>}
              {r.arch && <span className="font-mono"> · {r.arch}</span>}
              {r.distro_version && <> · distro PHP <span className="font-mono">{r.distro_version}</span></>}
            </p>
            <p className="text-sm">{r.message}</p>
            {sury && r.repo_versions?.length > 0 && (
              <div className="flex flex-wrap items-center gap-1 pt-1">
                <span className="mr-1 text-xs text-muted-foreground">Published for this release:</span>
                {r.repo_versions.map((v) => (
                  <Badge key={v} variant={(r.installable || []).includes(v) ? 'muted' : 'outline'} className="font-mono text-[11px]">{v}</Badge>
                ))}
              </div>
            )}
            {pending.length > 0 && (
              <p className="flex items-center gap-1.5 pt-1 text-xs text-warning">
                <Clock className="h-3.5 w-3.5" />
                Waiting to install PHP {pending.join(', ')} — the repository mirror was syncing during setup. The panel retries every 10 minutes.
              </p>
            )}
            {!sury && (
              <p className="flex items-center gap-1.5 pt-1 text-xs text-muted-foreground">
                <AlertTriangle className="h-3.5 w-3.5" />
                Multiple PHP versions need Ubuntu 22.04 / 24.04 / 26.04 LTS or Debian 12 / 13.
              </p>
            )}
          </div>
        </div>
        <div className="flex shrink-0 flex-col items-start gap-1 sm:items-end">
          <Button variant="outline" size="sm" onClick={startRepoCheck} disabled={checking}>
            {checking ? <Loader2 className="animate-spin" /> : <RefreshCw />}Re-check repository
          </Button>
          <span className="text-[11px] text-muted-foreground">Checked {ago(r.checked_at)} · daily automatically</span>
        </div>
      </div>
    </Card>
  );
}
