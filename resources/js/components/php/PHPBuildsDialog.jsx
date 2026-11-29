import { useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { toast } from 'sonner';
import { Hammer, Loader2, Lock, LockOpen, Package, Play, RotateCcw, Search, Trash2 } from 'lucide-react';
import { Button } from '@/components/ui/button';
import { Badge } from '@/components/ui/badge';
import { Input } from '@/components/ui/input';
import { Skeleton } from '@/components/ui/skeleton';
import {
  Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle,
} from '@/components/ui/dialog';
import { api } from '@/lib/api';
import { cn } from '@/lib/utils';
import { usePHPRuntime } from './PHPRuntimeContext';

/** usePHPBranches: exact releases, holds and builds of every installed branch. */
export function usePHPBranches() {
  return useQuery({
    queryKey: ['php', 'branches'],
    queryFn: () => api.get('/api/php/branches').then((r) => r.data || []),
    staleTime: 15_000,
  });
}

/**
 * PHPBuildsDialog: pick the exact release a branch runs. The packaged release can be held
 * (no updates), or any php.net release of the branch can be compiled and switched to —
 * sites, pools and extensions stay as they are.
 */
export default function PHPBuildsDialog({ version, onClose }) {
  const qc = useQueryClient();
  const { startTask } = usePHPRuntime();
  const [filter, setFilter] = useState('');
  const branches = usePHPBranches();
  const b = (branches.data || []).find((x) => x.version === version);
  const releases = useQuery({
    queryKey: ['php', 'releases', version],
    queryFn: () => api.get(`/api/php/releases?version=${version}`).then((r) => r.data || []),
    enabled: !!version,
    staleTime: 600_000,
  });
  const refresh = () => qc.invalidateQueries({ queryKey: ['php'] });
  const act = useMutation({
    mutationFn: ({ url, body }) => api.post(url, body),
    onSuccess: (r) => { toast.success(r.message); refresh(); },
    onError: (e) => toast.error(e.message, { duration: 12000 }),
  });

  const packaged = b?.fpm_package_version || b?.cli_package_version || '';
  const list = (releases.data || []).filter((r) => !filter || r.version.includes(filter));

  return (
    <Dialog open={!!version} onOpenChange={(o) => !o && onClose()}>
      <DialogContent className="max-h-[90vh] overflow-y-auto sm:max-w-2xl">
        <DialogHeader>
          <DialogTitle>PHP {version} — exact version</DialogTitle>
          <DialogDescription>
            Hold the packaged release so updates never change it, or build any {version}.x release from php.net and run it instead. Websites, pools, php.ini and extensions keep working either way.
          </DialogDescription>
        </DialogHeader>

        {branches.isLoading || !b ? <Skeleton className="h-40" /> : (
          <div className="space-y-5">
            <div className="grid gap-3 sm:grid-cols-2">
              <div className="rounded-lg border p-3">
                <p className="text-xs text-muted-foreground">Running now</p>
                <p className="mt-1 font-mono text-2xl font-semibold">{b.running_version || b.cli_running_version || '—'}</p>
                <div className="mt-2 flex flex-wrap gap-1.5">
                  {b.active_build ? <Badge variant="info"><Hammer className="h-3 w-3" />Source build</Badge> : <Badge variant="muted"><Package className="h-3 w-3" />Packaged</Badge>}
                  {b.held && <Badge variant="warning"><Lock className="h-3 w-3" />Held</Badge>}
                  {b.fpm_installed ? <Badge variant="success">FPM</Badge> : <Badge variant="muted">CLI only</Badge>}
                </div>
              </div>
              <div className="rounded-lg border p-3">
                <p className="text-xs text-muted-foreground">Packaged release</p>
                <p className="mt-1 truncate font-mono text-sm" title={packaged}>{packaged || '—'}</p>
                <p className="mt-1 text-xs text-muted-foreground">
                  {b.update_available ? <>Update to <span className="font-mono text-foreground">{b.candidate}</span> available{b.held ? ' (held back)' : ''}</> : 'Up to date with the repository'}
                </p>
                <div className="mt-2 flex flex-wrap gap-2">
                  {b.active_build ? (
                    <Button size="sm" variant="outline" disabled={act.isPending} onClick={() => act.mutate({ url: '/api/php/build/activate', body: { version } })}><RotateCcw />Back to packaged</Button>
                  ) : b.held ? (
                    <Button size="sm" variant="outline" disabled={act.isPending} onClick={() => act.mutate({ url: '/api/php/hold', body: { version, hold: false } })}><LockOpen />Allow updates</Button>
                  ) : (
                    <Button size="sm" variant="outline" disabled={act.isPending} onClick={() => act.mutate({ url: '/api/php/hold', body: { version, hold: true } })}><Lock />Hold this release</Button>
                  )}
                </div>
              </div>
            </div>

            <div className="space-y-2">
              <div className="flex items-center justify-between gap-3">
                <p className="text-sm font-medium">Releases on php.net</p>
                <div className="relative w-40">
                  <Search className="pointer-events-none absolute left-2 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-muted-foreground" />
                  <Input value={filter} onChange={(e) => setFilter(e.target.value)} placeholder={`${version}.`} className="h-8 pl-7 font-mono text-xs" />
                </div>
              </div>
              {releases.isLoading ? <Skeleton className="h-48" /> : releases.isError ? (
                <p className="rounded-md border p-3 text-sm text-destructive">{releases.error.message}</p>
              ) : (
                <div className="max-h-80 divide-y overflow-y-auto rounded-md border">
                  {list.map((r) => (
                    <div key={r.version} className={cn('flex items-center gap-3 px-3 py-2', r.active && 'bg-primary/5')}>
                      <span className="w-20 font-mono text-sm font-medium">{r.version}</span>
                      <span className="flex-1 text-xs text-muted-foreground">{r.date}</span>
                      {r.active && <Badge variant="info">Running</Badge>}
                      {r.built && !r.active && <Badge variant="muted">Built</Badge>}
                      {!r.built && (
                        <Button size="sm" variant="ghost" onClick={() => startTask('/api/php/build', { full: r.version })} title="Compile from the php.net source (several minutes)">
                          <Hammer />Build
                        </Button>
                      )}
                      {r.built && !r.active && (
                        <>
                          <Button size="sm" variant="outline" disabled={act.isPending} onClick={() => act.mutate({ url: '/api/php/build/activate', body: { full: r.version } })}>
                            {act.isPending ? <Loader2 className="animate-spin" /> : <Play />}Use
                          </Button>
                          <Button size="icon" variant="ghost" className="h-8 w-8 text-muted-foreground hover:text-destructive" disabled={act.isPending} onClick={() => act.mutate({ url: '/api/php/build/remove', body: { full: r.version } })} aria-label={`Remove build ${r.version}`}>
                            <Trash2 className="h-4 w-4" />
                          </Button>
                        </>
                      )}
                    </div>
                  ))}
                  {!list.length && <p className="p-4 text-center text-sm text-muted-foreground">No releases match.</p>}
                </div>
              )}
              <p className="text-xs text-muted-foreground">
                A build compiles PHP and every extension this server has enabled (mysqli, gd, intl…) from the same php.net source and uses PHP {version}'s php.ini; extensions PHP itself does not ship (redis, imagick…) are taken from the packages and must load cleanly, or the build is refused. Switching restarts PHP {version} for every site on it; if it does not come back, the previous release is put back.
              </p>
            </div>

            {b.fpm_installed && (
              <div className="flex flex-wrap items-center justify-between gap-3 rounded-lg border border-dashed p-3">
                <p className="text-xs text-muted-foreground">Only need PHP {version} for cron jobs and Composer? Remove FPM and keep the CLI.</p>
                <Button size="sm" variant="ghost" className="text-destructive hover:text-destructive" onClick={() => { onClose(); startTask('/api/php/uninstall/fpm', { version }); }}>
                  <Trash2 />Remove FPM, keep CLI
                </Button>
              </div>
            )}
          </div>
        )}
      </DialogContent>
    </Dialog>
  );
}
