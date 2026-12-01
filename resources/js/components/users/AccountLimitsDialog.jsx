import { useEffect, useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { toast } from 'sonner';
import { Cpu, Gauge, HardDrive, Loader2, RefreshCw, Save } from 'lucide-react';
import { Button } from '@/components/ui/button';
import { Badge } from '@/components/ui/badge';
import { Input } from '@/components/ui/input';
import { Skeleton } from '@/components/ui/skeleton';
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select';
import {
  Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle,
} from '@/components/ui/dialog';
import { api } from '@/lib/api';
import { cn } from '@/lib/utils';

// Every limit an account has. `unlimited: false` means the limit cannot be switched off.
const GROUPS = [
  {
    title: 'Resources (enforced by the kernel)',
    icon: Cpu,
    rows: [
      { key: 'memory_mb', label: 'RAM for the whole account', unit: 'MB', hint: 'All PHP workers and processes together. Over it, the kernel stops them — whatever php.ini says.' },
      { key: 'cpu_percent', label: 'CPU', unit: '%', hint: '100 = one full core, 200 = two cores.' },
      { key: 'io_mbps', label: 'Disk I/O', unit: 'MB/s', hint: 'Read and write speed, each.' },
      { key: 'max_processes', label: 'Processes', unit: '', hint: 'Processes and threads at the same time.' },
      { key: 'open_files', label: 'Open files', unit: '', hint: 'Per process (ulimit nofile).' },
      { key: 'php_memory_mb', label: 'PHP memory per request', unit: 'MB', hint: 'memory_limit; never above the account RAM.' },
      { key: 'max_php_children', label: 'PHP workers', unit: '', hint: 'Requests served at the same time.', unlimited: false },
    ],
  },
  {
    title: 'Storage and traffic',
    icon: HardDrive,
    rows: [
      { key: 'disk_quota_mb', label: 'Disk space', unit: 'MB', hint: 'Files, mail and databases. Over it, the account is suspended until it is back under.' },
      { key: 'inodes', label: 'Files (inodes)', unit: '', hint: 'Number of files and folders.' },
      { key: 'bandwidth_mb', label: 'Monthly bandwidth', unit: 'MB', hint: 'Web traffic this month.' },
    ],
  },
  {
    title: 'Counts',
    icon: Gauge,
    rows: [
      { key: 'max_domains', label: 'Domains', unit: '' },
      { key: 'max_databases', label: 'Databases', unit: '' },
      { key: 'max_emails', label: 'Mailboxes', unit: '' },
      { key: 'max_ftp', label: 'FTP accounts', unit: '' },
      { key: 'mail_per_hour', label: 'Outgoing mail per hour', unit: 'recipients', hint: 'Over SMTP and PHP mail(). Past it, mail waits for the next hour; see Email → Outgoing mail.' },
    ],
  },
];

const fmt = (v, unit) => {
  if (!v) return 'Unlimited';
  if (unit === 'MB' && v >= 1024) return `${(v / 1024).toFixed(v % 1024 ? 1 : 0)} GB`;
  return `${v.toLocaleString()}${unit ? ` ${unit}` : ''}`;
};

const modeOf = (v) => (v > 0 ? 'custom' : v < 0 ? 'unlimited' : 'package');

function LimitRow({ row, pkgValue, effective, value, onChange }) {
  const mode = modeOf(value);
  return (
    <div className="grid grid-cols-1 gap-2 py-3 sm:grid-cols-[minmax(0,1fr)_12rem_9rem_6rem] sm:items-center sm:gap-3">
      <div className="min-w-0">
        <p className="text-sm font-medium">{row.label}</p>
        {row.hint && <p className="text-xs text-muted-foreground">{row.hint}</p>}
      </div>
      <Select
        value={mode}
        onValueChange={(m) => onChange(m === 'package' ? 0 : m === 'unlimited' ? -1 : (value > 0 ? value : (pkgValue || 1)))}
      >
        <SelectTrigger className="h-9"><SelectValue /></SelectTrigger>
        <SelectContent>
          <SelectItem value="package">Package ({fmt(pkgValue, row.unit)})</SelectItem>
          <SelectItem value="custom">Custom</SelectItem>
          {row.unlimited !== false && <SelectItem value="unlimited">Unlimited</SelectItem>}
        </SelectContent>
      </Select>
      {mode === 'custom' ? (
        <div className="flex items-center gap-2">
          <Input type="number" min={1} value={value} onChange={(e) => onChange(Math.max(1, parseInt(e.target.value, 10) || 1))} className="h-9 font-mono" />
          {row.unit && <span className="shrink-0 text-xs text-muted-foreground">{row.unit}</span>}
        </div>
      ) : <span className="hidden sm:block" />}
      <span className={cn('text-xs sm:text-right', mode === 'package' ? 'text-muted-foreground' : 'font-medium')}>
        {fmt(effective, row.unit)}
      </span>
    </div>
  );
}

/**
 * AccountLimitsDialog: every limit of one account. Each limit follows the package unless
 * overridden (Custom) or switched off (Unlimited); the package always wins otherwise.
 */
export default function AccountLimitsDialog({ user, open, onOpenChange, onSaved }) {
  const qc = useQueryClient();
  const username = user?.username;
  const q = useQuery({
    queryKey: ['users', 'limits', username],
    queryFn: () => api.get(`/api/users/limits?username=${encodeURIComponent(username)}`),
    enabled: open && !!username,
  });
  const [overrides, setOverrides] = useState({});
  useEffect(() => { if (q.data?.overrides) setOverrides(q.data.overrides); }, [q.data]);

  const save = useMutation({
    mutationFn: () => api.post('/api/users/update', { username, package_id: user?.package_id, overrides }),
    onSuccess: () => {
      toast.success(`Limits applied to ${username}`);
      qc.invalidateQueries({ queryKey: ['users'] });
      onSaved?.();
      onOpenChange(false);
    },
    onError: (e) => toast.error(e.message, { duration: 10000 }),
  });
  const recheck = useMutation({
    mutationFn: () => api.post('/api/users/recheck', { username }),
    onSuccess: () => { toast.success('Usage measured'); q.refetch(); onSaved?.(); },
    onError: (e) => toast.error(e.message),
  });

  const d = q.data || {};
  const usage = d.usage || {};
  const res = usage.resources || {};
  const st = d.status_info || {};
  // Preview what will be in force with the edited overrides.
  const preview = (key) => {
    const o = overrides[key] || 0;
    if (o > 0) return o;
    if (o < 0) return 0;
    return d.package?.[key] || 0;
  };

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="max-h-[90vh] overflow-y-auto sm:max-w-3xl">
        <DialogHeader>
          <DialogTitle className="flex items-center gap-2">Limits for <span className="font-mono">{username}</span></DialogTitle>
          <DialogDescription>
            Package <span className="font-medium text-foreground">{user?.package_name || user?.package_id}</span> sets every limit. Override one here only when this account needs something different — changes to the package keep reaching every other limit.
          </DialogDescription>
        </DialogHeader>

        {q.isLoading ? <Skeleton className="h-96" /> : (
          <div className="space-y-5">
            <div className="grid gap-2 rounded-lg border bg-muted/20 p-3 text-xs sm:grid-cols-4">
              <div><p className="text-muted-foreground">Disk used</p><p className="font-medium">{fmt(usage.disk_mb || 0, 'MB').replace('Unlimited', '0 MB')}</p></div>
              <div><p className="text-muted-foreground">RAM in use</p><p className="font-medium">{res.memory_mb || 0} MB{res.oom_kills ? <span className="text-destructive"> · {res.oom_kills} OOM kills</span> : null}</p></div>
              <div><p className="text-muted-foreground">Bandwidth this month</p><p className="font-medium">{usage.bandwidth_mb || 0} MB</p></div>
              <div className="flex items-start justify-between gap-2">
                <div>
                  <p className="text-muted-foreground">Status</p>
                  {st.status === 'suspended'
                    ? <Badge variant="destructive" title={st.reason}>{st.kind === 'admin' || !st.kind ? 'Suspended' : `Over ${st.kind}`}</Badge>
                    : <Badge variant="success">Active</Badge>}
                </div>
                <Button size="icon" variant="ghost" className="h-7 w-7" onClick={() => recheck.mutate()} disabled={recheck.isPending} title="Measure usage now">
                  {recheck.isPending ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <RefreshCw className="h-3.5 w-3.5" />}
                </Button>
              </div>
            </div>

            {GROUPS.map((g) => (
              <div key={g.title}>
                <div className="flex items-center justify-between border-b pb-2">
                  <p className="flex items-center gap-2 text-sm font-semibold"><g.icon className="h-4 w-4 text-muted-foreground" />{g.title}</p>
                  <span className="hidden text-[11px] uppercase tracking-wide text-muted-foreground sm:block">In force</span>
                </div>
                <div className="divide-y">
                  {g.rows.map((row) => (
                    <LimitRow
                      key={row.key}
                      row={row}
                      pkgValue={d.package?.[row.key] || 0}
                      effective={preview(row.key)}
                      value={overrides[row.key] || 0}
                      onChange={(v) => setOverrides((o) => ({ ...o, [row.key]: v }))}
                    />
                  ))}
                </div>
              </div>
            ))}
          </div>
        )}

        <DialogFooter className="gap-2 sm:justify-between">
          <Button variant="ghost" onClick={() => setOverrides(Object.fromEntries(Object.keys(overrides).map((k) => [k, 0])))}>Follow the package for everything</Button>
          <div className="flex gap-2">
            <Button variant="outline" onClick={() => onOpenChange(false)}>Cancel</Button>
            <Button onClick={() => save.mutate()} disabled={save.isPending || q.isLoading}>{save.isPending ? <Loader2 className="animate-spin" /> : <Save />}Apply limits</Button>
          </div>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
