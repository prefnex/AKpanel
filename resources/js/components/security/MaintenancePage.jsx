import { useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { toast } from 'sonner';
import {
  ArrowUpCircle, Eraser, HardDrive, Loader2, Play, Power, RefreshCw, RotateCw, ShieldAlert, Square,
} from 'lucide-react';
import { Button } from '@/components/ui/button';
import { Badge } from '@/components/ui/badge';
import { Card } from '@/components/ui/card';
import { Progress } from '@/components/ui/progress';
import { Skeleton } from '@/components/ui/skeleton';
import { Switch } from '@/components/ui/switch';
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs';
import PageHeader from '@/components/app/PageHeader';
import ConfirmDialog from '@/components/app/ConfirmDialog';
import { api } from '@/lib/api';
import AdminTask from './AdminTask';

export default function MaintenancePage() {
  const qc = useQueryClient();
  const [fresh, setFresh] = useState(false);
  const q = useQuery({ queryKey: ['maintenance', fresh], queryFn: () => api.get(`/api/maintenance${fresh ? '?fresh=1' : ''}`).then((r) => r.data) });
  const [taskID, setTaskID] = useState('');
  const [reboot, setReboot] = useState(false);
  const refresh = () => { setFresh(true); qc.invalidateQueries({ queryKey: ['maintenance'] }); qc.invalidateQueries({ queryKey: ['security'] }); };
  const op = useMutation({
    mutationFn: ({ name, body }) => api.post(`/api/maintenance/${name}`, body || {}),
    onSuccess: (r) => { if (r.data?.task_id) setTaskID(r.data.task_id); else toast.success(r.message); qc.invalidateQueries({ queryKey: ['maintenance'] }); },
    onError: (e) => toast.error(e.message, { duration: 12000 }),
  });
  if (q.isLoading) return <Skeleton className="h-96" />;
  const { updates: u, services: svcs, disks } = q.data;
  const busy = op.isPending;

  return (
    <div className="space-y-6">
      <PageHeader
        title="Updates & maintenance"
        description="Install system updates safely (your configuration files are kept, packages the panel pins stay as they are, and the web servers are checked afterwards), watch services and keep the disk clean."
        actions={<Button variant="outline" onClick={() => op.mutate({ name: 'updates', body: { mode: 'refresh' } })} disabled={busy}><RefreshCw />Check for updates</Button>}
      />
      <AdminTask id={taskID} onDone={refresh} />
      {u.reboot_required && (
        <Card className="flex flex-wrap items-center justify-between gap-3 border-warning/40 bg-warning/5 p-4">
          <p className="text-sm"><span className="font-medium">A restart is needed</span> to finish installing {u.reboot_packages?.length ? u.reboot_packages.join(', ') : 'updates'}.</p>
          <Button variant="outline" onClick={() => setReboot(true)}><Power />Restart server</Button>
        </Card>
      )}

      <Tabs defaultValue="updates">
        <TabsList>
          <TabsTrigger value="updates">Updates ({u.total})</TabsTrigger>
          <TabsTrigger value="services">Services</TabsTrigger>
          <TabsTrigger value="disk">Disk</TabsTrigger>
        </TabsList>

        <TabsContent value="updates" className="space-y-4 pt-3">
          <Card className="flex flex-wrap items-center gap-4 p-4">
            <div className="min-w-0 flex-1">
              <p className="font-medium">{u.security ? <span className="text-destructive">{u.security} security update{u.security > 1 ? 's' : ''}</span> : 'No security updates'} · {u.total} in total</p>
              <p className="text-xs text-muted-foreground">Package lists last refreshed {u.list_updated || 'never'}.</p>
            </div>
            <Button onClick={() => op.mutate({ name: 'updates', body: { mode: 'security' } })} disabled={busy || !u.security}><ShieldAlert />Install security updates</Button>
            <Button variant="outline" onClick={() => op.mutate({ name: 'updates', body: { mode: 'all' } })} disabled={busy || !u.total}><ArrowUpCircle />Install all</Button>
          </Card>
          <Card className="flex items-center justify-between gap-3 p-4">
            <span className="text-sm"><span className="font-medium">Install security updates automatically</span><span className="block text-xs text-muted-foreground">Every day, security fixes only (unattended-upgrades). Recommended.</span></span>
            <Switch checked={!!u.auto_security} disabled={busy} onCheckedChange={(v) => op.mutate({ name: 'auto-updates', body: { on: v } })} />
          </Card>
          {u.packages.length > 0 && (
            <Card className="max-h-[28rem] divide-y overflow-y-auto">
              {u.packages.map((p) => (
                <div key={p.name} className="flex items-center gap-3 px-4 py-1.5 text-sm">
                  <span className="w-56 truncate font-mono text-xs">{p.name}</span>
                  <span className="min-w-0 flex-1 truncate font-mono text-[11px] text-muted-foreground">{p.current} → {p.candidate}</span>
                  {p.security && <Badge variant="danger" className="px-1.5 py-0 text-[11px]">Security</Badge>}
                  {p.held && <Badge variant="muted" className="px-1.5 py-0 text-[11px]">Pinned</Badge>}
                </div>
              ))}
            </Card>
          )}
        </TabsContent>

        <TabsContent value="services" className="pt-3">
          <Card className="divide-y">
            {svcs.map((s) => (
              <div key={s.unit} className="flex items-center gap-3 px-4 py-2 text-sm">
                <span className="w-40 font-medium">{s.name}</span>
                <Badge variant={s.active === 'active' ? 'success' : s.active === 'failed' ? 'danger' : 'muted'} className="px-1.5 py-0 text-[11px]">{s.active}</Badge>
                <span className="min-w-0 flex-1 truncate text-xs text-muted-foreground">{s.memory_mb ? `${s.memory_mb} MB` : ''}{s.enabled ? '' : ' · not started at boot'}</span>
                <Button size="icon" variant="ghost" className="h-7 w-7" disabled={busy} onClick={() => op.mutate({ name: 'service', body: { unit: s.unit, action: 'restart' } })} aria-label={`Restart ${s.name}`}><RotateCw className="h-4 w-4" /></Button>
                {s.active === 'active'
                  ? <Button size="icon" variant="ghost" className="h-7 w-7" disabled={busy || s.unit === 'ssh'} onClick={() => op.mutate({ name: 'service', body: { unit: s.unit, action: 'stop' } })} aria-label={`Stop ${s.name}`}><Square className="h-4 w-4" /></Button>
                  : <Button size="icon" variant="ghost" className="h-7 w-7" disabled={busy} onClick={() => op.mutate({ name: 'service', body: { unit: s.unit, action: 'start' } })} aria-label={`Start ${s.name}`}><Play className="h-4 w-4" /></Button>}
              </div>
            ))}
          </Card>
        </TabsContent>

        <TabsContent value="disk" className="space-y-4 pt-3">
          <Card className="space-y-3 p-4">
            {disks.map((d) => (
              <div key={d.mount} className="space-y-1">
                <div className="flex items-center justify-between text-sm"><span className="flex items-center gap-2 font-mono"><HardDrive className="h-4 w-4" />{d.mount}</span><span className="text-muted-foreground">{d.used_gb} of {d.size_gb} GB · {d.percent}%</span></div>
                <Progress value={d.percent} className="h-1.5" />
              </div>
            ))}
          </Card>
          <Card className="flex flex-wrap items-center justify-between gap-3 p-4">
            <span className="text-sm"><span className="font-medium">Free disk space</span><span className="block text-xs text-muted-foreground">Clears the package cache, removes unused packages, trims the system journal to 300 MB and deletes rotated logs older than 30 days.</span></span>
            <Button variant="outline" onClick={() => op.mutate({ name: 'cleanup' })} disabled={busy}>{busy ? <Loader2 className="animate-spin" /> : <Eraser />}Clean up</Button>
          </Card>
          <Card className="flex flex-wrap items-center justify-between gap-3 p-4">
            <span className="text-sm"><span className="font-medium">Restart the server</span><span className="block text-xs text-muted-foreground">Websites, mail and the panel are unavailable for a minute or two.</span></span>
            <Button variant="outline" onClick={() => setReboot(true)}><Power />Restart</Button>
          </Card>
        </TabsContent>
      </Tabs>
      <ConfirmDialog
        open={reboot}
        onOpenChange={setReboot}
        title="Restart the server?"
        description="Every site, mailbox and the panel go offline until it is back (usually one to two minutes)."
        confirmText="reboot"
        actionLabel="Restart"
        onConfirm={() => { op.mutate({ name: 'reboot', body: { confirm: 'reboot' } }); setReboot(false); }}
      />
    </div>
  );
}
