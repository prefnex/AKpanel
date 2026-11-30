import { useEffect, useState } from 'react';
import { useMutation } from '@tanstack/react-query';
import { toast } from 'sonner';
import QRCode from 'qrcode';
import { CheckCircle2, KeyRound, Loader2, LogOut, Monitor, ShieldCheck, ShieldOff, XCircle } from 'lucide-react';
import { Button } from '@/components/ui/button';
import { Badge } from '@/components/ui/badge';
import { Card } from '@/components/ui/card';
import { Input } from '@/components/ui/input';
import { Label } from '@/components/ui/label';
import {
  Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle,
} from '@/components/ui/dialog';
import { api } from '@/lib/api';

const when = (unix) => (unix ? new Date(unix * 1000).toLocaleString() : '—');

export function browserOf(ua = '') {
  const b = /Edg\//.test(ua) ? 'Edge' : /Firefox\//.test(ua) ? 'Firefox' : /Chrome\//.test(ua) ? 'Chrome' : /Safari\//.test(ua) ? 'Safari' : ua ? 'Browser' : 'Unknown';
  const os = /Windows/.test(ua) ? 'Windows' : /Mac OS X/.test(ua) ? 'macOS' : /Android/.test(ua) ? 'Android' : /iPhone|iPad/.test(ua) ? 'iOS' : /Linux/.test(ua) ? 'Linux' : '';
  return os ? `${b} on ${os}` : b;
}

/** TwoFactorCard: set up or turn off TOTP. ops: {begin, confirm, disable} endpoints. */
export function TwoFactorCard({ enabled, recoveryLeft, ops, onChange }) {
  const [setup, setSetup] = useState(null); // {secret, uri, qr}
  const [code, setCode] = useState('');
  const [codes, setCodes] = useState(null);
  const [disabling, setDisabling] = useState(false);
  const begin = useMutation({
    mutationFn: () => api.post(ops.begin, {}),
    onSuccess: async (r) => setSetup({ ...r.data, qr: await QRCode.toDataURL(r.data.uri, { margin: 1, width: 220 }) }),
    onError: (e) => toast.error(e.message),
  });
  const confirm = useMutation({
    mutationFn: () => api.post(ops.confirm, { code }),
    onSuccess: (r) => { setSetup(null); setCode(''); setCodes(r.data.recovery_codes); onChange(); },
    onError: (e) => toast.error(e.message),
  });
  const disable = useMutation({
    mutationFn: () => api.post(ops.disable, { code }),
    onSuccess: (r) => { toast.success(r.message); setDisabling(false); setCode(''); onChange(); },
    onError: (e) => toast.error(e.message),
  });
  return (
    <Card className="space-y-3 p-5">
      <div className="flex flex-wrap items-start justify-between gap-3">
        <div>
          <p className="flex items-center gap-2 font-medium">
            <KeyRound className="h-4 w-4" />Two-factor sign-in
            {enabled ? <Badge variant="success">On</Badge> : <Badge variant="muted">Off</Badge>}
          </p>
          <p className="text-sm text-muted-foreground">
            {enabled
              ? `A code from your authenticator app is needed at every sign-in. ${recoveryLeft} recovery code${recoveryLeft === 1 ? '' : 's'} left.`
              : 'Ask for a code from an authenticator app (Google Authenticator, Authy, 1Password…) after the password.'}
          </p>
        </div>
        {enabled
          ? <Button variant="outline" onClick={() => setDisabling(true)}><ShieldOff />Turn off</Button>
          : <Button onClick={() => begin.mutate()} disabled={begin.isPending}>{begin.isPending ? <Loader2 className="animate-spin" /> : <ShieldCheck />}Set up</Button>}
      </div>

      <Dialog open={!!setup} onOpenChange={(o) => !o && setSetup(null)}>
        <DialogContent className="sm:max-w-md">
          <DialogHeader>
            <DialogTitle>Scan with your authenticator app</DialogTitle>
            <DialogDescription>Then enter the 6-digit code it shows to turn two-factor sign-in on.</DialogDescription>
          </DialogHeader>
          {setup && (
            <div className="space-y-3">
              <img src={setup.qr} alt="Two-factor QR code" className="mx-auto rounded-md border bg-white p-2" width={220} height={220} />
              <p className="text-center text-xs text-muted-foreground">Or type this key: <span className="select-all font-mono text-foreground">{setup.secret}</span></p>
              <Input value={code} onChange={(e) => setCode(e.target.value)} placeholder="123456" inputMode="numeric" className="text-center font-mono tracking-widest" autoFocus />
            </div>
          )}
          <DialogFooter>
            <Button variant="outline" onClick={() => setSetup(null)}>Cancel</Button>
            <Button onClick={() => confirm.mutate()} disabled={confirm.isPending || code.trim().length < 6}>{confirm.isPending && <Loader2 className="animate-spin" />}Turn on</Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>

      <Dialog open={!!codes} onOpenChange={(o) => !o && setCodes(null)}>
        <DialogContent className="sm:max-w-md">
          <DialogHeader>
            <DialogTitle>Save your recovery codes</DialogTitle>
            <DialogDescription>Each works once, instead of a code from the app — for when the phone is lost. They are not shown again.</DialogDescription>
          </DialogHeader>
          <div className="grid grid-cols-2 gap-2 rounded-md border bg-muted/40 p-3 font-mono text-sm">{(codes || []).map((c) => <span key={c}>{c}</span>)}</div>
          <DialogFooter>
            <Button variant="outline" onClick={() => navigator.clipboard?.writeText((codes || []).join('\n')).then(() => toast.success('Copied'))}>Copy</Button>
            <Button onClick={() => setCodes(null)}>I saved them</Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>

      <Dialog open={disabling} onOpenChange={setDisabling}>
        <DialogContent className="sm:max-w-sm">
          <DialogHeader>
            <DialogTitle>Turn off two-factor sign-in?</DialogTitle>
            <DialogDescription>Enter a current code (or a recovery code) to confirm.</DialogDescription>
          </DialogHeader>
          <Label htmlFor="tfa-off" className="sr-only">Code</Label>
          <Input id="tfa-off" value={code} onChange={(e) => setCode(e.target.value)} className="text-center font-mono tracking-widest" autoFocus />
          <DialogFooter>
            <Button variant="outline" onClick={() => setDisabling(false)}>Cancel</Button>
            <Button variant="destructive" onClick={() => disable.mutate()} disabled={disable.isPending || !code.trim()}>Turn off</Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </Card>
  );
}

