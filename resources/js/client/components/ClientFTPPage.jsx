import { useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { toast } from 'sonner';
import { FolderOpen, Loader2, Plus, Server, ShieldAlert, ShieldCheck, Trash2 } from 'lucide-react';
import { Button } from '@/components/ui/button';
import { Badge } from '@/components/ui/badge';
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from '@/components/ui/card';
import { Input } from '@/components/ui/input';
import { Label } from '@/components/ui/label';
import { Skeleton } from '@/components/ui/skeleton';
import {
  Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle,
} from '@/components/ui/dialog';
import PageHeader from '@/components/app/PageHeader';
import ConfirmDialog from '@/components/app/ConfirmDialog';
import { api } from '@/lib/api';
import { CopyButton, DetailRow, PasswordInput } from './clientUI';

export default function ClientFTPPage({ username, serverIP }) {
  const qc = useQueryClient();
  const [adding, setAdding] = useState(false);
  const [form, setForm] = useState({ user: '', password: '', dir: '', quota: 1024 });
  const [deleting, setDeleting] = useState(null);

  const q = useQuery({ queryKey: ['client', 'ftp'], queryFn: () => api.get('/api/client/ftp') });
  const users = q.data?.data || q.data?.ftp_users || [];
  const server = q.data?.server || {};
  const host = server.host || serverIP || '';

  const create = useMutation({
    mutationFn: () => api.post('/api/client/ftp/create', { ftp_user: form.user.trim(), password: form.password, sub_dir: form.dir.trim(), quota_mb: Number(form.quota) || 0 }),
    onSuccess: (r) => { toast.success(r.message || 'FTP account created'); setAdding(false); setForm({ user: '', password: '', dir: '', quota: 1024 }); qc.invalidateQueries({ queryKey: ['client'] }); },
    onError: (e) => toast.error(e.message),
  });

  return (
    <div className="space-y-6">
      <PageHeader
        title="FTP accounts"
        description="Upload files with FileZilla, WinSCP or any FTP client. Extra accounts can be limited to one folder and a size quota."
        actions={<Button onClick={() => setAdding(true)}><Plus />New FTP account</Button>}
      />

      <div className="grid gap-4 lg:grid-cols-[1fr_20rem]">
        <Card>
          {q.isLoading ? <div className="p-4"><Skeleton className="h-28" /></div> : (
            <div className="divide-y">
              {users.map((u) => (
                <div key={u.username} className="flex items-center gap-3 p-4">
                  <div className="flex h-10 w-10 shrink-0 items-center justify-center rounded-lg border bg-muted/40"><Server className="h-5 w-5 text-muted-foreground" /></div>
                  <div className="min-w-0 flex-1">
                    <p className="flex items-center gap-1.5 font-mono text-sm font-medium">
                      {u.username}<CopyButton value={u.username} label="Copy username" className="h-6 w-6" />
                      {u.is_primary && <Badge variant="info" className="font-sans">Main account</Badge>}
                    </p>
                    <p className="flex items-center gap-1 truncate text-xs text-muted-foreground"><FolderOpen className="h-3 w-3 shrink-0" /><span className="truncate font-mono">{u.home_dir}</span></p>
                  </div>
                  <span className="hidden text-xs text-muted-foreground sm:block">{u.is_primary ? 'Account password' : u.quota_mb ? `${u.quota_mb.toLocaleString()} MB quota` : 'No quota'}</span>
                  {!u.is_primary && (
                    <Button variant="ghost" size="icon" className="h-8 w-8 text-muted-foreground hover:text-destructive" onClick={() => setDeleting(u)} aria-label="Delete"><Trash2 className="h-4 w-4" /></Button>
                  )}
                </div>
              ))}
            </div>
          )}
        </Card>

        <Card className="h-fit">
          <CardHeader className="pb-1">
            <CardTitle className="text-base">Connection</CardTitle>
            <CardDescription>
              {server.tls_enabled
                ? <span className="flex items-center gap-1 text-success"><ShieldCheck className="h-3.5 w-3.5" />Encrypted FTP (explicit TLS) available</span>
                : <span className="flex items-center gap-1 text-warning"><ShieldAlert className="h-3.5 w-3.5" />TLS not available — plain FTP only</span>}
            </CardDescription>
          </CardHeader>
          <CardContent className="divide-y">
            <DetailRow label="Host" value={host} />
            <DetailRow label="Port" value={String(server.port || 21)} />
            <DetailRow label="Protocol" value={server.tls_enabled ? 'FTP over TLS (explicit)' : 'FTP'} copy={false} mono={false} />
            <DetailRow label="Passive ports" value={`${server.passive_min || 30000}–${server.passive_max || 30009}`} copy={false} />
            <p className="pt-3 text-xs text-muted-foreground">The main account signs in with your panel password ({username}).</p>
          </CardContent>
        </Card>
      </div>

      <Dialog open={adding} onOpenChange={setAdding}>
        <DialogContent className="sm:max-w-md">
          <DialogHeader>
            <DialogTitle>New FTP account</DialogTitle>
            <DialogDescription>Good for a developer or a single site: the account sees only its folder.</DialogDescription>
          </DialogHeader>
          <form onSubmit={(e) => { e.preventDefault(); create.mutate(); }} className="space-y-3">
            <div className="space-y-1.5">
              <Label htmlFor="ftp-user">Username</Label>
              <div className="flex items-center rounded-md border focus-within:ring-1 focus-within:ring-ring">
                <span className="pl-3 font-mono text-sm text-muted-foreground">{username}_</span>
                <input id="ftp-user" value={form.user} onChange={(e) => setForm({ ...form, user: e.target.value.replace(/[^A-Za-z0-9_.-]/g, '') })} className="h-9 min-w-0 flex-1 bg-transparent pr-3 font-mono text-sm outline-none" placeholder="dev" required autoFocus />
              </div>
            </div>
            <div className="space-y-1.5">
              <Label htmlFor="ftp-pass">Password</Label>
              <PasswordInput id="ftp-pass" value={form.password} onChange={(v) => setForm({ ...form, password: v })} required />
            </div>
            <div className="space-y-1.5">
              <Label htmlFor="ftp-dir">Folder</Label>
              <div className="flex items-center rounded-md border focus-within:ring-1 focus-within:ring-ring">
                <span className="pl-3 font-mono text-xs text-muted-foreground">/home/{username}/</span>
                <input id="ftp-dir" value={form.dir} onChange={(e) => setForm({ ...form, dir: e.target.value })} className="h-9 min-w-0 flex-1 bg-transparent pr-3 font-mono text-sm outline-none" placeholder="domains/example.com/public_html" />
              </div>
              <p className="text-xs text-muted-foreground">Created if it does not exist. Empty = the whole home folder.</p>
            </div>
            <div className="space-y-1.5">
              <Label htmlFor="ftp-quota">Size quota</Label>
              <div className="flex items-center gap-2">
                <Input id="ftp-quota" type="number" min={0} value={form.quota} onChange={(e) => setForm({ ...form, quota: e.target.value })} className="w-32" />
                <span className="text-sm text-muted-foreground">MB (0 = no quota)</span>
              </div>
            </div>
            <DialogFooter className="pt-2">
              <Button type="button" variant="outline" onClick={() => setAdding(false)}>Cancel</Button>
              <Button type="submit" disabled={create.isPending || !form.user || form.password.length < 8}>{create.isPending && <Loader2 className="animate-spin" />}Create account</Button>
            </DialogFooter>
          </form>
        </DialogContent>
      </Dialog>

      <ConfirmDialog
        open={!!deleting}
        onOpenChange={(v) => !v && setDeleting(null)}
        title={`Delete ${deleting?.username}?`}
        description="The account can no longer sign in. Its files stay where they are."
        actionLabel="Delete account"
        onConfirm={async () => {
          try { const r = await api.post('/api/client/ftp/delete', { ftp_user: deleting.username }); toast.success(r.message || 'FTP account deleted'); qc.invalidateQueries({ queryKey: ['client'] }); } catch (e) { toast.error(e.message); }
          setDeleting(null);
        }}
      />
    </div>
  );
}
