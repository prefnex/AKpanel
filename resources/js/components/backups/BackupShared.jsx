import { useEffect, useMemo, useState } from 'react';
import { useQuery } from '@tanstack/react-query';
import { toast } from 'sonner';
import {
  AlertCircle, Archive, CheckCircle2, Database, Download, FileArchive, FolderOpen, HardDrive, Loader2, Mail,
  RotateCcw, Server, Settings2, Terminal, Trash2,
} from 'lucide-react';
import { Button } from '@/components/ui/button';
import { Badge } from '@/components/ui/badge';
import { Input } from '@/components/ui/input';
import { Label } from '@/components/ui/label';
import { Switch } from '@/components/ui/switch';
import { Checkbox } from '@/components/ui/checkbox';
import { Textarea } from '@/components/ui/textarea';
import { Progress } from '@/components/ui/progress';
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select';
import {
  Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle,
} from '@/components/ui/dialog';
import { Tooltip, TooltipContent, TooltipTrigger } from '@/components/ui/tooltip';
import SegmentedControl from '@/components/app/SegmentedControl';
import LogViewer from '@/components/app/LogViewer';
import EmptyState from '@/components/app/EmptyState';
import { api } from '@/lib/api';
import { cn } from '@/lib/utils';

// ── formatting ───────────────────────────────────────────────────────────────

export function humanBytes(n) {
  if (!n) return '0 B';
  const u = ['B', 'KB', 'MB', 'GB', 'TB'];
  let i = 0;
  let v = n;
  while (v >= 1024 && i < u.length - 1) { v /= 1024; i += 1; }
  return `${v.toFixed(v >= 10 || i === 0 ? 0 : 1)} ${u[i]}`;
}

export function formatWhen(iso) {
  if (!iso) return '—';
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return '—';
  const diff = (Date.now() - d.getTime()) / 1000;
  const abs = Math.abs(diff);
  const fmt = (n, unit) => `${Math.round(n)} ${unit}${Math.round(n) === 1 ? '' : 's'}`;
  let rel;
  if (abs < 60) rel = 'just now';
  else if (abs < 3600) rel = fmt(abs / 60, 'minute');
  else if (abs < 86400) rel = fmt(abs / 3600, 'hour');
  else rel = fmt(abs / 86400, 'day');
  if (rel === 'just now') return rel;
  return diff >= 0 ? `${rel} ago` : `in ${rel}`;
}

export function formatDate(iso) {
  if (!iso) return '—';
  const d = new Date(iso);
  return Number.isNaN(d.getTime()) ? '—' : d.toLocaleString(undefined, { dateStyle: 'medium', timeStyle: 'short' });
}

const WEEKDAYS = ['Sunday', 'Monday', 'Tuesday', 'Wednesday', 'Thursday', 'Friday', 'Saturday'];
const pad = (n) => String(n ?? 0).padStart(2, '0');

export function describeSchedule(s) {
  if (!s || s.frequency === 'manual') return 'Manual only';
  const t = `${pad(s.hour)}:${pad(s.minute)}`;
  switch (s.frequency) {
    case 'hourly': return s.every_hours > 1 ? `Every ${s.every_hours} hours at :${pad(s.minute)}` : `Hourly at :${pad(s.minute)}`;
    case 'daily': return `Daily at ${t}`;
    case 'weekly': return `${WEEKDAYS[s.weekday || 0]}s at ${t}`;
    case 'monthly': return `Monthly on day ${s.month_day || 1} at ${t}`;
    default: return s.frequency;
  }
}