/** SessionsCard: signed-in browsers, with sign-out. */
export function SessionsCard({ sessions = [], current, revokeURL, onChange }) {
  const revoke = useMutation({
    mutationFn: (body) => api.post(revokeURL, body),
    onSuccess: (r) => { toast.success(r.message); onChange(); },
    onError: (e) => toast.error(e.message),
  });
  return (
    <Card className="p-5">
      <div className="mb-3 flex items-center justify-between gap-3">
        <p className="flex items-center gap-2 font-medium"><Monitor className="h-4 w-4" />Active sessions</p>
        {sessions.length > 1 && <Button size="sm" variant="outline" onClick={() => revoke.mutate({ others: true })} disabled={revoke.isPending}><LogOut />Sign out all others</Button>}
      </div>
      <div className="divide-y rounded-md border">
        {sessions.map((s) => (
          <div key={s.id} className="flex items-center gap-3 px-3 py-2 text-sm">
            <div className="min-w-0 flex-1">
              <p className="flex items-center gap-2 font-medium">{browserOf(s.user_agent)}{s.id === current && <Badge variant="info" className="px-1.5 py-0 text-[11px]">This browser</Badge>}{s.user && s.scope === 'admin' ? null : null}</p>
              <p className="text-xs text-muted-foreground"><span className="font-mono">{s.ip || '—'}</span> · signed in {when(s.created)} · last active {when(s.last_seen)}</p>
            </div>
            {s.id !== current && <Button size="sm" variant="ghost" onClick={() => revoke.mutate({ id: s.id })} disabled={revoke.isPending}>Sign out</Button>}
          </div>
        ))}
        {!sessions.length && <p className="p-3 text-sm text-muted-foreground">No active sessions.</p>}
      </div>
    </Card>
  );
}

/** HistoryCard: recent sign-in attempts. */
export function HistoryCard({ history = [], showUser }) {
  return (
    <Card className="p-5">
      <p className="mb-3 font-medium">Sign-in history</p>
      <div className="max-h-96 divide-y overflow-y-auto rounded-md border">
        {history.map((e, i) => (
          <div key={`${e.time}-${i}`} className="flex items-center gap-3 px-3 py-1.5 text-xs">
            {e.ok ? <CheckCircle2 className="h-3.5 w-3.5 shrink-0 text-success" /> : <XCircle className="h-3.5 w-3.5 shrink-0 text-destructive" />}
            <span className="w-40 shrink-0 text-muted-foreground">{when(e.time)}</span>
            {showUser && <span className="w-28 shrink-0 truncate font-medium">{e.user}{e.scope === 'admin' ? ' (admin)' : ''}</span>}
            <span className="w-32 shrink-0 font-mono">{e.ip}</span>
            <span className="min-w-0 flex-1 truncate text-muted-foreground">{e.ok ? browserOf(e.user_agent) : e.reason}</span>
          </div>
        ))}
        {!history.length && <p className="p-3 text-sm text-muted-foreground">No sign-ins recorded yet.</p>}
      </div>
    </Card>
  );
}

/** AllowlistEditor: one IP or CIDR per line. */
export function AllowlistEditor({ value, onChange, yourIP }) {
  const [text, setText] = useState((value || []).join('\n'));
  useEffect(() => { setText((value || []).join('\n')); }, [value]);
  return (
    <div className="space-y-2">
      <textarea
        value={text}
        onChange={(e) => { setText(e.target.value); onChange(e.target.value.split(/[\s,]+/).filter(Boolean)); }}
        rows={4}
        className="w-full rounded-md border bg-background p-2 font-mono text-xs"
        placeholder={'203.0.113.7\n198.51.100.0/24'}
      />
      <p className="text-xs text-muted-foreground">
        One IP address or range (CIDR) per line. Your address now: <span className="font-mono text-foreground">{yourIP}</span>
        {yourIP && !text.includes(yourIP) && <Button type="button" variant="link" size="sm" className="h-auto px-1 text-xs" onClick={() => { const t = `${text.trim()}\n${yourIP}`.trim(); setText(t); onChange(t.split(/[\s,]+/).filter(Boolean)); }}>Add it</Button>}
      </p>
    </div>
  );
}
