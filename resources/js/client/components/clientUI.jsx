import { useState } from 'react';
import { toast } from 'sonner';
import { Check, Copy, Eye, EyeOff, RefreshCw } from 'lucide-react';
import { Button } from '@/components/ui/button';
import { Input } from '@/components/ui/input';
import { Tooltip, TooltipContent, TooltipTrigger } from '@/components/ui/tooltip';
import { cn } from '@/lib/utils';

// Small building blocks shared by the client portal pages.

export function CopyButton({ value, label = 'Copy', className }) {
  const [done, setDone] = useState(false);
  return (
    <Tooltip>
      <TooltipTrigger asChild>
        <Button
          type="button"
          variant="ghost"
          size="icon"
          className={cn('h-7 w-7 text-muted-foreground', className)}
          onClick={async (e) => {
            e.stopPropagation();
            try {
              await navigator.clipboard.writeText(String(value ?? ''));
              setDone(true);
              setTimeout(() => setDone(false), 1500);
            } catch {
              toast.error('Copy failed — select the text instead');
            }
          }}
          aria-label={label}
        >
          {done ? <Check className="h-3.5 w-3.5 text-success" /> : <Copy className="h-3.5 w-3.5" />}
        </Button>
      </TooltipTrigger>
      <TooltipContent>{done ? 'Copied' : label}</TooltipContent>
    </Tooltip>
  );
}

const PASS_CHARS = 'ABCDEFGHJKLMNPQRSTUVWXYZabcdefghijkmnopqrstuvwxyz23456789!@#%^*-_=+';

export function generatePassword(len = 18) {
  const buf = new Uint32Array(len);
  window.crypto.getRandomValues(buf);
  return Array.from(buf, (n) => PASS_CHARS[n % PASS_CHARS.length]).join('');
}

/** PasswordInput with show/hide and a strong-password generator. */
export function PasswordInput({ value, onChange, id, placeholder = 'Password', required, minLength = 8 }) {
  const [show, setShow] = useState(false);
  return (
    <div className="flex gap-2">
      <div className="relative flex-1">
        <Input
          id={id}
          type={show ? 'text' : 'password'}
          value={value}
          onChange={(e) => onChange(e.target.value)}
          placeholder={placeholder}
          required={required}
          minLength={minLength}
          autoComplete="new-password"
          className="pr-9 font-mono"
        />
        <button type="button" onClick={() => setShow((s) => !s)} className="absolute inset-y-0 right-0 flex w-9 items-center justify-center text-muted-foreground hover:text-foreground" aria-label={show ? 'Hide password' : 'Show password'}>
          {show ? <EyeOff className="h-4 w-4" /> : <Eye className="h-4 w-4" />}
        </button>
      </div>
      <Button type="button" variant="outline" onClick={() => { onChange(generatePassword()); setShow(true); }}>
        <RefreshCw />Generate
      </Button>
    </div>
  );
}

/** UsageBar: "used of total" with a colored bar (0 total = unlimited). */
export function UsageBar({ used = 0, total = 0, unit = '', className }) {
  const pct = total > 0 ? Math.min(100, (used / total) * 100) : 0;
  const tone = pct >= 90 ? 'bg-destructive' : pct >= 75 ? 'bg-warning' : 'bg-primary';
  return (
    <div className={cn('space-y-1', className)}>
      <div className="flex items-baseline justify-between text-xs">
        <span className="tabular font-medium">{used.toLocaleString()}{unit && ` ${unit}`}</span>
        <span className="text-muted-foreground">{total > 0 ? `of ${total.toLocaleString()}${unit && ` ${unit}`}` : 'unlimited'}</span>
      </div>
      <div className="h-1.5 overflow-hidden rounded-full bg-muted">
        <div className={cn('h-full rounded-full transition-all', tone)} style={{ width: `${total > 0 ? pct : 4}%` }} />
      </div>
    </div>
  );
}

/** KeyValue row for connection details (with copy). */
export function DetailRow({ label, value, mono = true, copy = true }) {
  return (
    <div className="flex items-center justify-between gap-3 py-2 text-sm">
      <span className="text-muted-foreground">{label}</span>
      <span className="flex min-w-0 items-center gap-1">
        <span className={cn('truncate', mono && 'font-mono text-xs')}>{value}</span>
        {copy && value != null && value !== '' && <CopyButton value={value} label={`Copy ${label.toLowerCase()}`} />}
      </span>
    </div>
  );
}

export async function openPhpMyAdmin(api) {
  const win = window.open('about:blank', '_blank');
  try {
    const r = await api.get('/api/client/phpmyadmin/sso');
    const url = r?.data?.redirect_url || r?.data?.url || '/phpmyadmin/';
    if (win) win.location.href = url; else window.open(url, '_blank');
  } catch (e) {
    if (win) win.close();
    toast.error(e.message);
  }
}
