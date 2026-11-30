import { useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { toast } from 'sonner';
import { Database, KeyRound, Loader2, Plus, ShieldCheck, Trash2, UserPlus, X } from 'lucide-react';
import { Button } from '@/components/ui/button';
import { Badge } from '@/components/ui/badge';
import { Card } from '@/components/ui/card';
import { InputGroup } from '@/components/ui/input-group';
import { Label } from '@/components/ui/label';
import { Skeleton } from '@/components/ui/skeleton';
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select';
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs';
import {
  Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle,
} from '@/components/ui/dialog';
import PageHeader from '@/components/app/PageHeader';
import EmptyState from '@/components/app/EmptyState';
import ConfirmDialog from '@/components/app/ConfirmDialog';
import { api } from '@/lib/api';
import { CopyButton, PasswordInput, generatePassword } from '../clientUI';

/**
 * EnginePage: databases, users and per-database access for PostgreSQL or MongoDB.
 * cfg: { title, description, base, access: {value: label}, defaultAccess, connection(username), dbActions(db) }
 */
export default function EnginePage({ cfg, username }) {
  const qc = useQueryClient();
  const q = useQuery({ queryKey: ['client', cfg.base], queryFn: () => api.get(`/api/client/${cfg.base}`).then((r) => r.data) });
  const [dialog, setDialog] = useState(null); // {kind: 'db'|'user'|'grant'|'password', ...}
  const [form, setForm] = useState({});
  const [confirm, setConfirm] = useState(null);
  const refresh = () => qc.invalidateQueries({ queryKey: ['client', cfg.base] });
  const op = useMutation({
    mutationFn: ({ path, body }) => api.post(`/api/client/${cfg.base}/${path}`, body),
    onSuccess: (r) => { toast.success(r.message); setDialog(null); refresh(); },
    onError: (e) => toast.error(e.message, { duration: 10000 }),
  });
  const set = (k) => (v) => setForm((f) => ({ ...f, [k]: v }));
  const open = (kind, init = {}) => { setForm({ password: kind === 'password' ? '' : generatePassword(18), access: cfg.defaultAccess, ...init }); setDialog({ kind }); };

  const d = q.data;
  if (q.isLoading) return <Skeleton className="h-64" />;
  if (!d?.installed) {
    return (
      <div className="space-y-6">
        <PageHeader title={cfg.title} description={cfg.description} />
        <EmptyState icon={Database} title={`${cfg.title} is not available on this server`} description="Ask your hosting provider to enable it." />
      </div>
    );
  }
  const dbs = d.databases || [];
  const users = d.users || [];

  return (
    <div className="space-y-6">
      <PageHeader
        title={cfg.title}
        description={cfg.description}
        actions={(
          <>
            {cfg.headerActions?.(d)}
            <Button variant="outline" onClick={() => open('user')}><UserPlus />New user</Button>
            <Button onClick={() => open('db')}><Plus />New database</Button>
          </>
        )}
      />
      <Card className="flex flex-wrap items-center gap-x-6 gap-y-2 p-4 text-sm">
        <span className="text-muted-foreground">Connect from your applications:</span>
        {cfg.connection(username).map(([k, v]) => (
          <span key={k} className="flex items-center gap-1"><span className="text-muted-foreground">{k}</span><span className="font-mono">{v}</span><CopyButton value={v} className="h-6 w-6" /></span>
        ))}
      </Card>

      <Tabs defaultValue="databases">
        <TabsList>
          <TabsTrigger value="databases">Databases ({dbs.length})</TabsTrigger>
          <TabsTrigger value="users">Users ({users.length})</TabsTrigger>
        </TabsList>
        <TabsContent value="databases" className="pt-3">
          {!dbs.length ? <EmptyState icon={Database} title="No databases yet" action={<Button size="sm" onClick={() => open('db')}><Plus />New database</Button>} /> : (
            <Card className="divide-y">
              {dbs.map((db) => (
                <div key={db.name} className="flex flex-col gap-3 p-4 lg:flex-row lg:items-center">
                  <div className="min-w-0 flex-1">
                    <p className="flex items-center gap-2 font-mono text-sm font-medium">{db.name}<span className="font-sans text-xs font-normal text-muted-foreground">{db.size_mb} MB{db.collections != null ? ` · ${db.collections} collections` : ''}</span></p>
                    <div className="mt-1.5 flex flex-wrap gap-1.5">
                      {db.users.length ? db.users.map((u) => (
                        <Badge key={u.user} variant="outline" className="gap-1 py-0 font-mono text-[11px]">
                          {u.user}<span className="font-sans text-muted-foreground">{cfg.access[u.access || u.role] || u.access || u.role}</span>
                          {(u.access || u.role) !== 'owner' && (
                            <button type="button" onClick={() => op.mutate({ path: 'revoke', body: { user: u.user, database: db.name } })} className="ml-0.5 rounded hover:text-destructive" aria-label={`Remove ${u.user} from ${db.name}`}><X className="h-3 w-3" /></button>
                          )}
                        </Badge>
                      )) : <span className="text-xs text-muted-foreground">No users yet</span>}
                    </div>
                  </div>
                  <div className="flex flex-wrap gap-2">
                    {cfg.dbActions?.(db)}
                    <Button size="sm" variant="outline" disabled={!users.length} onClick={() => open('grant', { database: db.name, user: users[0]?.name })}><ShieldCheck />Add user</Button>
                    <Button size="icon" variant="ghost" className="h-8 w-8 text-muted-foreground hover:text-destructive" onClick={() => setConfirm({ path: 'databases-delete', body: { database: db.name }, title: `Delete ${db.name}?`, text: 'All data in it is lost.', confirmText: db.name })} aria-label={`Delete ${db.name}`}><Trash2 className="h-4 w-4" /></Button>
                  </div>
                </div>
              ))}
            </Card>
          )}
        </TabsContent>
        <TabsContent value="users" className="pt-3">
          {!users.length ? <EmptyState icon={UserPlus} title="No users yet" action={<Button size="sm" onClick={() => open('user')}><UserPlus />New user</Button>} /> : (
            <Card className="divide-y">
              {users.map((u) => (
                <div key={u.name} className="flex items-center gap-3 p-4">
                  <div className="min-w-0 flex-1">
                    <p className="font-mono text-sm font-medium">{u.name}</p>
                    <p className="text-xs text-muted-foreground">{(u.databases || (u.roles || []).map((r) => r.db)).join(', ') || 'No databases'}</p>
                  </div>
                  <Button size="sm" variant="outline" onClick={() => open('password', { user: u.name })}><KeyRound />Password</Button>
                  <Button size="icon" variant="ghost" className="h-8 w-8 text-muted-foreground hover:text-destructive" onClick={() => setConfirm({ path: 'users-delete', body: { user: u.name }, title: `Delete ${u.name}?`, text: 'Applications using it stop connecting.' })} aria-label={`Delete ${u.name}`}><Trash2 className="h-4 w-4" /></Button>
                </div>
              ))}
            </Card>
          )}
        </TabsContent>
      </Tabs>

      <Dialog open={!!dialog} onOpenChange={(o) => !o && setDialog(null)}>
        <DialogContent className="sm:max-w-md">
          <DialogHeader>
            <DialogTitle>{{ db: 'New database', user: 'New user', grant: `Give access to ${form.database}`, password: `Password · ${form.user}` }[dialog?.kind]}</DialogTitle>
            <DialogDescription>{dialog?.kind === 'db' ? 'Optionally create a user that owns it.' : dialog?.kind === 'grant' ? 'The user can then connect to this database with the chosen rights.' : ' '}</DialogDescription>
          </DialogHeader>
          <form
            className="space-y-4"
            onSubmit={(e) => {
              e.preventDefault();
              const k = dialog.kind;
              if (k === 'db') op.mutate({ path: 'databases', body: { name: form.name, user: form.user, password: form.password } });
              if (k === 'user') op.mutate({ path: 'users', body: { name: form.name, password: form.password } });
              if (k === 'grant') op.mutate({ path: 'grant', body: { user: form.user, database: form.database, access: form.access } });
              if (k === 'password') op.mutate({ path: 'password', body: { user: form.user, password: form.password } });
            }}
          >
            {(dialog?.kind === 'db' || dialog?.kind === 'user') && (
              <div className="space-y-2">
                <Label htmlFor="eng-name">{dialog.kind === 'db' ? 'Database name' : 'User name'}</Label>
                <InputGroup id="eng-name" value={form.name || ''} onChange={(e) => set('name')(e.target.value.toLowerCase().replace(/[^a-z0-9_]/g, ''))} prefix={`${username}_`} required autoFocus />
              </div>
            )}
            {dialog?.kind === 'db' && (
              <div className="space-y-2">
                <Label htmlFor="eng-owner">Owner user <span className="font-normal text-muted-foreground">(optional, created if new)</span></Label>
                <InputGroup id="eng-owner" value={form.user || ''} onChange={(e) => set('user')(e.target.value.toLowerCase().replace(/[^a-z0-9_]/g, ''))} prefix={`${username}_`} placeholder="none" />
              </div>
            )}
            {dialog?.kind === 'grant' && (
              <>
                <div className="space-y-2">
                  <Label>User</Label>
                  <Select value={form.user} onValueChange={set('user')}>
                    <SelectTrigger><SelectValue /></SelectTrigger>
                    <SelectContent>{users.map((u) => <SelectItem key={u.name} value={u.name}>{u.name}</SelectItem>)}</SelectContent>
                  </Select>
                </div>
                <div className="space-y-2">
                  <Label>Access</Label>
                  <Select value={form.access} onValueChange={set('access')}>
                    <SelectTrigger><SelectValue /></SelectTrigger>
                    <SelectContent>{Object.entries(cfg.access).filter(([k]) => k !== 'owner').map(([k, v]) => <SelectItem key={k} value={k}>{v}</SelectItem>)}</SelectContent>
                  </Select>
                </div>
              </>
            )}
            {(dialog?.kind === 'user' || dialog?.kind === 'password' || (dialog?.kind === 'db' && form.user)) && (
              <div className="space-y-2">
                <Label htmlFor="eng-pass">{dialog.kind === 'password' ? 'New password' : 'Password'}</Label>
                <PasswordInput id="eng-pass" value={form.password || ''} onChange={set('password')} required />
              </div>
            )}
            <DialogFooter>
              <Button type="button" variant="outline" onClick={() => setDialog(null)}>Cancel</Button>
              <Button type="submit" disabled={op.isPending}>{op.isPending && <Loader2 className="animate-spin" />}Save</Button>
            </DialogFooter>
          </form>
        </DialogContent>
      </Dialog>
      <ConfirmDialog
        open={!!confirm}
        onOpenChange={(o) => !o && setConfirm(null)}
        title={confirm?.title}
        description={confirm?.text}
        confirmText={confirm?.confirmText}
        actionLabel="Delete"
        onConfirm={() => { op.mutate({ path: confirm.path, body: confirm.body }); setConfirm(null); }}
      />
    </div>
  );
}
