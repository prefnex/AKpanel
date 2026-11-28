import { useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { toast } from 'sonner';
import { ArchiveRestore, CalendarClock, Lock, MoreHorizontal, Pencil, Play, Plus, Trash2, Zap } from 'lucide-react';
import { Button } from '@/components/ui/button';
import { Badge } from '@/components/ui/badge';
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from '@/components/ui/card';
import { Skeleton } from '@/components/ui/skeleton';
import { Switch } from '@/components/ui/switch';
import {
  DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuSeparator, DropdownMenuTrigger,
} from '@/components/ui/dropdown-menu';
import PageHeader from '@/components/app/PageHeader';
import EmptyState from '@/components/app/EmptyState';
import ConfirmDialog from '@/components/app/ConfirmDialog';
import { api } from '@/lib/api';
import {
  ArchiveList, BackupJobDialog, ContentsBadges, RestoreDialog, RunDialog, RunList, RunStatusBadge,
  describeSchedule, formatWhen, useRunAction,
} from '@/components/backups/BackupShared';

export default function ClientBackupsPage({ stats }) {
  const qc = useQueryClient();
  const [editing, setEditing] = useState(null);
  const [restoring, setRestoring] = useState(null);
  const [confirm, setConfirm] = useState(null);
  const run = useRunAction();

  const q = useQuery({ queryKey: ['client', 'backups'], queryFn: () => api.get('/api/client/backups'), refetchInterval: 15000 });
  const d = q.data || {};
  const perm = d.permissions || {};
  const jobs = d.jobs || [];
  const refresh = () => qc.invalidateQueries({ queryKey: ['client', 'backups'] });
  const save = useMutation({
    mutationFn: (job) => api.post('/api/client/backups/jobs', job),
    onSuccess: (r) => { toast.success(r.message); setEditing(null); refresh(); },
    onError: (e) => toast.error(e.message),
  });
  const toggle = useMutation({
    mutationFn: (job) => api.post('/api/client/backups/jobs', { ...job, enabled: !job.enabled }),
    onSuccess: refresh,
    onError: (e) => toast.error(e.message),
  });

  if (q.isLoading) return <div className="space-y-4"><Skeleton className="h-16" /><Skeleton className="h-64" /></div>;

  if (!perm.access) {
    return (
      <div className="space-y-6">
        <PageHeader title="Backups" description="Copies of your files, databases and mail." />
        <EmptyState icon={Lock} title="Backups are not part of your plan" description="Your host keeps server backups, but your plan does not include downloading or restoring them yourself. Contact your host to upgrade." />
      </div>
    );
  }

  const canOwn = perm.self_jobs;
  return (
    <div className="space-y-6">
      <PageHeader
        title="Backups"
        description="Each backup is one archive with everything you choose — files, databases, mail and settings. Download it any time or restore just the part you need."
        actions={canOwn && (
          <>
            <Button variant="outline" onClick={() => run.start(api.post('/api/client/backups/generate', {}), 'Backup started')}><Zap />Back up now</Button>
            <Button onClick={() => setEditing('new')} disabled={jobs.length >= perm.max_jobs}><Plus />Schedule a backup</Button>
          </>
        )}
      />

      {canOwn && (
        <Card>
          <CardHeader className="pb-3">
            <CardTitle className="text-base">Your backup schedules</CardTitle>
            <CardDescription>{jobs.length} of {perm.max_jobs} used · keeps up to {perm.max_keep} copies each{perm.hourly ? ' · hourly allowed' : ''}</CardDescription>
          </CardHeader>
          <CardContent>
            {!jobs.length ? (
              <EmptyState icon={CalendarClock} title="No schedules yet" description="For example: files and databases every night, kept for a week." action={<Button size="sm" onClick={() => setEditing('new')}><Plus />Schedule a backup</Button>} />
            ) : (
              <div className="divide-y rounded-lg border">
                {jobs.map((j) => (
                  <div key={j.id} className="flex flex-col gap-3 p-3 sm:flex-row sm:items-center">
                    <div className="min-w-0 flex-1 space-y-1">
                      <div className="flex flex-wrap items-center gap-2">
                        <span className="text-sm font-medium">{j.name}</span>
                        {!j.enabled && <Badge variant="muted">Paused</Badge>}
                        {j.last_status && j.last_status !== 'queued' && <RunStatusBadge status={j.last_status} />}
                      </div>
                      <ContentsBadges contents={j.contents} />
                      <p className="text-xs text-muted-foreground">
                        {describeSchedule(j.schedule)} · keeps {j.retention}{j.next_run_at ? ` · next ${formatWhen(j.next_run_at)}` : ''}{j.last_run_at ? ` · last ${formatWhen(j.last_run_at)}` : ''}
                      </p>
                    </div>
                    <div className="flex items-center gap-2">
                      <Switch checked={j.enabled} onCheckedChange={() => toggle.mutate(j)} aria-label="Enabled" />
                      <Button size="sm" variant="outline" onClick={() => run.start(api.post('/api/client/backups/jobs/run', { id: j.id }), 'Backup started')}><Play />Run</Button>
                      <DropdownMenu>
                        <DropdownMenuTrigger asChild><Button variant="ghost" size="icon" className="h-8 w-8" aria-label="More"><MoreHorizontal className="h-4 w-4" /></Button></DropdownMenuTrigger>
                        <DropdownMenuContent align="end">
                          <DropdownMenuItem onSelect={() => setEditing(j)}><Pencil />Edit</DropdownMenuItem>
                          <DropdownMenuSeparator />
                          <DropdownMenuItem className="text-destructive focus:text-destructive" onSelect={() => setConfirm({ kind: 'job', item: j })}><Trash2 />Delete</DropdownMenuItem>
                        </DropdownMenuContent>
                      </DropdownMenu>
                    </div>
                  </div>
                ))}
              </div>
            )}
          </CardContent>
        </Card>
      )}

      <div className="grid gap-4 xl:grid-cols-[1fr_22rem]">
        <Card>
          <CardHeader className="pb-3">
            <CardTitle className="flex items-center gap-2 text-base"><ArchiveRestore className="h-4 w-4" />Available backups</CardTitle>
            <CardDescription>Made by your schedules and by your host. Restoring only touches what you select.</CardDescription>
          </CardHeader>
          <CardContent>
            <ArchiveList
              archives={d.archives || []}
              destinations={d.destination_labels || d.destinations || []}
              downloadUrl={(a) => `/api/client/backups/download?id=${a.id}`}
              onRestore={setRestoring}
              onDelete={(a) => setConfirm({ kind: 'archive', item: a })}
              canDelete={(a) => a.owner === stats?.username || jobs.some((j) => j.id === a.job_id)}
            />
          </CardContent>
        </Card>
        <Card className="h-fit">
          <CardHeader className="pb-3"><CardTitle className="text-base">Recent activity</CardTitle></CardHeader>
          <CardContent><RunList runs={d.runs || []} onOpen={run.setRunId} empty="No backups or restores yet." /></CardContent>
        </Card>
      </div>

      <BackupJobDialog
        open={!!editing}
        job={editing && editing !== 'new' ? editing : null}
        onOpenChange={(o) => !o && setEditing(null)}
        onSave={(job) => save.mutate(job)}
        saving={save.isPending}
        mode="client"
        permissions={perm}
        destinations={d.destinations || []}
        databases={d.databases || []}
      />
      <RestoreDialog
        archive={restoring}
        onOpenChange={(o) => !o && setRestoring(null)}
        onRestore={(req) => { setRestoring(null); run.start(api.post('/api/client/backups/restore', req), 'Restore started'); }}
      />
      <RunDialog runId={run.runId} endpoint="/api/client/backups/run" onClose={() => run.setRunId(null)} onDone={refresh} />
      <ConfirmDialog
        open={!!confirm}
        onOpenChange={(v) => !v && setConfirm(null)}
        title={confirm?.kind === 'job' ? `Delete "${confirm.item.name}"?` : 'Delete this backup?'}
        description={confirm?.kind === 'job' ? 'The schedule stops. Backups it already made are kept.' : 'Every stored copy of this backup is deleted.'}
        actionLabel="Delete"
        onConfirm={async () => {
          const { kind, item } = confirm;
          try {
            const r = await api.post(kind === 'job' ? '/api/client/backups/jobs/delete' : '/api/client/backups/archives/delete', { id: item.id });
            toast.success(r.message); refresh();
          } catch (e) { toast.error(e.message); }
          setConfirm(null);
        }}
      />
    </div>
  );
}