export function ContentsBadges({ contents, className }) {
  const c = contents || {};
  const items = [
    c.files && { icon: FolderOpen, label: c.include_paths?.length ? `Files (${c.include_paths.length} path${c.include_paths.length > 1 ? 's' : ''})` : 'Files' },
    c.databases && { icon: Database, label: c.database_names?.length ? `${c.database_names.length} database${c.database_names.length > 1 ? 's' : ''}` : 'Databases' },
    c.email && { icon: Mail, label: 'Email' },
    c.config && { icon: Settings2, label: 'Config' },
  ].filter(Boolean);
  if (!items.length) return <span className="text-xs text-muted-foreground">Panel configuration</span>;
  return (
    <div className={cn('flex flex-wrap gap-1', className)}>
      {items.map(({ icon: Icon, label }) => (
        <Badge key={label} variant="muted" className="gap-1 px-1.5 py-0 text-[11px] font-normal"><Icon className="h-3 w-3" />{label}</Badge>
      ))}
    </div>
  );
}

export const RUN_STATUS = {
  success: ['success', 'Succeeded'],
  partial: ['warning', 'Partly stored'],
  failed: ['danger', 'Failed'],
  running: ['info', 'Running'],
  queued: ['muted', 'Queued'],
};

export function RunStatusBadge({ status }) {
  const [variant, label] = RUN_STATUS[status] || ['muted', status || '—'];
  return (
    <Badge variant={variant} className="gap-1">
      {status === 'running' && <Loader2 className="h-3 w-3 animate-spin" />}
      {label}
    </Badge>
  );
}

export const DEST_ICON = { local: HardDrive, s3: Archive, sftp: Server };

// ── live run log ─────────────────────────────────────────────────────────────

