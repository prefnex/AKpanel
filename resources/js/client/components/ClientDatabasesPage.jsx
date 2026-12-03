import { useEffect, useMemo, useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { toast } from 'sonner';
import {
  Database, ExternalLink, KeyRound, Loader2, MoreHorizontal, Plus, ShieldCheck, Trash2, UserPlus, Users,
} from 'lucide-react';
import { Button } from '@/components/ui/button';
import { Badge } from '@/components/ui/badge';
import { Card, CardContent, CardHeader, CardTitle } from '@/components/ui/card';
import { Checkbox } from '@/components/ui/checkbox';
import { Label } from '@/components/ui/label';
import { Skeleton } from '@/components/ui/skeleton';
import { Switch } from '@/components/ui/switch';
import { InputGroup } from '@/components/ui/input-group';
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select';
import {
  Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle,
} from '@/components/ui/dialog';
import {
  DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuSeparator, DropdownMenuTrigger,
} from '@/components/ui/dropdown-menu';
import PageHeader from '@/components/app/PageHeader';
import EmptyState from '@/components/app/EmptyState';
import ConfirmDialog from '@/components/app/ConfirmDialog';
import SegmentedControl from '@/components/app/SegmentedControl';
import { api } from '@/lib/api';
import { cn } from '@/lib/utils';
import { CopyButton, DetailRow, PasswordInput, openPhpMyAdmin } from './clientUI';

const ident = (s) => s.replace(/[^A-Za-z0-9_]/g, '').slice(0, 32);

const READ = ['SELECT'];
const READ_WRITE = ['SELECT', 'INSERT', 'UPDATE', 'DELETE'];
const PRESETS = [
  { value: 'all', label: 'All privileges' },
  { value: 'rw', label: 'Read & write' },
  { value: 'read', label: 'Read only' },
  { value: 'custom', label: 'Custom' },
];

function presetOf(privs, all) {
  if (all || (privs || []).includes('ALL')) return 'all';
  const set = [...(privs || [])].sort().join(',');
  if (set === [...READ].sort().join(',')) return 'read';
  if (set === [...READ_WRITE].sort().join(',')) return 'rw';
  return 'custom';
}

function grantLabel(g) {
  switch (presetOf(g.privileges, g.all)) {
    case 'all': return 'All privileges';
    case 'rw': return 'Read & write';
    case 'read': return 'Read only';
    default: return `${g.privileges.length} privileges`;
  }
}

function PrivilegePicker({ privileges, value, onChange }) {
  const preset = value.preset;
  const custom = value.custom;
  return (
    <div className="space-y-3">
      <SegmentedControl value={preset} onChange={(p) => onChange({ ...value, preset: p })} options={PRESETS} />
      {preset === 'custom' && (
        <div className="grid grid-cols-2 gap-x-4 gap-y-2 rounded-md border p-3 sm:grid-cols-3">
          {privileges.map((p) => (
            <label key={p} className="flex cursor-pointer items-center gap-2 text-xs">
              <Checkbox
                checked={custom.includes(p)}
                onCheckedChange={(c) => onChange({ ...value, custom: c ? [...custom, p] : custom.filter((x) => x !== p) })}
              />
              <span className="font-mono">{p}</span>
            </label>
          ))}
        </div>
      )}
      <p className="text-xs text-muted-foreground">
        {preset === 'all' && 'Everything on this database: what WordPress, Laravel and most apps need.'}
        {preset === 'rw' && 'SELECT, INSERT, UPDATE and DELETE — can change data, not the table structure.'}
        {preset === 'read' && 'SELECT only — for reports, analytics or a read replica user.'}
        {preset === 'custom' && `${custom.length} selected.`}
      </p>
    </div>
  );
}

function resolvePrivileges(v) {
  if (v.preset === 'all') return ['ALL'];
  if (v.preset === 'rw') return READ_WRITE;
  if (v.preset === 'read') return READ;
  return v.custom;
}

// GrantDialog: give a user access to a database (or change what it may do there).
function GrantDialog({ open, onOpenChange, overview, initial, onDone }) {
  const [user, setUser] = useState('');
  const [db, setDb] = useState('');
  const [priv, setPriv] = useState({ preset: 'all', custom: READ_WRITE });
  const existing = useMemo(
    () => (overview?.users || []).find((u) => u.user === user)?.grants.find((g) => g.database === db),
    [overview, user, db],
  );

  useEffect(() => {
    if (!open) return;
    setUser(initial?.user || overview?.users?.[0]?.user || '');
    setDb(initial?.database || overview?.databases?.[0]?.database_name || '');
  }, [open]); // eslint-disable-line react-hooks/exhaustive-deps

  useEffect(() => {
    if (existing) setPriv({ preset: presetOf(existing.privileges, existing.all), custom: existing.privileges });
    else setPriv({ preset: 'all', custom: READ_WRITE });
  }, [existing]);

  const save = useMutation({
    mutationFn: () => api.post('/api/client/databases/grant', { user, database: db, privileges: resolvePrivileges(priv) }),
    onSuccess: (r) => { toast.success(r.message); onDone(); onOpenChange(false); },
    onError: (e) => toast.error(e.message),
  });
  const revoke = useMutation({
    mutationFn: () => api.post('/api/client/databases/revoke', { user, database: db }),
    onSuccess: (r) => { toast.success(r.message); onDone(); onOpenChange(false); },
    onError: (e) => toast.error(e.message),
  });

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="sm:max-w-lg">
        <DialogHeader>
          <DialogTitle>{existing ? 'Change access' : 'Give a user access'}</DialogTitle>
          <DialogDescription>A user can reach several databases, each with its own privileges.</DialogDescription>
        </DialogHeader>
        <form onSubmit={(e) => { e.preventDefault(); save.mutate(); }} className="space-y-4">
          <div className="grid gap-3 sm:grid-cols-2">
            <div className="min-w-0 space-y-1.5">
              <Label>User</Label>
              <Select value={user} onValueChange={setUser} disabled={!!initial?.user}>
                <SelectTrigger className="font-mono"><SelectValue placeholder="Pick a user" /></SelectTrigger>
                <SelectContent>{(overview?.users || []).map((u) => <SelectItem key={u.user} value={u.user} className="font-mono">{u.user}</SelectItem>)}</SelectContent>
              </Select>
            </div>
            <div className="min-w-0 space-y-1.5">
              <Label>Database</Label>
              <Select value={db} onValueChange={setDb} disabled={!!initial?.database}>
                <SelectTrigger className="font-mono"><SelectValue placeholder="Pick a database" /></SelectTrigger>
                <SelectContent>{(overview?.databases || []).map((d) => <SelectItem key={d.database_name} value={d.database_name} className="font-mono">{d.database_name}</SelectItem>)}</SelectContent>
              </Select>
            </div>
          </div>
          <div className="space-y-1.5">
            <Label>Privileges</Label>
            <PrivilegePicker privileges={overview?.privileges || []} value={priv} onChange={setPriv} />
          </div>
          <DialogFooter className="gap-2 pt-2 sm:justify-between">
            {existing ? (
              <Button type="button" variant="ghost" className="text-destructive hover:text-destructive" onClick={() => revoke.mutate()} disabled={revoke.isPending}>
                <Trash2 />Remove access
              </Button>
            ) : <span />}
            <div className="flex gap-2">
              <Button type="button" variant="outline" onClick={() => onOpenChange(false)}>Cancel</Button>
              <Button type="submit" disabled={!user || !db || save.isPending || (priv.preset === 'custom' && !priv.custom.length)}>
                {save.isPending && <Loader2 className="animate-spin" />}Save access
              </Button>
            </div>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}

function NewDatabaseDialog({ open, onOpenChange, overview, prefix, onDone }) {
  const [name, setName] = useState('');
  const [withUser, setWithUser] = useState(false);
  const [userMode, setUserMode] = useState('new');
  const [existingUser, setExistingUser] = useState('');
  const [newUser, setNewUser] = useState('');
  const [password, setPassword] = useState('');
  const [priv, setPriv] = useState({ preset: 'all', custom: READ_WRITE });
  const users = overview?.users || [];

  useEffect(() => {
    if (open) {
      setName(''); setWithUser(false); setUserMode(users.length ? 'existing' : 'new');
      setExistingUser(users[0]?.user || ''); setNewUser(''); setPassword('');
      setPriv({ preset: 'all', custom: READ_WRITE });
    }
  }, [open]); // eslint-disable-line react-hooks/exhaustive-deps

  const create = useMutation({
    mutationFn: () => {
      const body = { database_name: name };
      if (withUser) {
        body.database_user = userMode === 'existing' ? existingUser : (newUser || name);
        if (userMode === 'new') body.password = password;
        body.privileges = resolvePrivileges(priv);
      }
      return api.post('/api/client/databases', body);
    },
    onSuccess: (r) => { toast.success(r.message); onDone(); onOpenChange(false); },
    onError: (e) => toast.error(e.message, { duration: 8000 }),
  });

  const needsPassword = withUser && userMode === 'new';
  const valid = name && (!withUser || (userMode === 'existing' ? existingUser : password.length >= 8));
  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="sm:max-w-lg">
        <DialogHeader>
          <DialogTitle>New database</DialogTitle>
          <DialogDescription>Names start with <span className="font-mono">{prefix}</span>. Users can be added now or any time later.</DialogDescription>
        </DialogHeader>
        <form onSubmit={(e) => { e.preventDefault(); create.mutate(); }} className="space-y-4">
          <div className="space-y-1.5">
            <Label htmlFor="db-name">Database name</Label>
            <InputGroup id="db-name" prefix={prefix} value={name} onChange={(e) => setName(ident(e.target.value))} inputClassName="font-mono" placeholder="shop" required autoFocus />
          </div>
          <label className="flex cursor-pointer items-center justify-between gap-3 rounded-md border p-3">
            <span>
              <span className="block text-sm font-medium">Give a user access now</span>
              <span className="block text-xs text-muted-foreground">Skip this to create an empty database and assign users later.</span>
            </span>
            <Switch checked={withUser} onCheckedChange={setWithUser} />
          </label>
          {withUser && (
            <div className="space-y-4 rounded-md border bg-muted/20 p-3">
              {users.length > 0 && (
                <SegmentedControl value={userMode} onChange={setUserMode} options={[{ value: 'existing', label: 'Existing user' }, { value: 'new', label: 'New user' }]} />
              )}
              {userMode === 'existing' ? (
                <Select value={existingUser} onValueChange={setExistingUser}>
                  <SelectTrigger className="font-mono"><SelectValue /></SelectTrigger>
                  <SelectContent>{users.map((u) => <SelectItem key={u.user} value={u.user} className="font-mono">{u.user}</SelectItem>)}</SelectContent>
                </Select>
              ) : (
                <>
                  <div className="space-y-1.5">
                    <Label htmlFor="db-user">User name</Label>
                    <InputGroup id="db-user" prefix={prefix} value={newUser} onChange={(e) => setNewUser(ident(e.target.value))} inputClassName="font-mono" placeholder={name || 'app'} />
                  </div>
                  <div className="space-y-1.5">
                    <Label htmlFor="db-pass">Password</Label>
                    <PasswordInput id="db-pass" value={password} onChange={setPassword} required={needsPassword} />
                  </div>
                </>
              )}
              <div className="space-y-1.5">
                <Label>Privileges</Label>
                <PrivilegePicker privileges={overview?.privileges || []} value={priv} onChange={setPriv} />
              </div>
            </div>
          )}
          <DialogFooter className="pt-1">
            <Button type="button" variant="outline" onClick={() => onOpenChange(false)}>Cancel</Button>
            <Button type="submit" disabled={!valid || create.isPending}>{create.isPending && <Loader2 className="animate-spin" />}Create database</Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}

function UserDialog({ open, onOpenChange, prefix, user, onDone }) {
  const [name, setName] = useState('');
  const [password, setPassword] = useState('');
  useEffect(() => { if (open) { setName(''); setPassword(''); } }, [open]);
  const save = useMutation({
    mutationFn: () => (user
      ? api.post('/api/client/databases/users/password', { user, password })
      : api.post('/api/client/databases/users', { user: name, password })),
    onSuccess: (r) => { toast.success(r.message); onDone(); onOpenChange(false); },
    onError: (e) => toast.error(e.message),
  });
  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="sm:max-w-md">
        <DialogHeader>
          <DialogTitle>{user ? `New password for ${user}` : 'New database user'}</DialogTitle>
          <DialogDescription>{user ? 'Apps using this user need the new password too.' : 'The user has no access until you add it to a database.'}</DialogDescription>
        </DialogHeader>
        <form onSubmit={(e) => { e.preventDefault(); save.mutate(); }} className="space-y-4">
          {!user && (
            <div className="space-y-1.5">
              <Label htmlFor="u-name">User name</Label>
              <InputGroup id="u-name" prefix={prefix} value={name} onChange={(e) => setName(ident(e.target.value))} inputClassName="font-mono" placeholder="app" required autoFocus />
            </div>
          )}
          <div className="space-y-1.5">
            <Label htmlFor="u-pass">Password</Label>
            <PasswordInput id="u-pass" value={password} onChange={setPassword} required />
          </div>
          <DialogFooter className="pt-1">
            <Button type="button" variant="outline" onClick={() => onOpenChange(false)}>Cancel</Button>
            <Button type="submit" disabled={(!user && !name) || password.length < 8 || save.isPending}>{save.isPending && <Loader2 className="animate-spin" />}{user ? 'Change password' : 'Create user'}</Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}

function GrantBadge({ grant, label, onClick }) {
  return (
    <button type="button" onClick={onClick} className="inline-flex max-w-full items-center gap-1.5 rounded-md border bg-muted/30 px-2 py-1 text-xs transition-colors hover:border-primary/40 hover:bg-primary/5">
      <span className="truncate font-mono">{label}</span>
      <span className={cn('shrink-0 rounded px-1 text-[10px] font-medium', presetOf(grant.privileges, grant.all) === 'all' ? 'bg-primary/15 text-primary' : 'bg-muted text-muted-foreground')}>{grantLabel(grant)}</span>
    </button>
  );
}

export default function ClientDatabasesPage({ username }) {
  const qc = useQueryClient();
  const [view, setView] = useState('databases');
  const [newDb, setNewDb] = useState(false);
  const [userDialog, setUserDialog] = useState(null); // {} new, {user} password
  const [grant, setGrant] = useState(null);
  const [confirm, setConfirm] = useState(null);

  const q = useQuery({ queryKey: ['client', 'databases'], queryFn: () => api.get('/api/client/databases').then((r) => ({ ...r.overview, db_host: r.db_host })) });
  const ov = q.data;
  const prefix = ov?.prefix || `${username}_`;
  const refresh = () => qc.invalidateQueries({ queryKey: ['client'] });
  const dbs = ov?.databases || [];
  const users = ov?.users || [];
  const atLimit = ov?.limit > 0 && dbs.length >= ov.limit;

  return (
    <div className="space-y-6">
      <PageHeader
        title="Databases"
        description="MySQL / MariaDB databases and the users that can reach them. Give each app its own user with only the access it needs."
        actions={
          <>
            <Button variant="outline" onClick={() => openPhpMyAdmin(api)}><ExternalLink />phpMyAdmin</Button>
            <Button variant="outline" onClick={() => setUserDialog({})}><UserPlus />New user</Button>
            <Button onClick={() => setNewDb(true)} disabled={atLimit} title={atLimit ? 'Your plan limit is reached' : undefined}><Plus />New database</Button>
          </>
        }
      />

      <div className="grid gap-4 xl:grid-cols-[minmax(0,1fr)_20rem]">
        <div className="min-w-0 space-y-3">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <SegmentedControl
              size="md"
              value={view}
              onChange={setView}
              options={[{ value: 'databases', label: `Databases (${dbs.length})` }, { value: 'users', label: `Users (${users.length})` }]}
            />
            {ov && <span className="text-xs text-muted-foreground">{ov.limit > 0 ? `${dbs.length} of ${ov.limit} databases on your plan` : `${dbs.length} databases · no plan limit`}</span>}
          </div>

          {q.isLoading ? <Skeleton className="h-48" /> : view === 'databases' ? (
            !dbs.length ? (
              <EmptyState icon={Database} title="No databases yet" description="Create one for WordPress, Laravel or any app that needs MySQL." action={<Button size="sm" onClick={() => setNewDb(true)}><Plus />New database</Button>} />
            ) : (
              <Card className="divide-y">
                {dbs.map((db) => (
                  <div key={db.database_name} className="flex flex-col gap-3 p-4 sm:flex-row sm:items-start">
                    <div className="flex min-w-0 flex-1 items-start gap-3">
                      <div className="flex h-10 w-10 shrink-0 items-center justify-center rounded-lg border bg-muted/40"><Database className="h-5 w-5 text-muted-foreground" /></div>
                      <div className="min-w-0 flex-1 space-y-2">
                        <div>
                          <p className="flex items-center gap-1 font-mono text-sm font-medium">{db.database_name}<CopyButton value={db.database_name} label="Copy name" className="h-6 w-6" /></p>
                          <p className="text-xs text-muted-foreground">{Number(db.size_mb || 0).toFixed(2)} MB · {db.tables} {db.tables === 1 ? 'table' : 'tables'}</p>
                        </div>
                        <div className="flex flex-wrap gap-1.5">
                          {db.grants.length ? db.grants.map((g) => (
                            <GrantBadge key={g.user} grant={g} label={g.user} onClick={() => setGrant({ user: g.user, database: db.database_name })} />
                          )) : <span className="text-xs text-muted-foreground">No users yet — only your account can reach it (phpMyAdmin).</span>}
                        </div>
                      </div>
                    </div>
                    <div className="flex items-center gap-1 sm:pt-1">
                      <Button size="sm" variant="outline" onClick={() => setGrant({ database: db.database_name })} disabled={!users.length} title={!users.length ? 'Create a user first' : undefined}><UserPlus />Add user</Button>
                      <DropdownMenu>
                        <DropdownMenuTrigger asChild><Button variant="ghost" size="icon" className="h-8 w-8" aria-label="More"><MoreHorizontal className="h-4 w-4" /></Button></DropdownMenuTrigger>
                        <DropdownMenuContent align="end">
                          <DropdownMenuItem onSelect={() => openPhpMyAdmin(api)}><ExternalLink />Open in phpMyAdmin</DropdownMenuItem>
                          <DropdownMenuSeparator />
                          <DropdownMenuItem className="text-destructive focus:text-destructive" onSelect={() => setConfirm({ kind: 'db', name: db.database_name })}><Trash2 />Delete database</DropdownMenuItem>
                        </DropdownMenuContent>
                      </DropdownMenu>
                    </div>
                  </div>
                ))}
              </Card>
            )
          ) : !users.length ? (
            <EmptyState icon={Users} title="No database users" description="Create a user, then give it access to one or more databases." action={<Button size="sm" onClick={() => setUserDialog({})}><UserPlus />New user</Button>} />
          ) : (
            <Card className="divide-y">
              {users.map((u) => (
                <div key={u.user} className="flex flex-col gap-3 p-4 sm:flex-row sm:items-start">
                  <div className="flex min-w-0 flex-1 items-start gap-3">
                    <div className="flex h-10 w-10 shrink-0 items-center justify-center rounded-lg border bg-muted/40"><Users className="h-5 w-5 text-muted-foreground" /></div>
                    <div className="min-w-0 flex-1 space-y-2">
                      <p className="flex items-center gap-1 font-mono text-sm font-medium">{u.user}<CopyButton value={u.user} label="Copy user" className="h-6 w-6" /></p>
                      <div className="flex flex-wrap gap-1.5">
                        {u.grants.length ? u.grants.map((g) => (
                          <GrantBadge key={g.database} grant={g} label={g.database} onClick={() => setGrant({ user: u.user, database: g.database })} />
                        )) : <span className="text-xs text-muted-foreground">No database access yet.</span>}
                      </div>
                    </div>
                  </div>
                  <div className="flex items-center gap-1 sm:pt-1">
                    <Button size="sm" variant="outline" onClick={() => setGrant({ user: u.user })} disabled={!dbs.length}><ShieldCheck />Add to database</Button>
                    <DropdownMenu>
                      <DropdownMenuTrigger asChild><Button variant="ghost" size="icon" className="h-8 w-8" aria-label="More"><MoreHorizontal className="h-4 w-4" /></Button></DropdownMenuTrigger>
                      <DropdownMenuContent align="end">
                        <DropdownMenuItem onSelect={() => setUserDialog({ user: u.user })}><KeyRound />Change password</DropdownMenuItem>
                        <DropdownMenuSeparator />
                        <DropdownMenuItem className="text-destructive focus:text-destructive" onSelect={() => setConfirm({ kind: 'user', name: u.user })}><Trash2 />Delete user</DropdownMenuItem>
                      </DropdownMenuContent>
                    </DropdownMenu>
                  </div>
                </div>
              ))}
            </Card>
          )}
        </div>

        <Card className="h-fit">
          <CardHeader className="pb-1"><CardTitle className="text-base">Connect from your app</CardTitle></CardHeader>
          <CardContent className="divide-y">
            <DetailRow label="Host" value={ov?.db_host || 'localhost'} />
            <DetailRow label="Port" value="3306" />
            <DetailRow label="Name prefix" value={prefix} />
            <p className="pt-3 text-xs text-muted-foreground">{ov?.db_host && ov.db_host !== 'localhost' ? <>Your sites run on several servers that share one database server: always use this address, not localhost.</> : <>Use <span className="font-mono">127.0.0.1</span> instead of localhost if your app insists on TCP.</>} phpMyAdmin signs you in with your account and sees every database.</p>
          </CardContent>
        </Card>
      </div>

      <NewDatabaseDialog open={newDb} onOpenChange={setNewDb} overview={ov} prefix={prefix} onDone={refresh} />
      <UserDialog open={!!userDialog} onOpenChange={(o) => !o && setUserDialog(null)} prefix={prefix} user={userDialog?.user} onDone={refresh} />
      <GrantDialog open={!!grant} onOpenChange={(o) => !o && setGrant(null)} overview={ov} initial={grant} onDone={refresh} />
      <ConfirmDialog
        open={!!confirm}
        onOpenChange={(v) => !v && setConfirm(null)}
        title={confirm?.kind === 'db' ? `Delete ${confirm?.name}?` : `Delete user ${confirm?.name}?`}
        description={confirm?.kind === 'db' ? 'All tables and data in it are deleted permanently.' : 'Apps that sign in with this user stop working. Databases are not touched.'}
        confirmText={confirm?.kind === 'db' ? confirm?.name : undefined}
        actionLabel={confirm?.kind === 'db' ? 'Delete database' : 'Delete user'}
        onConfirm={async () => {
          try {
            const r = confirm.kind === 'db'
              ? await api.post('/api/client/databases/delete', { database_name: confirm.name })
              : await api.post('/api/client/databases/users/delete', { user: confirm.name });
            toast.success(r.message);
            refresh();
          } catch (e) { toast.error(e.message); }
          setConfirm(null);
        }}
      />
    </div>
  );
}
