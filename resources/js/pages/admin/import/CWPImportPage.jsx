import { useMemo, useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { toast } from 'sonner';
import {
  AlertTriangle, CheckCircle2, ChevronDown, Clock, FileArchive, Import, Loader2, RefreshCw, ScanSearch, Server, ShieldCheck,
  Square, XCircle,
} from 'lucide-react';
import { Button } from '@/components/ui/button';
import { Badge } from '@/components/ui/badge';
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from '@/components/ui/card';
import { Checkbox } from '@/components/ui/checkbox';
import { Collapsible, CollapsibleContent, CollapsibleTrigger } from '@/components/ui/collapsible';
import { Input } from '@/components/ui/input';
import { Label } from '@/components/ui/label';
import { Progress } from '@/components/ui/progress';
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select';
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from '@/components/ui/table';
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs';
import { Textarea } from '@/components/ui/textarea';
import PageHeader from '@/components/app/PageHeader';
import ConfirmDialog from '@/components/app/ConfirmDialog';
import LogViewer from '@/components/app/LogViewer';
import SegmentedControl from '@/components/app/SegmentedControl';
import { formatWhen, humanBytes } from '@/components/backups/BackupShared';
import { api } from '@/lib/api';

const KEY = ['cwp-import'];

const COUNTS = [
  ['domains', 'domains'], ['files', 'files'], ['databases', 'databases'], ['db_users', 'database users'], ['mailboxes', 'mailboxes'],
  ['messages', 'messages'], ['forwarders', 'forwarders'], ['dns_records', 'DNS records'], ['ftp', 'FTP logins'],
  ['cron', 'scheduled jobs'], ['certificates', 'certificates'],
];

const STATUS = {
  waiting: { label: 'Waiting', icon: Clock, variant: 'outline' },
  running: { label: 'Running', icon: Loader2, variant: 'secondary' },
  completed: { label: 'Imported', icon: CheckCircle2, variant: 'secondary' },
  failed: { label: 'Failed', icon: XCircle, variant: 'destructive' },
  cancelled: { label: 'Stopped', icon: Square, variant: 'outline' },
};

function PackageSelect({ value, onChange, packages }) {
  return (
    <div className="space-y-1.5">
      <Label htmlFor="cwp-package">Package for the imported accounts</Label>
      <Select value={value} onValueChange={onChange}>
        <SelectTrigger id="cwp-package" className="w-full sm:w-72"><SelectValue placeholder="Choose a package" /></SelectTrigger>
        <SelectContent>
          {packages.map((p) => <SelectItem key={p.id} value={p.id}>{p.name}</SelectItem>)}
        </SelectContent>
      </Select>
    </div>
  );
}

function ImportItem({ item }) {
  const s = STATUS[item.status] || STATUS.waiting;
  const warnings = item.warnings || [];
  const counts = COUNTS.filter(([k]) => item.counts?.[k]);
  return (
    <Card>
      <CardContent className="space-y-3 p-4">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div className="min-w-0">
            <p className="truncate font-medium">{item.username} <span className="font-normal text-muted-foreground">· {item.main_domain}</span></p>
            <p className="truncate text-xs text-muted-foreground">From {item.source} · {formatWhen(item.finished_at || item.started_at)}</p>
          </div>
          <Badge variant={s.variant} className="gap-1.5">
            <s.icon className={item.status === 'running' ? 'h-3 w-3 animate-spin' : 'h-3 w-3'} />{s.label}
          </Badge>
        </div>
        {item.status === 'running' && (
          <div className="space-y-1.5">
            <Progress value={item.progress} />
            <p className="text-xs text-muted-foreground">{item.step}{item.counts?.bytes ? ` · ${humanBytes(item.counts.bytes)} copied` : ''}</p>
          </div>
        )}
        {item.error && <p className="text-sm text-destructive">{item.error}</p>}
        {counts.length > 0 && (
          <p className="text-sm text-muted-foreground">{counts.map(([k, label]) => `${item.counts[k].toLocaleString()} ${label}`).join(' · ')}</p>
        )}
        {warnings.length > 0 && (
          <Collapsible defaultOpen={warnings.length <= 6}>
            <CollapsibleTrigger asChild>
              <Button variant="ghost" size="sm" className="-ml-2 text-warning"><AlertTriangle />{warnings.length} to check<ChevronDown /></Button>
            </CollapsibleTrigger>
            <CollapsibleContent>
              <ul className="list-disc space-y-1 pl-5 pt-1 text-sm">
                {warnings.map((w, i) => <li key={i} className="break-words">{w}</li>)}
              </ul>
            </CollapsibleContent>
          </Collapsible>
        )}
        {(item.log || []).length > 0 && (
          <Collapsible>
            <CollapsibleTrigger asChild><Button variant="ghost" size="sm" className="-ml-2">Log<ChevronDown /></Button></CollapsibleTrigger>
            <CollapsibleContent><LogViewer text={item.log.join('\n')} className="mt-1" /></CollapsibleContent>
          </Collapsible>
        )}
      </CardContent>
    </Card>
  );
}

function LiveTab({ packages, busy }) {
  const qc = useQueryClient();
  const [conn, setConn] = useState({ host: '', port: 22, auth_type: 'password', secret: '' });
  const [scan, setScan] = useState(null);
  const [picked, setPicked] = useState([]);
  const [pkg, setPkg] = useState('');
  const [confirm, setConfirm] = useState(false);
  // Another address or login means the list on screen is no longer about this server.
  const set = (patch) => { setConn((c) => ({ ...c, ...patch })); setScan(null); setPicked([]); };
  const body = { ...conn, port: Number(conn.port) || 22 };

  const connect = useMutation({
    mutationFn: () => api.post('/api/cwp-import/scan', body),
    onSuccess: (r) => { setScan(r.data); setPicked(r.data.accounts.filter((a) => !a.problem && !a.exists).map((a) => a.username)); },
    onError: (e) => toast.error(e.message),
  });
  const start = useMutation({
    mutationFn: () => api.post('/api/cwp-import/start', { ...body, host_key: scan.host_key, usernames: picked, package_id: pkg }),
    onSuccess: (r) => { toast.success(r.message); setScan(null); setPicked([]); qc.invalidateQueries({ queryKey: KEY }); },
    onError: (e) => toast.error(e.message),
  });

  const accounts = scan?.accounts || [];
  const selectable = accounts.filter((a) => !a.problem).map((a) => a.username);
  const again = accounts.filter((a) => a.can_sync && picked.includes(a.username)).map((a) => a.username);
  const needsPackage = picked.some((u) => !again.includes(u));
  const toggle = (u, on) => setPicked((p) => (on ? [...p, u] : p.filter((x) => x !== u)));

  return (
    <div className="space-y-4">
      <Card>
        <CardHeader>
          <CardTitle>CWP server</CardTitle>
          <CardDescription>Sign in as root over SSH. The CWP server is only read, never changed, and the login is not stored.</CardDescription>
        </CardHeader>
        <CardContent>
          <form className="space-y-4" onSubmit={(e) => { e.preventDefault(); connect.mutate(); }}>
            <div className="grid gap-3 sm:grid-cols-[1fr_7rem]">
              <div className="space-y-1.5"><Label htmlFor="cwp-host">IP address or host name</Label><Input id="cwp-host" value={conn.host} onChange={(e) => set({ host: e.target.value })} className="font-mono" autoComplete="off" /></div>
              <div className="space-y-1.5"><Label htmlFor="cwp-port">SSH port</Label><Input id="cwp-port" type="number" value={conn.port} onChange={(e) => set({ port: e.target.value })} /></div>
            </div>
            <div className="space-y-1.5">
              <div className="flex items-center justify-between gap-2">
                <Label htmlFor="cwp-secret">{conn.auth_type === 'key' ? 'Private key (no passphrase)' : 'Root password'}</Label>
                <SegmentedControl value={conn.auth_type} onChange={(v) => set({ auth_type: v, secret: '' })} options={[{ value: 'password', label: 'Password' }, { value: 'key', label: 'Key' }]} />
              </div>
              {conn.auth_type === 'key'
                ? <Textarea id="cwp-secret" rows={5} value={conn.secret} onChange={(e) => set({ secret: e.target.value })} placeholder="-----BEGIN OPENSSH PRIVATE KEY-----" className="font-mono text-xs" />
                : <Input id="cwp-secret" type="password" value={conn.secret} onChange={(e) => set({ secret: e.target.value })} autoComplete="new-password" />}
            </div>
            <Button type="submit" variant={scan ? 'outline' : 'default'} disabled={connect.isPending || !conn.host.trim() || !conn.secret}>
              {connect.isPending ? <Loader2 className="animate-spin" /> : <Server />}{connect.isPending ? 'Connecting' : 'Show accounts'}
            </Button>
          </form>
        </CardContent>
      </Card>

      {scan && (
        <Card>
          <CardHeader>
            <CardTitle>{accounts.length} account{accounts.length === 1 ? '' : 's'} found{scan.version ? ` · CWP ${scan.version}` : ''}</CardTitle>
            <CardDescription className="break-all"><ShieldCheck className="mr-1 inline h-3.5 w-3.5" />Server key {scan.fingerprint}</CardDescription>
          </CardHeader>
          <CardContent className="space-y-4">
            {(scan.notes || []).map((n) => <p key={n} className="text-sm text-warning">{n}</p>)}
            <div className="overflow-x-auto rounded-md border">
              <Table>
                <TableHeader>
                  <TableRow>
                    <TableHead className="w-10">
                      <Checkbox aria-label="Select all accounts" checked={selectable.length > 0 && picked.length === selectable.length} onCheckedChange={(v) => setPicked(v ? selectable : [])} />
                    </TableHead>
                    <TableHead>Account</TableHead><TableHead>Other domains</TableHead><TableHead className="text-right">Databases</TableHead><TableHead className="text-right">Mailboxes</TableHead><TableHead />
                  </TableRow>
                </TableHeader>
                <TableBody>
                  {accounts.map((a) => (
                    <TableRow key={a.username} className={a.problem ? 'opacity-60' : undefined}>
                      <TableCell><Checkbox aria-label={`Select ${a.username}`} disabled={!!a.problem} checked={picked.includes(a.username)} onCheckedChange={(v) => toggle(a.username, !!v)} /></TableCell>
                      <TableCell><p className="font-medium">{a.username}</p><p className="text-xs text-muted-foreground">{a.domain}</p></TableCell>
                      <TableCell className="max-w-64 truncate text-sm" title={[...a.addons, ...a.subdomains].join(', ')}>{a.addons.length + a.subdomains.length || '—'}</TableCell>
                      <TableCell className="tabular text-right">{a.databases.length}</TableCell>
                      <TableCell className="tabular text-right">{a.mailboxes}</TableCell>
                      <TableCell className="text-sm">
                        {a.problem ? <span className="text-destructive">{a.problem}</span> : a.can_sync ? <Badge variant="outline">Imported before: copies again</Badge> : null}
                      </TableCell>
                    </TableRow>
                  ))}
                </TableBody>
              </Table>
            </div>
            {needsPackage && <PackageSelect value={pkg} onChange={setPkg} packages={packages} />}
            <Button onClick={() => (again.length ? setConfirm(true) : start.mutate())} disabled={!picked.length || (needsPackage && !pkg) || busy || start.isPending}>
              {start.isPending ? <Loader2 className="animate-spin" /> : <Import />}Import {picked.length} account{picked.length === 1 ? '' : 's'}
            </Button>
          </CardContent>
        </Card>
      )}
      <ConfirmDialog
        open={confirm}
        onOpenChange={setConfirm}
        title="Copy these accounts again?"
        description={`Files and databases of ${again.join(', ')} are replaced with the ones on the CWP server. Changes made here since the first import are lost.`}
        actionLabel="Copy again"
        destructive
        onConfirm={() => { setConfirm(false); start.mutate(); }}
      />
    </div>
  );
}

function FileTab({ packages, busy }) {
  const qc = useQueryClient();
  const [path, setPath] = useState('');
  const [info, setInfo] = useState(null);
  const [form, setForm] = useState({ username: '', main_domain: '', email: '', dumps_path: '', extra: '' });
  const [pkg, setPkg] = useState('');
  const [confirm, setConfirm] = useState(false);
  const set = (patch) => setForm((f) => ({ ...f, ...patch }));

  const inspect = useMutation({
    mutationFn: () => api.post('/api/cwp-import/inspect', { path }),
    onSuccess: (r) => {
      setInfo(r.data);
      set({ username: r.data.username || '', main_domain: r.data.main_domain || (r.data.domains.length === 1 ? r.data.domains[0] : '') });
    },
    onError: (e) => { setInfo(null); toast.error(e.message); },
  });
  const start = useMutation({
    mutationFn: () => api.post('/api/cwp-import/start-file', {
      path, dumps_path: form.dumps_path, username: form.username, main_domain: form.main_domain, email: form.email, package_id: pkg,
      extra: form.extra.split('\n').map((l) => l.trim().split(/\s+/)).filter((p) => p[0]).map((p) => ({ domain: p[0], path: p[1] || '' })),
    }),
    onSuccess: (r) => { toast.success(r.message); setInfo(null); qc.invalidateQueries({ queryKey: KEY }); },
    onError: (e) => toast.error(e.message),
  });

  const empty = info && !info.has_files && !info.databases.length && !info.domains.length;
  const again = info?.can_sync && form.username === info.username;
  return (
    <div className="space-y-4">
      <Card>
        <CardHeader>
          <CardTitle>CWP backup on this server</CardTitle>
          <CardDescription>Copy the backup here first (scp, SFTP or the file manager). A .tar.gz file or an unpacked folder both work.</CardDescription>
        </CardHeader>
        <CardContent>
          <form className="flex flex-col gap-3 sm:flex-row sm:items-end" onSubmit={(e) => { e.preventDefault(); inspect.mutate(); }}>
            <div className="flex-1 space-y-1.5"><Label htmlFor="cwp-path">Full path</Label><Input id="cwp-path" value={path} onChange={(e) => { setPath(e.target.value); setInfo(null); }} placeholder="/root/alice.tar.gz" className="font-mono" /></div>
            <Button type="submit" variant={info ? 'outline' : 'default'} disabled={inspect.isPending || !path.trim()}>{inspect.isPending ? <Loader2 className="animate-spin" /> : <ScanSearch />}Look inside</Button>
          </form>
        </CardContent>
      </Card>

      {info && empty && info.complete && (
        <Card><CardContent className="space-y-2 p-4 text-sm">
          <p className="font-medium text-destructive">Nothing here looks like a hosting account.</p>
          <p className="text-muted-foreground">There is no public_html folder, database dump or mail in it. It starts with:</p>
          <LogViewer text={(info.sample || []).join('\n')} emptyText="The backup is empty." />
        </CardContent></Card>
      )}
      {info && !(empty && info.complete) && (
        <Card>
          <CardHeader>
            <CardTitle>What is in it</CardTitle>
            <CardDescription>
              {[info.has_files ? 'Website files' : 'No website files seen', `${info.databases.length} databases${info.databases.length ? ` (${info.databases.join(', ')})` : ''}`,
                `mail of ${info.domains.length} domains`, info.size ? humanBytes(info.size) : null].filter(Boolean).join(' · ')}
              {!info.complete && ' · big backup: only the beginning was read, the import reads all of it'}
            </CardDescription>
          </CardHeader>
          <CardContent className="space-y-4">
            {info.problem && form.username === info.username && <p className="text-sm text-destructive">{info.username}: {info.problem}</p>}
            <div className="grid gap-3 sm:grid-cols-2">
              <div className="space-y-1.5"><Label htmlFor="cwp-user">Account name</Label><Input id="cwp-user" value={form.username} onChange={(e) => set({ username: e.target.value })} className="font-mono" /><p className="text-xs text-muted-foreground">Keep the name it had in CWP: its databases and paths contain it.</p></div>
              <div className="space-y-1.5"><Label htmlFor="cwp-domain">Main domain</Label><Input id="cwp-domain" value={form.main_domain} onChange={(e) => set({ main_domain: e.target.value })} disabled={again} placeholder="example.com" className="font-mono" /></div>
              <div className="space-y-1.5"><Label htmlFor="cwp-email">Contact e-mail <span className="font-normal text-muted-foreground">(optional)</span></Label><Input id="cwp-email" type="email" value={form.email} onChange={(e) => set({ email: e.target.value })} /></div>
              <div className="space-y-1.5"><Label htmlFor="cwp-dumps">Folder with database dumps <span className="font-normal text-muted-foreground">(optional)</span></Label><Input id="cwp-dumps" value={form.dumps_path} onChange={(e) => set({ dumps_path: e.target.value })} placeholder="/root/mysql/2026-01-31" className="font-mono" /><p className="text-xs text-muted-foreground">CWP often keeps the .sql.gz files apart from the files backup.</p></div>
              <div className="space-y-1.5 sm:col-span-2"><Label htmlFor="cwp-extra">Other domains <span className="font-normal text-muted-foreground">(optional)</span></Label><Textarea id="cwp-extra" rows={3} value={form.extra} onChange={(e) => set({ extra: e.target.value })} placeholder={'shop.example.com public_html/shop\nother.com other.com'} className="font-mono text-xs" /><p className="text-xs text-muted-foreground">One per line: the domain, a space, then its folder in the backup.</p></div>
            </div>
            {!again && <PackageSelect value={pkg} onChange={setPkg} packages={packages} />}
            <Button onClick={() => (again ? setConfirm(true) : start.mutate())} disabled={!form.username.trim() || !form.main_domain.trim() || (!again && !pkg) || busy || start.isPending}>
              {start.isPending ? <Loader2 className="animate-spin" /> : <Import />}Import
            </Button>
          </CardContent>
        </Card>
      )}
      <ConfirmDialog
        open={confirm}
        onOpenChange={setConfirm}
        title={`Import ${form.username} again?`}
        description="Its files and databases are replaced with the ones in the backup. Changes made since the first import are lost."
        actionLabel="Import again"
        destructive
        onConfirm={() => { setConfirm(false); start.mutate(); }}
      />
    </div>
  );
}

export default function CWPImportPage() {
  const qc = useQueryClient();
  const overview = useQuery({
    queryKey: KEY,
    queryFn: () => api.get('/api/cwp-import').then((r) => r.data),
    refetchInterval: (q) => (q.state.data?.running ? 2000 : 15000),
  });
  const packages = useQuery({ queryKey: ['packages'], queryFn: () => api.get('/api/packages').then((r) => r.data || []) });
  const cancel = useMutation({
    mutationFn: () => api.post('/api/cwp-import/cancel', {}),
    onSuccess: (r) => { toast.success(r.message); qc.invalidateQueries({ queryKey: KEY }); },
    onError: (e) => toast.error(e.message),
  });
  const o = overview.data || { running: false, batch: [], history: [] };
  const done = useMemo(() => o.batch.filter((b) => !['waiting', 'running'].includes(b.status)).length, [o.batch]);

  return (
    <div className="space-y-6">
      <PageHeader title="Import from CWP" description="Move hosting accounts from Control Web Panel: files, databases, mail, DNS, FTP logins, scheduled jobs and certificates. From a running server, passwords keep working too." />

      {o.batch.length > 0 && (
        <section className="space-y-3">
          <div className="flex items-center justify-between gap-2">
            <h2 className="font-medium">{o.running ? `Importing: ${done} of ${o.batch.length} finished` : 'Last import'}</h2>
            {o.running && <Button variant="outline" size="sm" onClick={() => cancel.mutate()} disabled={cancel.isPending}><Square />Stop</Button>}
          </div>
          {o.batch.map((b) => <ImportItem key={b.username} item={b} />)}
          {!o.running && done > 0 && (
            <div className="flex items-start gap-3 rounded-lg border p-3 text-sm">
              <RefreshCw className="mt-0.5 h-4 w-4 shrink-0 text-muted-foreground" />
              <p>Test the sites before you change the DNS (add this server's IP for the domain to your computer's hosts file). Right before the change, import the same accounts again from the running CWP server to bring over new mail and orders.</p>
            </div>
          )}
        </section>
      )}

      <Tabs defaultValue="live">
        <TabsList>
          <TabsTrigger value="live" className="gap-1.5"><Server className="h-4 w-4" />Running CWP server</TabsTrigger>
          <TabsTrigger value="file" className="gap-1.5"><FileArchive className="h-4 w-4" />Backup file</TabsTrigger>
        </TabsList>
        <TabsContent value="live" className="mt-4"><LiveTab packages={packages.data || []} busy={o.running} /></TabsContent>
        <TabsContent value="file" className="mt-4"><FileTab packages={packages.data || []} busy={o.running} /></TabsContent>
      </Tabs>

      {o.history.length > 0 && (
        <section className="space-y-3">
          <h2 className="font-medium">Earlier imports</h2>
          {o.history.map((b) => <ImportItem key={b.username} item={b} />)}
        </section>
      )}
    </div>
  );
}
