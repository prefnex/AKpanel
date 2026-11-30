import { useEffect, useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { toast } from 'sonner';
import { AlertTriangle, KeyRound, Loader2, Save, Terminal } from 'lucide-react';
import { Button } from '@/components/ui/button';
import { Badge } from '@/components/ui/badge';
import { Card } from '@/components/ui/card';
import { Input } from '@/components/ui/input';
import { Label } from '@/components/ui/label';
import { Skeleton } from '@/components/ui/skeleton';
import { Switch } from '@/components/ui/switch';
import { Textarea } from '@/components/ui/textarea';
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select';
import PageHeader from '@/components/app/PageHeader';
import { api } from '@/lib/api';

export default function SSHPage() {
  const qc = useQueryClient();
  const q = useQuery({ queryKey: ['security', 'ssh'], queryFn: () => api.get('/api/security/ssh').then((r) => r.data) });
  const [s, setS] = useState(null);
  const [keys, setKeys] = useState('');
  useEffect(() => { if (q.data) { setS(q.data.settings); setKeys((q.data.keys || []).join('\n')); } }, [q.data]);
  const refresh = () => qc.invalidateQueries({ queryKey: ['security'] });
  const save = useMutation({
    mutationFn: () => api.post('/api/security/ssh', s),
    onSuccess: (r) => { toast.success(r.message, { duration: 10000 }); refresh(); },
    onError: (e) => toast.error(e.message, { duration: 15000 }),
  });
  const saveKeys = useMutation({
    mutationFn: () => api.post('/api/security/ssh/keys', { keys: keys.split('\n') }),
    onSuccess: (r) => { toast.success(r.message); refresh(); },
    onError: (e) => toast.error(e.message, { duration: 10000 }),
  });
  if (q.isLoading || !s) return <Skeleton className="h-96" />;
  const set = (k) => (v) => setS((x) => ({ ...x, [k]: v }));
  const portChanging = s.port !== q.data.settings.port;

  return (
    <div className="space-y-6">
      <PageHeader title="SSH" description="How the server accepts SSH sign-ins. Every change is tested before it is kept: the new port must really answer before the old one closes, and key-only sign-in needs a key for root first." />
      <Card className="space-y-5 p-5">
        <div className="flex flex-wrap items-center gap-2 text-sm">
          <Terminal className="h-4 w-4" />Listening on {(s.listening || []).map((p) => <Badge key={p} variant="outline" className="font-mono">{p}</Badge>)}
          {s.socket_activated && <span className="text-xs text-muted-foreground">(started by systemd's ssh.socket)</span>}
        </div>
        <div className="grid gap-5 sm:grid-cols-2 lg:grid-cols-4">
          <div className="space-y-1.5">
            <Label htmlFor="ssh-port">Port</Label>
            <Input id="ssh-port" type="number" value={s.port} onChange={(e) => set('port')(Number(e.target.value))} className="w-32 font-mono" />
          </div>
          <div className="space-y-1.5">
            <Label>Root sign-in</Label>
            <Select value={s.permit_root_login} onValueChange={set('permit_root_login')}>
              <SelectTrigger><SelectValue /></SelectTrigger>
              <SelectContent>
                <SelectItem value="yes">Password or key</SelectItem>
                <SelectItem value="prohibit-password" disabled={!s.root_has_keys}>Key only{!s.root_has_keys ? ' (add a key first)' : ''}</SelectItem>
                <SelectItem value="no">Not allowed</SelectItem>
              </SelectContent>
            </Select>
          </div>
          <div className="space-y-1.5">
            <Label htmlFor="ssh-tries">Attempts per connection</Label>
            <Input id="ssh-tries" type="number" value={s.max_auth_tries} onChange={(e) => set('max_auth_tries')(Number(e.target.value))} className="w-24" />
          </div>
          <div className="space-y-1.5">
            <Label htmlFor="ssh-grace">Time to sign in</Label>
            <div className="flex items-center gap-2"><Input id="ssh-grace" type="number" value={s.login_grace_time} onChange={(e) => set('login_grace_time')(Number(e.target.value))} className="w-24" /><span className="text-xs text-muted-foreground">seconds</span></div>
          </div>
        </div>
        <label className="flex items-start justify-between gap-4 rounded-md border p-3">
          <span className="text-sm"><span className="font-medium">Password sign-in</span><span className="block text-xs text-muted-foreground">Turn off to accept SSH keys only — the best protection against password guessing. Hosting accounts with SSH access then need keys too.</span></span>
          <Switch checked={s.password_authentication} disabled={!s.root_has_keys && s.password_authentication} onCheckedChange={set('password_authentication')} />
        </label>
        {portChanging && (
          <p className="flex items-start gap-2 rounded-md border border-warning/40 bg-warning/10 p-3 text-sm">
            <AlertTriangle className="mt-0.5 h-4 w-4 shrink-0 text-warning" />
            The firewall opens port {s.port} first, SSH moves there, and port {q.data.settings.port} is closed only after {s.port} answers. Remember to connect with <span className="font-mono">ssh -p {s.port}</span>, and open the port at your cloud provider's firewall if it has one.
          </p>
        )}
        <div className="flex justify-end"><Button onClick={() => save.mutate()} disabled={save.isPending}>{save.isPending ? <Loader2 className="animate-spin" /> : <Save />}Apply</Button></div>
      </Card>

      <Card className="space-y-3 p-5">
        <p className="flex items-center gap-2 font-medium"><KeyRound className="h-4 w-4" />Root's SSH keys</p>
        <p className="text-sm text-muted-foreground">One public key per line (the content of id_ed25519.pub or id_rsa.pub on your computer).</p>
        <Textarea value={keys} onChange={(e) => setKeys(e.target.value)} rows={5} className="font-mono text-[11px]" placeholder="ssh-ed25519 AAAA… you@laptop" spellCheck={false} />
        <div className="flex justify-end"><Button variant="outline" onClick={() => saveKeys.mutate()} disabled={saveKeys.isPending}>{saveKeys.isPending ? <Loader2 className="animate-spin" /> : <Save />}Save keys</Button></div>
      </Card>
    </div>
  );
}
