import { useEffect, useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { toast } from 'sonner';
import { Clock, Globe2, Loader2, Save } from 'lucide-react';
import { Button } from '@/components/ui/button';
import { Card } from '@/components/ui/card';
import { Input } from '@/components/ui/input';
import { Label } from '@/components/ui/label';
import { Skeleton } from '@/components/ui/skeleton';
import { Switch } from '@/components/ui/switch';
import PageHeader from '@/components/app/PageHeader';
import { api } from '@/lib/api';
import { AllowlistEditor, HistoryCard, SessionsCard, TwoFactorCard } from './shared';

function NumberField({ id, label, value, onChange, suffix, hint }) {
  return (
    <div className="space-y-1.5">
      <Label htmlFor={id}>{label}</Label>
      <div className="flex items-center gap-2">
        <Input id={id} type="number" value={value} onChange={(e) => onChange(Number(e.target.value))} className="w-28" />
        <span className="text-xs text-muted-foreground">{suffix}</span>
      </div>
      {hint && <p className="text-xs text-muted-foreground">{hint}</p>}
    </div>
  );
}

export default function PanelAccessPage() {
  const qc = useQueryClient();
  const q = useQuery({ queryKey: ['security', 'panel'], queryFn: () => api.get('/api/security/panel').then((r) => r.data) });
  const [s, setS] = useState(null);
  useEffect(() => { if (q.data) setS({ ...q.data.settings, admin_allowlist: q.data.settings.admin_allowlist || [] }); }, [q.data]);
  const refresh = () => qc.invalidateQueries({ queryKey: ['security', 'panel'] });
  const save = useMutation({
    mutationFn: () => api.post('/api/security/panel', s),
    onSuccess: (r) => { toast.success(r.message); refresh(); },
    onError: (e) => toast.error(e.message, { duration: 10000 }),
  });
  if (q.isLoading || !s) return <Skeleton className="h-96" />;
  const set = (k) => (v) => setS((x) => ({ ...x, [k]: v }));
  const d = q.data;

  return (
    <div className="space-y-6">
      <PageHeader title="Panel access" description="Who can reach this panel, for how long a sign-in lasts, and a second factor at sign-in. Options that could lock you out are off until you turn them on; on the server, akpanel-security-reset turns them off again." />

      <TwoFactorCard enabled={d.two_factor} recoveryLeft={d.recovery_left} ops={{ begin: '/api/security/2fa/begin', confirm: '/api/security/2fa/confirm', disable: '/api/security/2fa/disable' }} onChange={refresh} />

      <Card className="space-y-5 p-5">
        <p className="flex items-center gap-2 font-medium"><Clock className="h-4 w-4" />Sessions</p>
        <div className="grid gap-5 sm:grid-cols-2 lg:grid-cols-4">
          <NumberField id="ash" label="Admin sign-in lasts" value={s.admin_session_hours} onChange={set('admin_session_hours')} suffix="hours" />
          <NumberField id="aim" label="Admin idle timeout" value={s.admin_idle_minutes} onChange={set('admin_idle_minutes')} suffix="minutes" hint="0 = never" />
          <NumberField id="csh" label="Customer sign-in lasts" value={s.client_session_hours} onChange={set('client_session_hours')} suffix="hours" />
          <NumberField id="cim" label="Customer idle timeout" value={s.client_idle_minutes} onChange={set('client_idle_minutes')} suffix="minutes" hint="0 = never" />
        </div>
        <label className="flex items-start justify-between gap-4 rounded-md border p-3">
          <span className="text-sm"><span className="font-medium">Tie each session to its IP address</span><span className="block text-xs text-muted-foreground">A stolen session cookie is useless from another address. Sign in again when your address changes (mobile networks change often).</span></span>
          <Switch checked={!!s.bind_session_ip} onCheckedChange={set('bind_session_ip')} />
        </label>
      </Card>

      <Card className="space-y-4 p-5">
        <div className="flex items-start justify-between gap-4">
          <div>
            <p className="flex items-center gap-2 font-medium"><Globe2 className="h-4 w-4" />Allowed addresses for the server panel</p>
            <p className="text-sm text-muted-foreground">When on, port 2087 (and the panel through the server hostname) answers only these addresses. Customers' panels are not affected; each customer can set their own list.</p>
          </div>
          <Switch checked={!!s.admin_allowlist_enabled} onCheckedChange={set('admin_allowlist_enabled')} />
        </div>
        <AllowlistEditor value={s.admin_allowlist} onChange={set('admin_allowlist')} yourIP={d.your_ip} />
      </Card>

      <div className="flex justify-end">
        <Button onClick={() => save.mutate()} disabled={save.isPending}>{save.isPending ? <Loader2 className="animate-spin" /> : <Save />}Save settings</Button>
      </div>

      <SessionsCard sessions={d.sessions} current={d.current} revokeURL="/api/security/sessions/revoke" onChange={refresh} />
      <HistoryCard history={d.history} showUser />
    </div>
  );
}