// RunDialog follows one backup/restore run until it finishes.
export function RunDialog({ runId, endpoint, onClose, onDone }) {
  const q = useQuery({
    queryKey: ['backup-run', runId],
    queryFn: () => api.poll(`${endpoint}?id=${runId}`).then((r) => r.data),
    enabled: !!runId,
    refetchInterval: (query) => {
      const st = query.state.data?.status;
      return st === 'running' || st === 'queued' || !st ? 1500 : false;
    },
  });
  const run = q.data;
  const finished = run && !['running', 'queued'].includes(run.status);
  useEffect(() => { if (finished) onDone?.(run); }, [finished]); // eslint-disable-line react-hooks/exhaustive-deps

  return (
    <Dialog open={!!runId} onOpenChange={(o) => !o && onClose()}>
      <DialogContent className="sm:max-w-2xl">
        <DialogHeader>
          <DialogTitle className="flex items-center gap-2"><Terminal className="h-4 w-4" />{run?.job_name || 'Backup'}</DialogTitle>
          <DialogDescription>
            {finished ? `Finished ${formatWhen(run.finished_at)}.` : 'Running in the background — you can close this window, the job keeps going.'}
          </DialogDescription>
        </DialogHeader>
        <div className="space-y-2">
          <div className="flex items-center justify-between text-xs">
            <span className="flex items-center gap-2">
              {run ? <RunStatusBadge status={run.status} /> : <Loader2 className="h-3.5 w-3.5 animate-spin" />}
              {run?.current && !finished && <span className="text-muted-foreground">Working on <span className="font-mono">{run.current}</span></span>}
            </span>
            {run?.size_bytes > 0 && <span className="tabular text-muted-foreground">{humanBytes(run.size_bytes)}</span>}
          </div>
          <Progress value={finished ? 100 : run?.progress || 3} className="h-1.5" />
        </div>
        <LogViewer text={(run?.log || []).join('\n')} className="max-h-96 min-h-48" />
        <DialogFooter><Button onClick={onClose}>{finished ? 'Close' : 'Hide'}</Button></DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

// ── job editor ───────────────────────────────────────────────────────────────

const EMPTY_JOB = {
  name: '',
  kind: 'accounts',
  all_accounts: true,
  accounts: [],
  enabled: true,
  retention: 7,
  compression: 'fast',
  destinations: ['local'],
  schedule: { frequency: 'daily', hour: 3, minute: 0, weekday: 0, month_day: 1, every_hours: 6 },
  contents: { files: true, databases: true, email: true, config: true, skip_caches: true, include_paths: [], exclude_patterns: [], database_names: [] },
};

function linesToList(text) {
  return String(text || '').split('\n').map((s) => s.trim()).filter(Boolean);
}

function Section({ title, description, children }) {
  return (
    <section className="space-y-3 rounded-lg border p-4">
      <div>
        <h3 className="text-sm font-medium">{title}</h3>
        {description && <p className="text-xs text-muted-foreground">{description}</p>}
      </div>
      {children}
    </section>
  );
}

function ContentToggle({ icon: Icon, title, hint, checked, onChange, disabled }) {
  return (
    <label className={cn(
      'flex cursor-pointer items-start gap-3 rounded-md border p-3 transition-colors',
      checked ? 'border-primary/50 bg-primary/5' : 'hover:bg-muted/50',
      disabled && 'cursor-not-allowed opacity-50',
    )}
    >
      <Checkbox checked={checked} onCheckedChange={(v) => onChange(!!v)} disabled={disabled} className="mt-0.5" />
      <span className="min-w-0">
        <span className="flex items-center gap-1.5 text-sm font-medium"><Icon className="h-3.5 w-3.5 text-muted-foreground" />{title}</span>
        <span className="block text-xs text-muted-foreground">{hint}</span>
      </span>
    </label>
  );
}

/**
 * BackupJobDialog creates or edits a job. mode "root" shows accounts and the panel kind;
 * mode "client" backs up the signed-in account only, within its plan (`permissions`).
 */
export function BackupJobDialog({ open, job, onOpenChange, onSave, saving, mode = 'root', destinations = [], databases = [], accounts = [], permissions }) {
  const [form, setForm] = useState(EMPTY_JOB);
  const [paths, setPaths] = useState('');
  const [excludes, setExcludes] = useState('');

  useEffect(() => {
    if (!open) return;
    const base = job ? { ...EMPTY_JOB, ...job, schedule: { ...EMPTY_JOB.schedule, ...job.schedule }, contents: { ...EMPTY_JOB.contents, ...job.contents } } : {
      ...EMPTY_JOB,
      name: mode === 'client' ? 'My backup' : 'Nightly backup',
      destinations: destinations[0] ? [destinations[0].id] : [],
      retention: mode === 'client' ? Math.min(7, permissions?.max_keep || 7) : 7,
    };
    setForm(base);
    setPaths((base.contents.include_paths || []).join('\n'));
    setExcludes((base.contents.exclude_patterns || []).join('\n'));
  }, [open, job]); // eslint-disable-line react-hooks/exhaustive-deps

  const set = (patch) => setForm((f) => ({ ...f, ...patch }));
  const setC = (patch) => setForm((f) => ({ ...f, contents: { ...f.contents, ...patch } }));
  const setS = (patch) => setForm((f) => ({ ...f, schedule: { ...f.schedule, ...patch } }));
  const c = form.contents;
  const s = form.schedule;
  const isPanel = form.kind === 'panel';
  const maxKeep = mode === 'client' ? permissions?.max_keep || 7 : 365;
  const nothing = !isPanel && !c.files && !c.databases && !c.email && !c.config;

  const submit = () => {
    onSave({
      ...form,
      retention: Math.min(Number(form.retention) || 7, maxKeep),
      contents: { ...c, include_paths: linesToList(paths), exclude_patterns: linesToList(excludes) },
    });
  };

  const toggleIn = (list, v) => (list.includes(v) ? list.filter((x) => x !== v) : [...list, v]);

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="max-h-[92vh] overflow-y-auto sm:max-w-2xl">
        <DialogHeader>
          <DialogTitle>{job ? 'Edit backup job' : 'New backup job'}</DialogTitle>
          <DialogDescription>
            Each run writes one compressed archive per account with everything you pick — files, SQL dumps, mail and settings in a single file.
          </DialogDescription>
        </DialogHeader>

        <div className="space-y-4">
          <div className="grid gap-3 sm:grid-cols-[1fr_auto]">
            <div className="space-y-1.5">
              <Label htmlFor="job-name">Name</Label>
              <Input id="job-name" value={form.name} onChange={(e) => set({ name: e.target.value })} />
            </div>
            <label className="flex items-end gap-2 pb-2 text-sm">
              <Switch checked={form.enabled} onCheckedChange={(v) => set({ enabled: v })} />
              {form.enabled ? 'Enabled' : 'Paused'}
            </label>
          </div>

          {mode === 'root' && (
            <Section title="What to back up">
              <SegmentedControl
                value={form.kind}
                onChange={(v) => set({ kind: v })}
                options={[{ value: 'accounts', label: 'Hosting accounts' }, { value: 'panel', label: 'Panel & server configuration' }]}
              />
              {isPanel ? (
                <p className="text-xs text-muted-foreground">
                  /etc/akpanel (including secrets), web server, PHP, DNS, mail and FTP configuration plus the panel database. Only root can see these archives.
                </p>
              ) : (
                <div className="space-y-2">
                  <label className="flex items-center gap-2 text-sm">
                    <Switch checked={form.all_accounts} onCheckedChange={(v) => set({ all_accounts: v })} />
                    Every account (accounts created later are included automatically)
                  </label>
                  {!form.all_accounts && (
                    <div className="flex max-h-40 flex-wrap gap-1.5 overflow-y-auto rounded-md border p-2">
                      {accounts.length === 0 && <span className="text-xs text-muted-foreground">No accounts yet.</span>}
                      {accounts.map((a) => (
                        <button
                          type="button"
                          key={a}
                          onClick={() => set({ accounts: toggleIn(form.accounts || [], a) })}
                          className={cn('rounded-md border px-2 py-1 font-mono text-xs transition-colors', (form.accounts || []).includes(a) ? 'border-primary bg-primary/10 text-primary' : 'hover:bg-muted')}
                        >
                          {a}
                        </button>
                      ))}
                    </div>
                  )}
                </div>
              )}
            </Section>
          )}

          {!isPanel && (
            <Section title="Contents" description="Pick any combination; everything ends up in the same archive.">
              <div className="grid gap-2 sm:grid-cols-2">
                <ContentToggle icon={FolderOpen} title="Files" hint="Websites and everything in the home folder" checked={c.files} onChange={(v) => setC({ files: v })} />
                <ContentToggle icon={Database} title="Databases" hint="Consistent SQL dumps, no table locks" checked={c.databases} onChange={(v) => setC({ databases: v })} />
                <ContentToggle icon={Mail} title="Email" hint="Every mailbox of the account's domains" checked={c.email} onChange={(v) => setC({ email: v })} />
                <ContentToggle icon={Settings2} title="Settings" hint="Sites, DNS zones, SSL, cron and FTP users" checked={c.config} onChange={(v) => setC({ config: v })} />
              </div>
              {c.files && (
                <div className="grid gap-3 sm:grid-cols-2">
                  <div className="space-y-1.5">
                    <Label htmlFor="job-paths">Only these folders <span className="font-normal text-muted-foreground">(optional)</span></Label>
                    <Textarea id="job-paths" rows={3} value={paths} onChange={(e) => setPaths(e.target.value)} placeholder={'domains/example.com/public_html\nprivate'} className="font-mono text-xs" />
                    <p className="text-[11px] text-muted-foreground">One per line, relative to the home folder. Empty = everything.</p>
                  </div>
                  <div className="space-y-1.5">
                    <Label htmlFor="job-excludes">Leave out <span className="font-normal text-muted-foreground">(optional)</span></Label>
                    <Textarea id="job-excludes" rows={3} value={excludes} onChange={(e) => setExcludes(e.target.value)} placeholder={'*.log\nnode_modules\n*.zip'} className="font-mono text-xs" />
                    <p className="text-[11px] text-muted-foreground">Patterns matched against names and paths.</p>
                  </div>
                  <label className="flex items-center gap-2 text-sm sm:col-span-2">
                    <Checkbox checked={c.skip_caches} onCheckedChange={(v) => setC({ skip_caches: !!v })} />
                    Skip caches, temp files and logs (faster, smaller archives)
                  </label>
                </div>
              )}
              {c.databases && databases.length > 0 && (
                <div className="space-y-1.5">
                  <Label>Databases</Label>
                  <div className="flex flex-wrap gap-1.5">
                    <button
                      type="button"
                      onClick={() => setC({ database_names: [] })}
                      className={cn('rounded-md border px-2 py-1 text-xs', !(c.database_names || []).length ? 'border-primary bg-primary/10 text-primary' : 'hover:bg-muted')}
                    >
                      All databases
                    </button>
                    {databases.map((db) => (
                      <button
                        type="button"
                        key={db}
                        onClick={() => setC({ database_names: toggleIn(c.database_names || [], db) })}
                        className={cn('rounded-md border px-2 py-1 font-mono text-xs', (c.database_names || []).includes(db) ? 'border-primary bg-primary/10 text-primary' : 'hover:bg-muted')}
                      >
                        {db}
                      </button>
                    ))}
                  </div>
                </div>
              )}
            </Section>
          )}

          <Section title="Schedule">
            <div className="grid gap-3 sm:grid-cols-3">
              <div className="space-y-1.5">
                <Label>Runs</Label>
                <Select value={s.frequency} onValueChange={(v) => setS({ frequency: v })}>
                  <SelectTrigger><SelectValue /></SelectTrigger>
                  <SelectContent>
                    {(mode === 'root' || permissions?.hourly) && <SelectItem value="hourly">Every few hours</SelectItem>}
                    <SelectItem value="daily">Daily</SelectItem>
                    <SelectItem value="weekly">Weekly</SelectItem>
                    <SelectItem value="monthly">Monthly</SelectItem>
                    <SelectItem value="manual">Only when I run it</SelectItem>
                  </SelectContent>
                </Select>
              </div>
              {s.frequency === 'hourly' && (
                <div className="space-y-1.5">
                  <Label>Every</Label>
                  <Select value={String(s.every_hours || 1)} onValueChange={(v) => setS({ every_hours: Number(v) })}>
                    <SelectTrigger><SelectValue /></SelectTrigger>
                    <SelectContent>{[1, 2, 3, 4, 6, 8, 12].map((h) => <SelectItem key={h} value={String(h)}>{h} hour{h > 1 ? 's' : ''}</SelectItem>)}</SelectContent>
                  </Select>
                </div>
              )}
              {s.frequency === 'weekly' && (
                <div className="space-y-1.5">
                  <Label>Day</Label>
                  <Select value={String(s.weekday || 0)} onValueChange={(v) => setS({ weekday: Number(v) })}>
                    <SelectTrigger><SelectValue /></SelectTrigger>
                    <SelectContent>{WEEKDAYS.map((d, i) => <SelectItem key={d} value={String(i)}>{d}</SelectItem>)}</SelectContent>
                  </Select>
                </div>
              )}
              {s.frequency === 'monthly' && (
                <div className="space-y-1.5">
                  <Label>Day of month</Label>
                  <Select value={String(s.month_day || 1)} onValueChange={(v) => setS({ month_day: Number(v) })}>
                    <SelectTrigger><SelectValue /></SelectTrigger>
                    <SelectContent>{Array.from({ length: 28 }, (_, i) => i + 1).map((d) => <SelectItem key={d} value={String(d)}>{d}</SelectItem>)}</SelectContent>
                  </Select>
                </div>
              )}
              {s.frequency !== 'manual' && (
                <div className="space-y-1.5">
                  <Label htmlFor="job-time">{s.frequency === 'hourly' ? 'At minute' : 'Time (server)'}</Label>
                  {s.frequency === 'hourly' ? (
                    <Input id="job-time" type="number" min={0} max={59} value={s.minute} onChange={(e) => setS({ minute: Math.max(0, Math.min(59, Number(e.target.value) || 0)) })} />
                  ) : (
                    <Input
                      id="job-time"
                      type="time"
                      value={`${pad(s.hour)}:${pad(s.minute)}`}
                      onChange={(e) => {
                        const [h, m] = e.target.value.split(':').map(Number);
                        setS({ hour: h || 0, minute: m || 0 });
                      }}
                    />
                  )}
                </div>
              )}
            </div>
            <p className="text-xs text-muted-foreground">{describeSchedule(s)}. Runs one at a time with low CPU and disk priority so sites stay fast.</p>
          </Section>

          <Section title="Storage">
            {destinations.length === 0 ? (
              <p className="flex items-center gap-2 text-sm text-warning"><AlertCircle className="h-4 w-4" />No storage is available yet.</p>
            ) : (
              <div className="grid gap-2 sm:grid-cols-2">
                {destinations.map((d) => {
                  const Icon = DEST_ICON[d.type] || HardDrive;
                  const on = form.destinations.includes(d.id);
                  return (
                    <label key={d.id} className={cn('flex cursor-pointer items-center gap-3 rounded-md border p-3', on ? 'border-primary/50 bg-primary/5' : 'hover:bg-muted/50', d.enabled === false && 'opacity-50')}>
                      <Checkbox checked={on} onCheckedChange={() => set({ destinations: toggleIn(form.destinations, d.id) })} />
                      <Icon className="h-4 w-4 text-muted-foreground" />
                      <span className="min-w-0">
                        <span className="block truncate text-sm font-medium">{d.name}</span>
                        <span className="block text-xs uppercase text-muted-foreground">{d.type}{d.enabled === false ? ' · disabled' : ''}</span>
                      </span>
                    </label>
                  );
                })}
              </div>
            )}
            <div className="grid gap-3 sm:grid-cols-2">
              <div className="space-y-1.5">
                <Label htmlFor="job-keep">Keep the last</Label>
                <div className="flex items-center gap-2">
                  <Input id="job-keep" type="number" min={1} max={maxKeep} value={form.retention} onChange={(e) => set({ retention: e.target.value })} className="w-24" />
                  <span className="text-sm text-muted-foreground">archives per account{mode === 'client' ? ` (plan max ${maxKeep})` : ''}</span>
                </div>
              </div>
              <div className="space-y-1.5">
                <Label>Compression</Label>
                <SegmentedControl
                  value={form.compression}
                  onChange={(v) => set({ compression: v })}
                  options={[{ value: 'fast', label: 'Fastest' }, { value: 'balanced', label: 'Balanced' }, { value: 'small', label: 'Smallest' }]}
                />
              </div>
            </div>
          </Section>
        </div>

        <DialogFooter>
          <Button variant="outline" onClick={() => onOpenChange(false)}>Cancel</Button>
          <Button onClick={submit} disabled={saving || nothing || !form.name.trim() || form.destinations.length === 0}>
            {saving && <Loader2 className="animate-spin" />}{job ? 'Save changes' : 'Create job'}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

// ── restore ──────────────────────────────────────────────────────────────────

export function RestoreDialog({ archive, onOpenChange, onRestore, busy }) {
  const [files, setFiles] = useState(true);
  const [path, setPath] = useState('');
  const [overwrite, setOverwrite] = useState(true);
  const [dbs, setDbs] = useState([]);
  const [email, setEmail] = useState(false);
  useEffect(() => {
    if (!archive) return;
    const c = archive.contents || {};
    setFiles(!!c.files);
    setPath('');
    setOverwrite(true);
    setDbs([]);
    setEmail(false);
  }, [archive]);
  const c = archive?.contents || {};
  const nothing = !files && !email && dbs.length === 0;

  return (
    <Dialog open={!!archive} onOpenChange={onOpenChange}>
      <DialogContent className="sm:max-w-lg">
        <DialogHeader>
          <DialogTitle className="flex items-center gap-2"><RotateCcw className="h-4 w-4" />Restore</DialogTitle>
          <DialogDescription>
            From <span className="font-mono">{archive?.name}</span> ({formatDate(archive?.created_at)}). Pick what to bring back; everything else stays as it is now.
          </DialogDescription>
        </DialogHeader>
        <div className="space-y-4">
          {c.files && (
            <div className="space-y-2 rounded-lg border p-3">
              <label className="flex items-center gap-2 text-sm font-medium">
                <Checkbox checked={files} onCheckedChange={(v) => setFiles(!!v)} /><FolderOpen className="h-4 w-4 text-muted-foreground" />Files
              </label>
              {files && (
                <div className="space-y-2 pl-6">
                  <Input value={path} onChange={(e) => setPath(e.target.value)} placeholder="Everything — or one folder/file, e.g. domains/example.com/public_html/wp-config.php" className="font-mono text-xs" />
                  <SegmentedControl
                    value={overwrite ? 'overwrite' : 'keep'}
                    onChange={(v) => setOverwrite(v === 'overwrite')}
                    options={[{ value: 'overwrite', label: 'Replace current files' }, { value: 'keep', label: 'Only add missing files' }]}
                  />
                </div>
              )}
            </div>
          )}
          {(archive?.databases || []).length > 0 && (
            <div className="space-y-2 rounded-lg border p-3">
              <p className="flex items-center gap-2 text-sm font-medium"><Database className="h-4 w-4 text-muted-foreground" />Databases</p>
              <div className="flex flex-wrap gap-1.5">
                {archive.databases.map((db) => (
                  <button
                    type="button"
                    key={db}
                    onClick={() => setDbs((l) => (l.includes(db) ? l.filter((x) => x !== db) : [...l, db]))}
                    className={cn('rounded-md border px-2 py-1 font-mono text-xs', dbs.includes(db) ? 'border-primary bg-primary/10 text-primary' : 'hover:bg-muted')}
                  >
                    {db}
                  </button>
                ))}
              </div>
              {dbs.length > 0 && <p className="text-xs text-warning">The selected databases are replaced with the backed-up data.</p>}
            </div>
          )}
          {c.email && (
            <label className="flex items-center gap-2 rounded-lg border p-3 text-sm font-medium">
              <Checkbox checked={email} onCheckedChange={(v) => setEmail(!!v)} /><Mail className="h-4 w-4 text-muted-foreground" />Mailboxes
            </label>
          )}
        </div>
        <DialogFooter>
          <Button variant="outline" onClick={() => onOpenChange(false)}>Cancel</Button>
          <Button
            disabled={busy || nothing}
            onClick={() => onRestore({ archive_id: archive.id, files, files_path: path.trim(), overwrite, databases: dbs, email })}
          >
            {busy && <Loader2 className="animate-spin" />}Restore
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

// ── archives list ────────────────────────────────────────────────────────────

/** ArchiveList shows archives as rows with download / restore / delete actions. */
export function ArchiveList({ archives, destinations = [], downloadUrl, onRestore, onDelete, canDelete, showAccount, loading }) {
  const byId = useMemo(() => Object.fromEntries(destinations.map((d) => [d.id, d])), [destinations]);
  if (loading) return <div className="space-y-2">{[0, 1, 2].map((i) => <div key={i} className="h-16 animate-pulse rounded-lg bg-muted/50" />)}</div>;
  if (!archives?.length) {
    return <EmptyState icon={FileArchive} title="No backups yet" description="Archives show up here as soon as a backup job has run." />;
  }
  return (
    <div className="divide-y rounded-lg border">
      {archives.map((a) => (
        <div key={a.id} className="flex flex-col gap-3 p-3 sm:flex-row sm:items-center">
          <div className="flex min-w-0 flex-1 items-start gap-3">
            <div className="mt-0.5 flex h-9 w-9 shrink-0 items-center justify-center rounded-md border bg-muted/40">
              <FileArchive className="h-4 w-4 text-muted-foreground" />
            </div>
            <div className="min-w-0 space-y-1">
              <div className="flex flex-wrap items-center gap-x-2 gap-y-1">
                <span className="text-sm font-medium">{formatDate(a.created_at)}</span>
                {showAccount && <Badge variant="outline" className="font-mono text-[11px]">{a.account === '_panel' ? 'panel config' : a.account}</Badge>}
                <span className="text-xs text-muted-foreground">{a.job_name} · {humanBytes(a.size_bytes)}</span>
              </div>
              <div className="flex flex-wrap items-center gap-1.5">
                <ContentsBadges contents={a.account === '_panel' ? {} : a.contents} />
                {(a.destinations || []).map((s) => {
                  const d = byId[s.destination_id];
                  const Icon = DEST_ICON[d?.type] || HardDrive;
                  return (
                    <Tooltip key={s.destination_id}>
                      <TooltipTrigger asChild>
                        <span className="inline-flex items-center gap-1 rounded border px-1.5 py-0 text-[11px] text-muted-foreground"><Icon className="h-3 w-3" />{d?.name || s.destination_id}</span>
                      </TooltipTrigger>
                      <TooltipContent className="font-mono text-xs">{s.key}</TooltipContent>
                    </Tooltip>
                  );
                })}
              </div>
            </div>
          </div>
          <div className="flex shrink-0 gap-1.5 sm:justify-end">
            <Button variant="outline" size="sm" asChild>
              <a href={downloadUrl(a)} download><Download />Download</a>
            </Button>
            {onRestore && a.account !== '_panel' && <Button variant="outline" size="sm" onClick={() => onRestore(a)}><RotateCcw />Restore</Button>}
            {onDelete && (!canDelete || canDelete(a)) && (
              <Button variant="ghost" size="icon" className="h-8 w-8 text-muted-foreground hover:text-destructive" onClick={() => onDelete(a)} aria-label="Delete archive">
                <Trash2 className="h-4 w-4" />
              </Button>
            )}
          </div>
        </div>
      ))}
    </div>
  );
}

// ── runs list ────────────────────────────────────────────────────────────────

export function RunList({ runs, onOpen, empty = 'Nothing has run yet.' }) {
  if (!runs?.length) return <p className="py-6 text-center text-sm text-muted-foreground">{empty}</p>;
  return (
    <div className="divide-y rounded-lg border">
      {runs.map((r) => (
        <button type="button" key={r.id} onClick={() => onOpen(r.id)} className="flex w-full items-center gap-3 p-3 text-left transition-colors hover:bg-muted/40">
          {r.status === 'success' ? <CheckCircle2 className="h-4 w-4 shrink-0 text-success" /> : r.status === 'running' || r.status === 'queued'
            ? <Loader2 className="h-4 w-4 shrink-0 animate-spin text-info" /> : <AlertCircle className={cn('h-4 w-4 shrink-0', r.status === 'partial' ? 'text-warning' : 'text-destructive')} />}
          <div className="min-w-0 flex-1">
            <p className="truncate text-sm font-medium">{r.job_name}</p>
            <p className="truncate text-xs text-muted-foreground">
              {formatWhen(r.started_at)} · {r.trigger === 'schedule' ? 'scheduled' : r.trigger}
              {r.accounts?.length ? ` · ${r.accounts.length === 1 ? r.accounts[0] : `${r.accounts.length} accounts`}` : ''}
              {r.size_bytes ? ` · ${humanBytes(r.size_bytes)}` : ''}
            </p>
          </div>
          <RunStatusBadge status={r.status} />
        </button>
      ))}
    </div>
  );
}

export function useRunAction() {
  const [runId, setRunId] = useState(null);
  const start = async (promise, okMsg) => {
    try {
      const res = await promise;
      if (res?.run_id) setRunId(res.run_id);
      toast.success(res?.message || okMsg);
    } catch (e) {
      toast.error(e.message);
    }
  };
  return { runId, setRunId, start };
}
