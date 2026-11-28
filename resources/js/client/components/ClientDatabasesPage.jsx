import { useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { toast } from 'sonner';
import { Database, ExternalLink, Loader2, Plus, Trash2, User } from 'lucide-react';
import { Button } from '@/components/ui/button';
import { Badge } from '@/components/ui/badge';
import { Card, CardContent, CardHeader, CardTitle } from '@/components/ui/card';
import { Input } from '@/components/ui/input';
import { Label } from '@/components/ui/label';
import { Skeleton } from '@/components/ui/skeleton';
import {
  Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle,
} from '@/components/ui/dialog';
import PageHeader from '@/components/app/PageHeader';
import EmptyState from '@/components/app/EmptyState';
import ConfirmDialog from '@/components/app/ConfirmDialog';
import { api } from '@/lib/api';
import { CopyButton, DetailRow, PasswordInput, openPhpMyAdmin } from './clientUI';

const ident = (s) => s.replace(/[^A-Za-z0-9_]/g, '').slice(0, 32);

export default function ClientDatabasesPage({ username }) {
  const qc = useQueryClient();
  const [adding, setAdding] = useState(false);
  const [name, setName] = useState('');
  const [user, setUser] = useState('');
  const [password, setPassword] = useState('');
  const [deleting, setDeleting] = useState(null);

  const dbs = useQuery({ queryKey: ['client', 'databases'], queryFn: () => api.get('/api/client/databases').then((r) => r.data || []) });
  const create = useMutation({
    mutationFn: () => api.post('/api/client/databases', { database_name: name.trim(), database_user: user.trim() || name.trim(), password }),
    onSuccess: (r) => {
      toast.success(r.message);
      setAdding(false);
      setName(''); setUser(''); setPassword('');
      qc.invalidateQueries({ queryKey: ['client'] });
    },
    onError: (e) => toast.error(e.message),
  });

  return (
    <div className="space-y-6">
      <PageHeader
        title="Databases"
        description="MySQL / MariaDB databases for your sites. Every database gets its own user."
        actions={
          <>
            <Button variant="outline" onClick={() => openPhpMyAdmin(api)}><ExternalLink />phpMyAdmin</Button>
            <Button onClick={() => setAdding(true)}><Plus />New database</Button>
          </>
        }
      />

      <div className="grid gap-4 lg:grid-cols-[1fr_20rem]">
        <div>
          {dbs.isLoading ? <Skeleton className="h-40" /> : !(dbs.data || []).length ? (
            <EmptyState icon={Database} title="No databases yet" description="Create one for WordPress, Laravel or any app that needs MySQL." action={<Button size="sm" onClick={() => setAdding(true)}><Plus />New database</Button>} />
          ) : (
            <Card className="divide-y">
              {dbs.data.map((db) => (
                <div key={db.database_name} className="flex items-center gap-3 p-4">
                  <div className="flex h-10 w-10 shrink-0 items-center justify-center rounded-lg border bg-muted/40"><Database className="h-5 w-5 text-muted-foreground" /></div>
                  <div className="min-w-0 flex-1">
                    <p className="flex items-center gap-1 font-mono text-sm font-medium">{db.database_name}<CopyButton value={db.database_name} label="Copy name" className="h-6 w-6" /></p>
                    <p className="flex items-center gap-1 text-xs text-muted-foreground">
                      <User className="h-3 w-3" /><span className="font-mono">{db.database_user || (db.users || [])[0] || `${username}_user`}</span>
                      {db.size_mb ? <> · {Number(db.size_mb).toFixed(1)} MB</> : null}
                    </p>
                  </div>
                  <Badge variant="muted" className="hidden font-mono sm:inline-flex">{db.charset || 'utf8mb4'}</Badge>
                  <Button variant="ghost" size="icon" className="h-8 w-8 text-muted-foreground hover:text-destructive" onClick={() => setDeleting(db)} aria-label="Delete"><Trash2 className="h-4 w-4" /></Button>
                </div>
              ))}
            </Card>
          )}
        </div>
        <Card className="h-fit">
          <CardHeader className="pb-1"><CardTitle className="text-base">Connect from your app</CardTitle></CardHeader>
          <CardContent className="divide-y">
            <DetailRow label="Host" value="localhost" />
            <DetailRow label="Port" value="3306" />
            <DetailRow label="Name prefix" value={`${username}_`} />
            <p className="pt-3 text-xs text-muted-foreground">Use <span className="font-mono">127.0.0.1</span> instead of localhost if your app insists on TCP.</p>
          </CardContent>
        </Card>
      </div>

      <Dialog open={adding} onOpenChange={setAdding}>
        <DialogContent className="sm:max-w-md">
          <DialogHeader>
            <DialogTitle>New database</DialogTitle>
            <DialogDescription>Names get your account prefix automatically. Save the password — it is not shown again.</DialogDescription>
          </DialogHeader>
          <form onSubmit={(e) => { e.preventDefault(); create.mutate(); }} className="space-y-3">
            <div className="space-y-1.5">
              <Label htmlFor="db-name">Database name</Label>
              <div className="flex items-center rounded-md border focus-within:ring-1 focus-within:ring-ring">
                <span className="pl-3 font-mono text-sm text-muted-foreground">{username}_</span>
                <input id="db-name" value={name} onChange={(e) => setName(ident(e.target.value))} className="h-9 min-w-0 flex-1 bg-transparent pr-3 font-mono text-sm outline-none" placeholder="shop" required autoFocus />
              </div>
            </div>
            <div className="space-y-1.5">
              <Label htmlFor="db-user">User</Label>
              <div className="flex items-center rounded-md border focus-within:ring-1 focus-within:ring-ring">
                <span className="pl-3 font-mono text-sm text-muted-foreground">{username}_</span>
                <input id="db-user" value={user} onChange={(e) => setUser(ident(e.target.value))} className="h-9 min-w-0 flex-1 bg-transparent pr-3 font-mono text-sm outline-none" placeholder={name || 'same as the database'} />
              </div>
            </div>
            <div className="space-y-1.5">
              <Label htmlFor="db-pass">Password</Label>
              <PasswordInput id="db-pass" value={password} onChange={setPassword} required />
            </div>
            <DialogFooter className="pt-2">
              <Button type="button" variant="outline" onClick={() => setAdding(false)}>Cancel</Button>
              <Button type="submit" disabled={create.isPending || !name || password.length < 8}>{create.isPending && <Loader2 className="animate-spin" />}Create database</Button>
            </DialogFooter>
          </form>
        </DialogContent>
      </Dialog>

      <ConfirmDialog
        open={!!deleting}
        onOpenChange={(v) => !v && setDeleting(null)}
        title={`Delete ${deleting?.database_name}?`}
        description="All tables and data in it are deleted permanently."
        confirmText={deleting?.database_name}
        actionLabel="Delete database"
        onConfirm={async () => {
          try { const r = await api.post('/api/client/databases/delete', { database_name: deleting.database_name }); toast.success(r.message); qc.invalidateQueries({ queryKey: ['client'] }); } catch (e) { toast.error(e.message); }
          setDeleting(null);
        }}
      />
    </div>
  );
}
