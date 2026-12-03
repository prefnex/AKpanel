import { useCallback, useEffect, useMemo, useState } from 'react';
import { Link } from 'react-router-dom';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import {
  Background, BackgroundVariant, ControlButton, Controls, Handle, MarkerType, Position, ReactFlow, ReactFlowProvider, useReactFlow,
} from '@xyflow/react';
import '@xyflow/react/dist/style.css';
import { toast } from 'sonner';
import {
  AlertTriangle, ArrowRight, CheckCircle2, ChevronLeft, ChevronRight, Cloud, Crown, Database, ExternalLink, Globe, GripVertical, HardDrive, Layers,
  LayoutGrid, LayoutTemplate, Loader2, Lock, MapPin, Play, PlayCircle, Plus, Save, Search, Server, Shuffle, Trash2, Users, X, XCircle, Zap,
} from 'lucide-react';
import { Button } from '@/components/ui/button';
import { Badge } from '@/components/ui/badge';
import { Card } from '@/components/ui/card';
import { Input } from '@/components/ui/input';
import { Label } from '@/components/ui/label';
import { Skeleton } from '@/components/ui/skeleton';
import { Switch } from '@/components/ui/switch';
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select';
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle } from '@/components/ui/dialog';
import {
  AlertDialog, AlertDialogAction, AlertDialogCancel, AlertDialogContent, AlertDialogDescription, AlertDialogFooter, AlertDialogHeader, AlertDialogTitle,
} from '@/components/ui/alert-dialog';
import PageHeader from '@/components/app/PageHeader';
import AdminTask from '@/components/security/AdminTask';
import FlowExplainer from '@/components/cluster/network/FlowExplainer';
import { SCENES } from '@/components/cluster/network/scenes';
import { api } from '@/lib/api';
import { cn } from '@/lib/utils';

// The Network page: an n8n-style canvas of the path a visitor's request takes
// (Visitors → CDN → DNS → GeoDNS → Load balancer → Web servers → Files / Databases /
// Sessions, with the private network underneath). Click a node to open its settings;
// drag a server from the left panel onto DNS, Web servers, Files or Databases, and add
// the optional nodes (CDN, GeoDNS) from "Add nodes". Templates suggests whole designs
// from the connected servers. "Test request" plays a request through the current design. Every option has a "How it works"
// animation, and an option is only turned on from it the first time.

const clone = (x) => JSON.parse(JSON.stringify(x));
const UNDERSTOOD_KEY = 'akpanel.network.understood';

const empty = () => ({
  id: '', name: '', region: '', members: [], data_server: '', domains: [],
  storage: { type: 'juicefs', endpoint: '', region: '', cache_gb: 10, server: '', servers: [] },
  database: { mode: 'replica', members: [] },
  entry: { mode: 'roundrobin', health_check: true, path: '/', rules: [] },
  access_key: '', secret_key: '', layout: {}, witness: '',
});

function useUnderstood() {
  const [seen, setSeen] = useState(() => {
    try { return new Set(JSON.parse(localStorage.getItem(UNDERSTOOD_KEY) || '[]')); } catch { return new Set(); }
  });
  const mark = useCallback((id) => setSeen((s) => {
    const n = new Set(s); n.add(id);
    try { localStorage.setItem(UNDERSTOOD_KEY, JSON.stringify([...n])); } catch { /* private mode */ }
    return n;
  }), []);
  return [seen, mark];
}

const TONE = { on: 'success', off: 'muted', todo: 'warning', soon: 'outline', bad: 'danger' };

/** Choice: a selectable option card with its own explainer. */
function Choice({ active, disabled, title, text, badge, onSelect, onExplain }) {
  return (
    <div className={cn('flex flex-col gap-2 rounded-lg border bg-card p-3 transition-colors',
      active ? 'border-primary ring-1 ring-primary/30' : 'hover:border-primary/40', disabled && 'opacity-60')}>
      <div className="flex items-start justify-between gap-2">
        <p className="flex items-center gap-1.5 text-sm font-medium">
          {active ? <CheckCircle2 className="h-4 w-4 text-primary" /> : <span className="h-4 w-4 rounded-full border" />}
          {title}
        </p>
        {badge}
      </div>
      <p className="text-xs text-muted-foreground">{text}</p>
      <div className="mt-auto flex gap-2">
        {!active && <Button size="sm" variant="secondary" disabled={disabled} onClick={onSelect}>Use this</Button>}
        {onExplain && <Button size="sm" variant="ghost" onClick={onExplain}><PlayCircle />Watch</Button>}
      </div>
    </div>
  );
}

/** ServerChips: choose servers that have a role. */
function ServerChips({ servers, value, onChange, role, single, disabled }) {
  return (
    <div className="flex flex-wrap gap-1.5">
      {servers.map((s) => {
        const on = value.includes(s.id);
        const ok = (s.roles || []).includes(role);
        return (
          <button key={s.id} type="button" disabled={!ok || disabled}
            title={ok ? '' : `${s.name} has no ${role} role (Servers page)`}
            onClick={() => onChange(single ? [s.id] : on ? value.filter((x) => x !== s.id) : [...value, s.id])}
            className={cn('flex items-center gap-1.5 rounded-md border px-2 py-1 text-xs transition-colors',
              on ? 'border-primary bg-primary/10 text-primary' : 'text-muted-foreground hover:border-primary/40', (!ok || disabled) && 'cursor-not-allowed opacity-40')}>
            <span className={cn('h-1.5 w-1.5 rounded-full', s.online ? 'bg-success' : 'bg-destructive')} />
            {s.name}{s.region ? ` · ${s.region}` : ''}
          </button>
        );
      })}
    </div>
  );
}

const CONTINENTS = [['AF', 'Africa'], ['EU', 'Europe'], ['AS', 'Asia'], ['NA', 'North America'], ['SA', 'South America'], ['OC', 'Oceania'], ['AN', 'Antarctica']];

/** GeoSection: GeoDNS on/off and its rules (visitors' location → members' region). */
function GeoSection({ design, set, regions, lbOn, geo, health, onEnable, onDisable }) {
  const on = design.entry.mode === 'geodns';
  const rules = design.entry.rules || [];
  const [countryText, setCountryText] = useState({});
  const setRule = (i, fn) => set((n) => { fn(n.entry.rules[i]); });
  const used = (token, i) => rules.some((r, j) => j !== i && r.match.includes(token));
  const commitCountries = (i) => {
    const raw = countryText[i];
    if (raw === undefined) return;
    const codes = raw.toUpperCase().split(/[^A-Z]+/).filter((c) => c.length === 2);
    setRule(i, (r) => { r.match = [...r.match.filter((t) => !t.startsWith('country:')), ...[...new Set(codes)].map((c) => `country:${c}`)]; });
    setCountryText((x) => { const y = { ...x }; delete y[i]; return y; });
  };
  return (
    <>
      <p>Each nameserver looks the visitor's IP up in a GeoIP country database kept on the server (no outside service, microseconds per lookup) and answers with the healthy web servers of the region your rules name. Visitors matching no rule, and any region whose servers are all down, get every healthy server.</p>
      <div className="flex items-center justify-between gap-3 rounded-lg border bg-card p-3">
        <div>
          <p className="font-medium">Route visitors by location</p>
          <p className="text-xs text-muted-foreground">
            {!lbOn ? 'Needs the load balancer (two web servers or more).'
              : regions.length < 2 ? `Needs web servers in two regions or more; this group's are in ${regions[0] || 'no region'} (set regions on the Servers page).`
                : `Regions of this group's web servers: ${regions.join(', ')}.`}
          </p>
        </div>
        <Switch checked={on} disabled={!on && (!lbOn || regions.length < 2)} onCheckedChange={(v) => (v ? onEnable() : onDisable())} />
      </div>
      {on && (
        <div className="space-y-2">
          {rules.map((r, i) => (
            <div key={i} className="space-y-2 rounded-lg border bg-card p-3">
              <div className="flex flex-wrap items-center gap-2">
                <span className="text-xs font-semibold text-muted-foreground">Rule {i + 1}: visitors from</span>
                <span className="text-xs text-muted-foreground">→ servers in</span>
                <Select value={r.region} onValueChange={(v) => setRule(i, (x) => { x.region = v; })}>
                  <SelectTrigger className="h-8 w-40"><SelectValue placeholder="Region" /></SelectTrigger>
                  <SelectContent>{regions.map((g) => <SelectItem key={g} value={g}>{g}</SelectItem>)}</SelectContent>
                </Select>
                <Button size="icon" variant="ghost" className="ml-auto h-8 w-8" aria-label={`Remove rule ${i + 1}`}
                  onClick={() => set((n) => { n.entry.rules.splice(i, 1); })} disabled={rules.length === 1}><Trash2 /></Button>
              </div>
              <div className="flex flex-wrap gap-1.5">
                {CONTINENTS.map(([code, name]) => {
                  const t = `continent:${code}`;
                  const active = r.match.includes(t);
                  const taken = !active && used(t, i);
                  return (
                    <button key={code} type="button" disabled={taken} title={taken ? 'Already in another rule' : ''}
                      onClick={() => setRule(i, (x) => { x.match = active ? x.match.filter((m) => m !== t) : [...x.match, t]; })}
                      className={cn('rounded-md border px-2 py-1 text-xs transition-colors', active ? 'border-primary bg-primary/10 text-primary' : 'text-muted-foreground hover:border-primary/40', taken && 'cursor-not-allowed opacity-40')}>
                      {name}
                    </button>
                  );
                })}
              </div>
              <div className="space-y-1">
                <Label className="text-xs">Countries (two-letter codes, they win over continents: EG, SA, AE…)</Label>
                <Input className="max-w-sm font-mono text-xs" placeholder="EG, SA"
                  value={countryText[i] ?? r.match.filter((t) => t.startsWith('country:')).map((t) => t.slice(8)).join(', ')}
                  onChange={(e) => setCountryText((x) => ({ ...x, [i]: e.target.value }))} onBlur={() => commitCountries(i)} />
              </div>
            </div>
          ))}
          <Button size="sm" variant="outline" onClick={() => set((n) => { n.entry.rules.push({ region: regions[0] || '', match: [] }); })} disabled={rules.length >= 20}><Plus />Add rule</Button>
        </div>
      )}
      {health?.regions && (
        <p className="text-xs text-muted-foreground">Healthy now: {Object.entries(health.regions).map(([g, ips]) => `${g} → ${ips.join(', ')}`).join(' · ')}</p>
      )}
      <div className="rounded-lg border bg-muted/30 p-2 text-[11px] text-muted-foreground">
        <p>GeoIP database on this server: {geo?.database ? `${geo.database}${geo.updated ? `, updated ${new Date(geo.updated * 1000).toLocaleDateString()}` : ''}` : 'downloaded when the first GeoDNS group is built'}{geo?.active ? ` · ${geo.views} location view(s) live` : ''}.</p>
        {geo?.last_error && <p className="text-destructive">{geo.last_error}</p>}
        <p>Database: <a href="https://db-ip.com" target="_blank" rel="noreferrer" className="underline">IP Geolocation by DB-IP</a> (CC BY 4.0), refreshed monthly. A MaxMind GeoLite2/GeoIP2 country file you install in /usr/share/GeoIP is used instead.</p>
      </div>
    </>
  );
}

// ---- Canvas ---------------------------------------------------------------------------

const NODE = 88; // node box size (px, flow units)
const STEP_X = 200;
const DROP_TARGETS = ['dns', 'web', 'storage', 'database'];
// Nodes that are only on the canvas when added from "Add nodes" (or turned on).
const OPTIONAL = {
  cdn: { icon: Cloud, color: 'text-orange-500', title: 'CDN (Cloudflare)', text: 'Cloudflare in front of the sites: caching, hidden server IPs. Set per domain.' },
  geo: { icon: MapPin, color: 'text-emerald-500', title: 'GeoDNS', text: 'Send each visitor to the group\'s servers in their region. Needs servers in two regions.' },
};

/** defaultLayout places the nodes left to right, leaving no gap for optional nodes that are not on the canvas. */
function defaultLayout(present) {
  const line = ['visitors', present.cdn && 'cdn', 'dns', present.geo && 'geo', 'lb', 'web'].filter(Boolean);
  const out = {};
  line.forEach((id, i) => { out[id] = { x: i * STEP_X + (id === 'web' ? 20 : 0), y: 170 }; });
  const wx = out.web.x;
  Object.assign(out, { storage: { x: wx + 240, y: 0 }, database: { x: wx + 240, y: 170 }, sessions: { x: wx + 240, y: 340 }, wg: { x: wx, y: 380 } });
  return out;
}
// Leave room for the Servers panel (left) and the Test request button (bottom).
const FIT = { padding: { top: '40px', right: '40px', bottom: '110px', left: '270px' } };

/** FlowNode: an n8n-style node — a square with a coloured icon, the name and state below. */
function FlowNode({ data, selected }) {
  const Icon = data.icon;
  const tone = data.status?.tone;
  const warn = tone === 'todo' || tone === 'bad';
  return (
    <div className="relative" style={{ width: NODE, height: NODE }}>
      <div className={cn(
        'relative flex h-full w-full items-center justify-center border-2 bg-card shadow-sm transition-all duration-200',
        data.trigger ? 'rounded-l-[44px] rounded-r-2xl' : 'rounded-2xl',
        data.dim && 'border-dashed',
        selected ? 'border-primary shadow-[0_0_0_5px_hsl(var(--primary)/0.18)]' : 'border-border hover:border-muted-foreground/70',
        data.ran && 'border-success shadow-[0_0_0_5px_hsl(var(--success)/0.22)]',
        data.dropping && 'scale-105 border-primary border-dashed shadow-[0_0_0_6px_hsl(var(--primary)/0.22)]',
      )}>
        <Icon className={cn('h-9 w-9 transition-colors', data.dim ? 'text-muted-foreground/60' : data.color)} />
        {data.count > 0 && (
          <span className="absolute -left-2 -top-2 flex h-5 min-w-5 items-center justify-center rounded-full border-2 border-background bg-primary px-1 text-[10px] font-bold text-primary-foreground">{data.count}</span>
        )}
        {warn && !data.ran && (
          <span className="absolute -right-2 -top-2 rounded-full border-2 border-background bg-background" title={data.status.text}>
            <AlertTriangle className="h-4 w-4 text-warning" />
          </span>
        )}
        {data.ran && <CheckCircle2 className="absolute -bottom-2 -right-2 h-5 w-5 rounded-full bg-background text-success" />}
        {!data.trigger && <Handle type="target" position={Position.Left} isConnectable={false} className="!h-2.5 !w-2.5 !border-2 !border-background !bg-muted-foreground" />}
        {!data.end && <Handle type="source" position={Position.Right} isConnectable={false} className="!h-3 !w-3 !border-2 !border-background !bg-muted-foreground" />}
        {data.bottomIn && <Handle id="bottom" type="target" position={Position.Bottom} isConnectable={false} className="!h-2.5 !w-2.5 !border-2 !border-background !bg-muted-foreground" />}
        {data.topOut && <Handle id="top" type="source" position={Position.Top} isConnectable={false} className="!h-3 !w-3 !border-2 !border-background !bg-muted-foreground" />}
      </div>
      <div className="pointer-events-none absolute left-1/2 top-full w-44 -translate-x-1/2 pt-2 text-center">
        <p className="text-xs font-semibold leading-tight">{data.label}</p>
        {data.sub && <p className={cn('mt-0.5 text-[10px] leading-tight', warn ? 'text-warning' : 'text-muted-foreground')}>{data.sub}</p>}
      </div>
    </div>
  );
}

const nodeTypes = { flow: FlowNode };

// ---- Templates: whole designs suggested from the connected servers -----------------------

const PATH_ICON = { visitors: Users, cdn: Cloud, dns: Search, geo: MapPin, lb: Shuffle, web: Globe, storage: HardDrive, database: Database };
const hasRole = (s, r) => (s.roles || []).includes(r);
const nameList = (l) => l.map((s) => s.name).join(', ');

/**
 * suggestLayouts returns ready-made designs for the servers of the cluster. Each one says
 * what it would place where, or why it does not fit yet. apply(design) changes a copy of
 * the design; dns (optional) is the list of dedicated DNS servers it chooses.
 */
function suggestLayouts(servers) {
  const web = servers.filter((s) => hasRole(s, 'web'));
  const dbs = servers.filter((s) => hasRole(s, 'database'));
  const dnsS = servers.filter((s) => hasRole(s, 'dns'));
  const ids = (l) => l.map((s) => s.id);
  const out = [];
  const dbFor = (d, data, others) => {
    d.data_server = data.id;
    const reps = others.filter((s) => s.id !== data.id).slice(0, 2);
    d.database = reps.length ? { mode: 'replica', members: [data.id, ...ids(reps)] } : { mode: 'single', members: [data.id] };
  };

  // 1. Web servers that cover for each other.
  {
    const w = web.slice(0, 3);
    const copies = w.filter((s) => hasRole(s, 'storage'));
    const data = dbs.find((s) => w.some((x) => x.id === s.id)) || dbs[0];
    out.push({
      id: 'pair', title: 'Web servers that cover for each other',
      text: w.length >= 2
        ? `${nameList(w)} all run the sites; files ${copies.length >= 2 ? `copied on ${nameList(copies)}` : copies.length ? `on ${copies[0].name}` : 'in an S3 bucket'}; databases on ${data?.name || '—'}${dbs.length > 1 ? ' with a replica' : ''}. If ${w.filter((x) => x.id !== data?.id).map((x) => x.name).join(' or ') || 'another web server'} stops, the sites stay up. ${data?.name || 'The data server'} holds the primary database and the sessions: if it stops, the sites stop until you promote the replica.`
        : 'Two or more web servers running the same sites.',
      path: ['visitors', 'dns', 'lb', 'web', 'storage', 'database'],
      ok: w.length >= 2 && !!data,
      reason: w.length < 2 ? 'Needs two servers with the web role' : 'Needs a server with the database role',
      apply: (d) => {
        d.members = ids(w);
        d.storage = copies.length >= 2 ? { ...d.storage, type: 'glusterfs', servers: ids(copies) }
          : copies.length === 1 ? { ...d.storage, type: 'nfs', server: copies[0].id } : { ...d.storage, type: 'juicefs' };
        dbFor(d, data, dbs);
        d.entry = { ...d.entry, mode: 'roundrobin', health_check: true };
      },
    });
  }

  // 2. A dedicated database server.
  {
    const data = dbs.find((s) => !hasRole(s, 'web'));
    const w = web.filter((s) => s.id !== data?.id).slice(0, 4);
    out.push({
      id: 'dbserver', title: 'Web servers + a dedicated database server',
      text: data && w.length >= 2
        ? `${nameList(w)} run the sites; ${data.name} only holds the databases${hasRole(data, 'storage') ? ' and the files (NFS)' : ''}. The web servers keep their CPU for PHP.`
        : 'The databases on their own server, the sites on the others.',
      path: ['visitors', 'dns', 'lb', 'web', 'database'],
      ok: !!data && w.length >= 2,
      reason: servers.length < 3
        ? `Needs three servers: two for the sites and one for the databases only (there are ${servers.length})`
        : !data ? 'Needs a server with the database role and without the web role' : 'Needs two other servers with the web role',
      apply: (d) => {
        d.members = ids(w);
        d.data_server = data.id;
        d.database = { mode: 'single', members: [data.id] };
        d.storage = hasRole(data, 'storage') ? { ...d.storage, type: 'nfs', server: data.id } : { ...d.storage, type: 'juicefs' };
        d.entry = { ...d.entry, mode: 'roundrobin', health_check: true };
      },
    });
  }

  // 3. Dedicated DNS servers (like a DNS provider).
  {
    const pick = [...dnsS].sort((a, b) => Number(hasRole(a, 'web')) - Number(hasRole(b, 'web'))).slice(0, 2);
    out.push({
      id: 'dns', title: 'Dedicated DNS servers (like Cloudflare DNS)',
      text: pick.length
        ? `${nameList(pick)} answer DNS for every domain and carry ns1${pick.length > 1 ? '/ns2' : ''}; the other servers keep their zones hidden. Cluster-wide; the rest of this design is kept.`
        : 'One or two servers answer DNS for every domain; the others never get DNS traffic.',
      path: ['visitors', 'dns', 'web'],
      ok: pick.length >= 2,
      reason: pick.length === 1
        ? `Only ${pick[0].name} has the dns role. With one DNS server every domain stops resolving when it is down — the default (every server answers) is safer until a second server has the role`
        : 'Needs two servers with the dns role',
      dns: ids(pick),
      cluster: true,
      apply: () => {},
    });
  }

  // 4. Two regions with GeoDNS.
  {
    const regions = [...new Set(web.map((s) => s.region).filter(Boolean))];
    const w = regions.flatMap((r) => web.filter((s) => s.region === r).slice(0, 2));
    const data = dbs[0];
    out.push({
      id: 'geo', title: 'Two regions with GeoDNS',
      text: regions.length >= 2
        ? `Web servers in ${regions.join(' and ')}; each visitor gets the servers of their region (finish the rules in the GeoDNS node). Files in an S3 bucket, databases on ${data?.name || '—'}.`
        : 'Web servers in two regions or more; visitors go to the nearest ones.',
      path: ['visitors', 'dns', 'geo', 'lb', 'web', 'storage', 'database'],
      ok: regions.length >= 2 && !!data,
      reason: regions.length < 2
        ? `Needs web servers in two regions; ${regions.length ? `all are in ${regions[0]}` : 'no server has a region'} (set regions on the Servers page)`
        : 'Needs a server with the database role',
      apply: (d) => {
        d.members = ids(w);
        d.storage = { ...d.storage, type: 'juicefs' };
        dbFor(d, data, dbs);
        d.entry = { ...d.entry, mode: 'geodns', health_check: true, rules: regions.slice(0, 20).map((r) => ({ region: r, match: [] })) };
      },
    });
  }

  // 5. Many web servers on object storage.
  {
    const w = web.slice(0, 8);
    const data = dbs[0];
    out.push({
      id: 's3', title: 'Scale out on object storage (S3)',
      text: w.length >= 2
        ? `${nameList(w)} share one copy of the files in an S3 bucket, each with a local cache. Add web servers any time.`
        : 'Many web servers sharing one copy of the files in a bucket.',
      path: ['visitors', 'dns', 'lb', 'web', 'storage', 'database'],
      ok: w.length >= 2 && !!data,
      reason: w.length < 2 ? 'Needs two servers with the web role' : 'Needs a server with the database role',
      apply: (d) => {
        d.members = ids(w);
        d.storage = { ...d.storage, type: 'juicefs' };
        dbFor(d, data, dbs);
        d.entry = { ...d.entry, mode: 'roundrobin', health_check: true };
      },
    });
  }
  return out;
}

/** TemplatesDialog: the suggested designs, each with its path and what it places where. */
function TemplatesDialog({ open, onOpenChange, servers, locked, onApply }) {
  const list = useMemo(() => suggestLayouts(servers), [servers]);
  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="max-h-[90vh] overflow-y-auto sm:max-w-3xl">
        <DialogHeader>
          <DialogTitle className="flex items-center gap-2"><LayoutTemplate className="h-5 w-5" />Templates</DialogTitle>
          <DialogDescription>Designs suggested from the {servers.length} connected server(s) and their roles. A template fills the canvas; nothing changes until you press Save.</DialogDescription>
        </DialogHeader>
        <div className="grid gap-3 md:grid-cols-2">
          {list.map((t) => {
            const blocked = !t.ok || (locked && !t.cluster);
            return (
              <div key={t.id} className={cn('flex flex-col gap-2 rounded-xl border bg-card p-3', blocked && 'opacity-60')}>
                <div className="flex flex-wrap items-center gap-1 rounded-lg bg-muted/40 p-2">
                  {t.path.map((id, i) => {
                    const Icon = PATH_ICON[id];
                    return (
                      <span key={id} className="flex items-center gap-1">
                        {i > 0 && <ArrowRight className="h-3 w-3 shrink-0 text-muted-foreground" />}
                        <span className="flex h-7 w-7 shrink-0 items-center justify-center rounded-md border bg-card"><Icon className="h-3.5 w-3.5 text-primary" /></span>
                      </span>
                    );
                  })}
                </div>
                <p className="text-sm font-semibold">{t.title}</p>
                <p className="flex-1 text-xs text-muted-foreground">{t.text}</p>
                {blocked
                  ? <p className="text-[11px] text-warning">{!t.ok ? t.reason : 'The group is built: take it down to change its servers.'}</p>
                  : <Button size="sm" onClick={() => { onApply(t); onOpenChange(false); }}><CheckCircle2 />Use this</Button>}
              </div>
            );
          })}
        </div>
      </DialogContent>
    </Dialog>
  );
}

/** LocalFailover: on a node, the groups this server takes part in, and promotion by hand
 * here (for when the primary panel is the server that is down). */
function LocalFailover() {
  const qc = useQueryClient();
  const q = useQuery({ queryKey: ['cluster', 'ha-local'], queryFn: () => api.get('/api/cluster/ha/local').then((r) => r.data), refetchInterval: 10000 });
  const [confirm, setConfirm] = useState(null);
  const promote = useMutation({
    mutationFn: (group) => api.post('/api/cluster/ha/promote', { group }),
    onSuccess: (r) => { toast.success(r.message); setConfirm(null); qc.invalidateQueries({ queryKey: ['cluster', 'ha-local'] }); },
    onError: (e) => toast.error(e.message, { duration: 15000 }),
  });
  if (!q.data?.length) return null;
  return (
    <>
      {q.data.map((g) => (
        <Card key={g.group} className="space-y-2 p-4 text-sm">
          <div className="flex flex-wrap items-center gap-2">
            <Database className="h-4 w-4 text-rose-500" />
            <p className="font-semibold">{g.name}</p>
            <Badge variant="outline" className="font-normal">this server: {g.role}</Badge>
            <Badge variant={g.auto ? 'success' : 'warning'} className="font-normal">{g.auto ? 'Automatic failover' : 'Manual failover'}</Badge>
            {g.fenced && <Badge variant="danger" className="font-normal">Read-only: no majority</Badge>}
          </div>
          <p className="text-xs text-muted-foreground">
            Data server: <b className="text-foreground">{g.data_name}</b>{g.data_down > 0 ? ` · not reached from here for ${g.data_down} s` : ''}{g.epoch > 0 ? ` · ${g.epoch} failover(s)` : ''}
          </p>
          {g.last_error && <p className="text-xs text-destructive">{g.last_error}</p>}
          {g.role === 'replica' && (
            <Button size="sm" variant="outline" onClick={() => setConfirm(g)}><Crown />Promote this server</Button>
          )}
          {g.events?.length > 0 && (
            <ul className="max-h-32 space-y-0.5 overflow-y-auto text-[11px] text-muted-foreground">
              {[...g.events].reverse().slice(0, 10).map((e, i) => <li key={i}><span className="font-mono">{new Date(e.at * 1000).toLocaleString()}</span> — {e.text}</li>)}
            </ul>
          )}
        </Card>
      ))}
      <AlertDialog open={!!confirm} onOpenChange={(o) => { if (!o) setConfirm(null); }}>
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>Make this server the data server of {confirm?.name}?</AlertDialogTitle>
            <AlertDialogDescription>
              Only when {confirm?.data_name} is really down. This server becomes writable and tells the others; writes the old data server had not sent are lost. AKpanel refuses while the old data server's database still answers.
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel>Cancel</AlertDialogCancel>
            <AlertDialogAction onClick={(e) => { e.preventDefault(); promote.mutate(confirm.group); }} disabled={promote.isPending}>
              {promote.isPending ? <Loader2 className="animate-spin" /> : <Crown />}Promote
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </>
  );
}

/** FailoverPanel: automatic data failover of a replica group (witness, state, manual promotion). */
function FailoverPanel({ design, set, servers, voters, failover, current, byId, onExplain, onPromote }) {
  const replicas = design.database.members.filter((m) => m !== design.data_server);
  const outside = servers.filter((s) => !voters.includes(s.id) || s.id === design.witness);
  const auto = replicas.length > 0 && voters.length >= 3;
  const built = current && current.status === 'ready';
  const name = (id) => byId[id]?.name || id;
  return (
    <div className="space-y-2 rounded-lg border bg-card p-3">
      <div className="flex items-start justify-between gap-2">
        <div>
          <p className="flex items-center gap-1.5 font-medium">
            Data failover
            <Badge variant={auto ? 'success' : 'warning'} className="font-normal">{auto ? 'Automatic' : 'Manual'}</Badge>
          </p>
          <p className="text-xs text-muted-foreground">
            {auto
              ? `${voters.length} voters. If ${name(design.data_server)} stops for 60 s, a replica takes over with the databases, sessions and file index.`
              : 'Two servers cannot tell a dead server from a cut network. Add a witness for automatic failover; until then a replica is promoted by hand.'}
          </p>
        </div>
        <Button size="sm" variant="ghost" onClick={onExplain}><PlayCircle />Watch</Button>
      </div>
      <div className="space-y-1">
        <Label className="text-xs">Witness — a third server outside the group that only votes (it can be a very small VPS)</Label>
        <div className="flex flex-wrap gap-1.5">
          {outside.length === 0 && <p className="text-[11px] text-muted-foreground">Every server is already in the group. Add a server to the cluster to use it as the witness.</p>}
          {outside.map((s) => {
            const on = design.witness === s.id;
            return (
              <button key={s.id} type="button" onClick={() => set((n) => { n.witness = on ? '' : s.id; })}
                className={cn('flex items-center gap-1.5 rounded-md border px-2 py-1 text-xs transition-colors', on ? 'border-primary bg-primary/10 text-primary' : 'text-muted-foreground hover:border-primary/40')}>
                <span className={cn('h-1.5 w-1.5 rounded-full', s.online ? 'bg-success' : 'bg-destructive')} />{s.name}
              </button>
            );
          })}
        </div>
      </div>
      {built && failover && (
        <div className="space-y-1.5 border-t pt-2 text-xs">
          {!failover.enabled && <p className="text-warning">{failover.reason}</p>}
          {failover.enabled && (
            <>
              <p className="text-muted-foreground">
                Data server now: <b className="text-foreground">{name(failover.data)}</b>{failover.epoch > 0 ? ` · ${failover.epoch} failover(s)` : ''}
                {failover.reason && <span className="block text-warning">{failover.reason}</span>}
              </p>
              <div className="flex flex-wrap gap-1.5">
                {replicas.filter((r) => r !== failover.data).map((r) => (
                  <Button key={r} size="sm" variant="outline" onClick={() => onPromote(r)}><Crown />Promote {name(r)}</Button>
                ))}
              </div>
              {failover.events?.length > 0 && (
                <ul className="max-h-28 space-y-0.5 overflow-y-auto text-[11px] text-muted-foreground">
                  {[...failover.events].reverse().slice(0, 8).map((e, i) => (
                    <li key={i}><span className="font-mono">{new Date(e.at * 1000).toLocaleString()}</span> — {e.text}</li>
                  ))}
                </ul>
              )}
            </>
          )}
        </div>
      )}
      {!built && <p className="text-[11px] text-muted-foreground">Needs the private network on when the group is built: the sites then reach their data by a name (akp-data-…) that a failover moves.</p>}
    </div>
  );
}

function Designer() {
  const qc = useQueryClient();
  const { screenToFlowPosition, fitView } = useReactFlow();
  const cluster = useQuery({ queryKey: ['cluster'], queryFn: () => api.get('/api/cluster').then((r) => r.data) });
  const groups = useQuery({ queryKey: ['cluster', 'groups'], queryFn: () => api.get('/api/cluster/groups').then((r) => r.data) });
  const wg = useQuery({ queryKey: ['cluster', 'wg'], queryFn: () => api.get('/api/cluster/wg').then((r) => r.data), enabled: cluster.data?.config?.role === 'primary' });
  const [groupID, setGroupID] = useState('new');
  const [design, setDesign] = useState(empty);
  const [domainsText, setDomainsText] = useState('');
  const [selected, setSelected] = useState('');
  const [taskID, setTaskID] = useState('');
  const [explain, setExplain] = useState(null); // { id, onConfirm?, label? }
  const [understood, markUnderstood] = useUnderstood();
  const [palette, setPalette] = useState(true);
  const [dropOn, setDropOn] = useState('');
  const [run, setRun] = useState(-1);
  const [paletteTab, setPaletteTab] = useState('servers');
  const [templatesOpen, setTemplatesOpen] = useState(false);
  const [dnsSel, setDnsSel] = useState(null); // dedicated DNS servers being edited (null = as saved)
  const [dnsPick, setDnsPick] = useState(false); // "Dedicated DNS servers" chosen, none placed yet
  const [promote, setPromote] = useState(''); // replica to promote by hand (confirm dialog)

  const current = (groups.data || []).find((g) => g.id === groupID);
  useEffect(() => {
    if (groupID === 'new') { setDesign(empty()); setDomainsText(''); return; }
    if (current) {
      // Groups saved before the entry setting existed carry an empty one: use the defaults.
      const entry = current.entry?.mode ? { ...empty().entry, ...current.entry } : empty().entry;
      setDesign({ ...empty(), ...clone(current), storage: { ...empty().storage, ...current.storage }, entry, access_key: '', secret_key: '', layout: { ...(current.layout || {}) } });
      setDomainsText((current.domains || []).join(', '));
    }
  }, [groupID, current?.id]); // eslint-disable-line react-hooks/exhaustive-deps

  const servers = useMemo(() => {
    const d = cluster.data;
    if (!d) return [];
    return [
      { id: 'primary', name: d.config.name, address: d.config.address, region: d.config.region, roles: d.config.roles || [], online: true },
      ...d.nodes.map((n) => ({ id: n.id, name: n.name, address: n.address, region: n.region, roles: n.roles || [], online: n.status === 'online' })),
    ];
  }, [cluster.data]);
  const byId = useMemo(() => Object.fromEntries(servers.map((s) => [s.id, s])), [servers]);

  const set = (fn) => setDesign((d) => { const n = clone(d); fn(n); return n; });
  const show = (id, extra = {}) => setExplain({ id, ...extra });
  /** ask: apply a change right away if its explainer was already watched, else show it first. */
  const ask = (id, apply, label) => {
    if (understood.has(id)) { apply(); return; }
    show(id, { onConfirm: () => { markUnderstood(id); apply(); }, label });
  };

  const saveDNS = useMutation({
    mutationFn: (list) => api.post('/api/cluster/dns/servers', { servers: list }),
    onSuccess: (r) => { toast.success(r.message); setDnsSel(null); qc.invalidateQueries({ queryKey: ['cluster'] }); },
    onError: (e) => toast.error(e.message, { duration: 12000 }),
  });
  const save = useMutation({
    mutationFn: async () => {
      if (dnsDirty) await saveDNS.mutateAsync(dnsSel);
      const domains = domainsText.split(/[\s,]+/).map((x) => x.trim()).filter(Boolean);
      return api.post('/api/cluster/groups', { ...design, domains, layout: design.layout || {} });
    },
    onSuccess: (r) => { toast.success(r.message); setGroupID(r.data.id); qc.invalidateQueries({ queryKey: ['cluster'] }); },
    onError: (e) => toast.error(e.message, { duration: 12000 }),
  });
  const promoteM = useMutation({
    mutationFn: (server) => api.post('/api/cluster/groups/promote', { id: groupID, server }),
    onSuccess: (r) => { toast.success(r.message); setPromote(''); qc.invalidateQueries({ queryKey: ['cluster'] }); },
    onError: (e) => toast.error(e.message, { duration: 15000 }),
  });
  const build = useMutation({
    mutationFn: () => api.post('/api/cluster/groups/build', { id: groupID }),
    onSuccess: (r) => setTaskID(r.data?.task_id || ''),
    onError: (e) => toast.error(e.message, { duration: 12000 }),
  });

  const ready = !cluster.isLoading && !groups.isLoading && cluster.data?.config?.role === 'primary';
  const failed = (current?.checks || []).filter((c) => !c.ok);
  const locked = !!current && !['draft', 'error'].includes(current.status);
  const dns = cluster.data?.dns || {};
  const web = design.members;
  const lbOn = web.length >= 2;
  const st = design.storage;
  const db = design.database;
  const storageCopies = st.type === 'glusterfs' ? ((st.servers || []).length ? st.servers : web.filter((m) => (byId[m]?.roles || []).includes('storage'))) : [];
  const memberRegions = [...new Map(web.map((m) => byId[m]?.region).filter(Boolean).map((r) => [r.toLowerCase(), r])).values()];
  const geoPossible = lbOn && memberRegions.length >= 2;
  const geoOn = design.entry.mode === 'geodns';
  const geoReady = geoOn && (design.entry.rules || []).length > 0 && design.entry.rules.every((r) => r.region && r.match.length);
  const lockNote = locked && <p className="text-xs text-warning">The group is {current.status}: its servers, files and databases can't change until it is taken down (Servers → High availability).</p>;
  const storageOK = st.type === 'juicefs' ? !!st.endpoint && (st.has_keys || (design.access_key && design.secret_key))
    : st.type === 'nfs' ? !!st.server : storageCopies.length >= 2;
  const dbReplicas = db.members.filter((m) => m !== design.data_server);
  const voters = [...new Set([...web, ...db.members, design.data_server, design.witness].filter(Boolean))];
  const autoFailover = db.mode === 'replica' && dbReplicas.length > 0 && voters.length >= 3;
  const dbOK = !!design.data_server && (db.mode === 'single' || dbReplicas.length >= 1);
  const names = (ids) => ids.map((m) => byId[m]?.name || m).join(', ');
  const savedDNS = dns.servers || [];
  const dnsServers = dnsSel ?? savedDNS;
  const dnsDirty = dnsSel !== null && dnsSel.join(',') !== savedDNS.join(',');
  const dnsDedicated = dnsServers.length > 0 || dnsPick;
  const setDNS = (list) => { setDnsSel(list); if (!list.length) setDnsPick(false); };
  const layout = design.layout || {};
  const present = { cdn: !!layout.cdn, geo: geoOn || !!layout.geo };
  const defaults = defaultLayout(present);
  const posOf = (id) => (Array.isArray(layout[id]) ? { x: layout[id][0], y: layout[id][1] } : defaults[id]);

  // ---- What each node is, its state and its settings --------------------------------
  const defs = {
    visitors: {
      icon: Users, color: 'text-sky-500', title: 'Visitors', trigger: true,
      what: 'Where every request starts: someone opens one of the group\'s domains.',
      sub: domainsText.trim() ? domainsText.split(/[\s,]+/).filter(Boolean).slice(0, 2).join(', ') : 'Set the domains (Load balancer)',
      status: domainsText.trim() ? null : { tone: 'todo', text: 'No domains yet' },
      body: (
        <>
          <p>This canvas is the path a visitor's request takes, left to right. Click any node to see what it does and change it; press <b>How it works</b> in a node to watch a request travel through it.</p>
          <ol className="list-decimal space-y-1 pl-4 text-xs text-muted-foreground">
            <li>Start from <b>Templates</b> (designs suggested from your servers), or drag servers from the left panel onto <b>DNS</b>, <b>Web servers</b>, <b>Files</b> and <b>Databases</b>.</li>
            <li>Add optional nodes (CDN, GeoDNS) from <b>Add nodes</b>; remove them with Delete.</li>
            <li>Set the domains and health check in <b>Load balancer</b>.</li>
            <li>Nodes with <AlertTriangle className="inline h-3 w-3 text-warning" /> still need something.</li>
            <li>Press <b>Test request</b> to play a request through your design, then Save and Build.</li>
          </ol>
        </>
      ),
    },
    cdn: {
      icon: Cloud, color: 'text-orange-500', title: 'CDN', optional: true,
      what: 'Puts Cloudflare in front: visitors reach the nearest Cloudflare city, which caches files and hides your servers\' IPs.',
      sub: 'Cloudflare · per domain',
      status: { tone: 'off', text: 'Per domain' },
      body: (
        <>
          <p>The CDN is turned on per domain from the Cloudflare page: AKpanel creates the zone, copies the records, turns on the proxy and forces HTTPS. It works with the load balancer: Cloudflare in front, the healthy web servers behind.</p>
          <p className="text-xs text-muted-foreground">Cloudflare's own load balancing (instead of DNS round-robin) is not available yet.</p>
          <Button asChild size="sm" variant="outline"><Link to="/cloudflare"><ExternalLink />Open the Cloudflare page</Link></Button>
        </>
      ),
    },
    dns: {
      icon: Search, color: 'text-violet-500', title: 'DNS',
      what: 'Which servers answer "where is this domain?" — every server of the cluster, or the DNS servers you choose (cluster-wide).',
      drop: true, count: dnsServers.length,
      sub: dnsServers.length ? `ns1 ${names([dnsServers[0]])}${dnsServers[1] ? ` · ns2 ${names([dnsServers[1]])}` : ''}` : dnsPick ? 'Drop DNS servers here' : 'Every server answers',
      status: dnsDedicated
        ? (dnsServers.length >= 2 ? { tone: 'on', text: `${dnsServers.length} DNS servers` } : { tone: 'todo', text: dnsServers.length ? 'One DNS server: add a second' : 'Choose the DNS servers' })
        : dns.active ? { tone: 'on', text: `Every server · ${dns.zones || 0} zones` } : { tone: 'off', text: 'Starts with a second server' },
      body: (
        <>
          <div className="grid gap-2">
            <Choice active={!dnsDedicated} title="Every server (default)" text="Every server of the cluster is a nameserver for every domain: the server hosting an account keeps the zone, the others keep a signed copy and answer the same."
              onSelect={() => setDNS([])} onExplain={() => show('dns')} />
            <Choice active={dnsDedicated} title="Dedicated DNS servers" text="Like a DNS provider (Cloudflare): only the servers you choose answer DNS and carry ns1/ns2. The others keep their zones hidden and send every change to them."
              onSelect={() => ask('dns-dedicated', () => setDnsPick(true))} onExplain={() => show('dns-dedicated')} />
          </div>
          {dnsDedicated && (
            <div className="space-y-1">
              <Label className="text-xs">DNS servers, in order (dns role) — the first is ns1, the second ns2. Choose two.</Label>
              <ServerChips servers={servers} value={dnsServers} role="dns" onChange={setDNS} />
              {dnsServers.length === 1 && <p className="text-[11px] text-warning">With one DNS server, every domain stops resolving while it is down.</p>}
            </div>
          )}
          <p className="text-[11px] text-muted-foreground">This setting is for the whole cluster: it applies to every domain, not only this group.{dns.ns_ips?.length ? ` ns1/ns2 point at ${dns.ns_ips.join(' and ')} now.` : ''}</p>
          {dnsDirty && (
            <div className="flex flex-wrap items-center gap-2 rounded-lg border border-primary/40 bg-primary/5 p-2">
              <p className="flex-1 text-xs">Not applied yet: Save, or apply it to the cluster now.</p>
              <Button size="sm" onClick={() => saveDNS.mutate(dnsSel)} disabled={saveDNS.isPending}>{saveDNS.isPending ? <Loader2 className="animate-spin" /> : <CheckCircle2 />}Apply to the cluster</Button>
              <Button size="sm" variant="ghost" onClick={() => { setDnsSel(null); setDnsPick(false); }}>Undo</Button>
            </div>
          )}
          {dns.active && <p className="text-xs text-muted-foreground">{dns.local || 0} zones mastered here, {dns.secondary || 0} served here as copies{dns.conflicts?.length ? ` · ${dns.conflicts.length} conflicts` : ''}.</p>}
          {dns.last_error && <p className="text-xs text-destructive">{dns.last_error}</p>}
          <Button asChild size="sm" variant="outline"><Link to="/servers"><ExternalLink />DNS status on the Servers page</Link></Button>
        </>
      ),
    },
    geo: {
      icon: MapPin, color: 'text-emerald-500', title: 'GeoDNS', optional: true, dim: !geoOn,
      what: 'Sends each visitor to the group\'s servers in their part of the world, decided by a GeoIP database stored on every server.',
      status: geoOn ? (geoReady ? { tone: 'on', text: `On · ${design.entry.rules.length} rule(s)` } : { tone: 'todo', text: 'Rules to finish' })
        : geoPossible ? { tone: 'off', text: 'Off · optional' } : { tone: 'off', text: 'Off · needs 2 regions' },
      body: (
        <GeoSection design={design} set={set} regions={memberRegions} lbOn={lbOn} geo={dns.geo} health={current?.health}
          onEnable={() => ask('geo', () => set((n) => {
            n.entry.mode = 'geodns';
            n.entry.health_check = true;
            if (!n.entry.rules?.length) n.entry.rules = [{ region: memberRegions[0] || '', match: [] }];
          }), 'I understand — turn on GeoDNS')}
          onDisable={() => set((n) => { n.entry.mode = 'roundrobin'; })} />
      ),
    },
    lb: {
      icon: Shuffle, color: 'text-primary', title: 'Load balancer',
      what: 'Spreads visitors over the group\'s web servers and takes a server out when it stops answering.',
      status: lbOn ? { tone: 'on', text: design.entry.health_check ? 'On · health checks' : 'On · no health check' } : { tone: 'todo', text: 'Needs 2 web servers' },
      body: (
        <>
          <p>The domains below answer with the addresses of the group's healthy web servers (round-robin DNS, 60-second TTL; by visitor location when GeoDNS is on). It is on as soon as the group has two or more web servers.</p>
          <div className="space-y-1"><Label className="text-xs">Domains this group serves (comma or space separated)</Label>
            <Input value={domainsText} onChange={(e) => setDomainsText(e.target.value)} className="font-mono text-xs" placeholder="shop.com, www.shop.com" />
            <p className="text-[11px] text-muted-foreground">Their A records are managed by the load balancer once the group is built.</p></div>
          <div className="flex items-center justify-between gap-3 rounded-lg border bg-card p-3">
            <div>
              <p className="font-medium">Health checks</p>
              <p className="text-xs text-muted-foreground">Every 30 s the primary asks each web server for a page; a server that fails is removed until it answers again.</p>
            </div>
            <Switch checked={design.entry.health_check}
              onCheckedChange={(v) => {
                if (v) ask('lb', () => set((n) => { n.entry.health_check = true; }), 'I understand — turn on health checks');
                else if (geoOn) toast.message('GeoDNS needs the health check: turn GeoDNS off first.');
                else set((n) => { n.entry.health_check = false; });
              }} />
          </div>
          {design.entry.health_check && (
            <div className="space-y-1"><Label className="text-xs">Page to check (any answer below 500 counts as up)</Label>
              <Input value={design.entry.path} onChange={(e) => set((n) => { n.entry.path = e.target.value; })} className="max-w-xs font-mono text-xs" placeholder="/health" /></div>
          )}
        </>
      ),
    },
    web: {
      icon: Globe, color: 'text-blue-500', title: 'Web servers', count: web.length, drop: true,
      what: 'The servers that run the group\'s websites. Each request lands on one of them.',
      sub: web.length ? names(web) : 'Drop servers here',
      status: web.length >= 2 ? { tone: 'on', text: `${web.length} servers` } : { tone: 'todo', text: `${web.length} of 2 needed` },
      body: (
        <>
          <p>Two or more servers with the web role. Every one runs the same sites from the same files and databases. Click to add or remove, or drag from the Servers panel.</p>
          <ServerChips servers={servers} value={web} role="web" disabled={locked}
            onChange={(v) => (v.length > web.length ? ask('web', () => set((n) => { n.members = v; })) : set((n) => { n.members = v; }))} />
          {lockNote}
        </>
      ),
    },
    storage: {
      icon: HardDrive, color: 'text-amber-500', title: 'Files', end: true, drop: true,
      count: st.type === 'glusterfs' ? storageCopies.length : st.type === 'nfs' && st.server ? 1 : 0,
      what: 'Where the sites\' files and uploads live, so every web server sees the same files.',
      sub: { juicefs: 'S3 bucket (JuiceFS)', glusterfs: storageCopies.length ? `Copies on ${names(storageCopies)}` : 'Replicated · drop servers', nfs: st.server ? `On ${names([st.server])}` : 'One server · drop it here' }[st.type],
      status: storageOK ? { tone: 'on', text: { juicefs: 'S3 bucket', glusterfs: `${storageCopies.length} copies`, nfs: 'One server' }[st.type] } : { tone: 'todo', text: 'To finish' },
      body: (
        <>
          <div className="grid gap-2">
            {[
              ['juicefs', 'Object storage (S3)', 'One copy in a bucket; each server caches what it reads. Best for many servers.'],
              ['glusterfs', 'Replicated', 'A full copy on each chosen web server. No outside service.'],
              ['nfs', 'One storage server', 'Simple and fast; that server is a single point of failure.'],
            ].map(([k, t, x]) => (
              <Choice key={k} active={st.type === k} disabled={locked} title={t} text={x}
                onSelect={() => ask(`storage-${k}`, () => set((n) => { n.storage.type = k; }))}
                onExplain={() => show(`storage-${k}`)} />
            ))}
          </div>
          {st.type === 'juicefs' && (
            <div className="grid gap-2">
              <div className="space-y-1"><Label className="text-xs">Bucket URL</Label><Input disabled={locked} value={st.endpoint} onChange={(e) => set((n) => { n.storage.endpoint = e.target.value.trim(); })} placeholder="https://s3.eu-central-1.amazonaws.com/my-bucket" className="font-mono text-xs" /></div>
              <div className="space-y-1"><Label className="text-xs">Access key {st.has_keys && <span className="text-success">(stored)</span>}</Label><Input disabled={locked} value={design.access_key} onChange={(e) => set((n) => { n.access_key = e.target.value; })} className="font-mono text-xs" /></div>
              <div className="space-y-1"><Label className="text-xs">Secret key</Label><Input disabled={locked} type="password" value={design.secret_key} onChange={(e) => set((n) => { n.secret_key = e.target.value; })} className="font-mono text-xs" /></div>
              <div className="space-y-1"><Label className="text-xs">Local cache per server (GB)</Label><Input disabled={locked} type="number" min={1} value={st.cache_gb} onChange={(e) => set((n) => { n.storage.cache_gb = Math.max(1, parseInt(e.target.value, 10) || 1); })} className="max-w-[8rem] font-mono" /></div>
            </div>
          )}
          {st.type === 'glusterfs' && (
            <div className="space-y-1">
              <Label className="text-xs">Web servers that keep a copy (storage role; three are safest)</Label>
              <ServerChips servers={servers.filter((s) => web.includes(s.id))} value={storageCopies} role="storage" disabled={locked}
                onChange={(v) => set((n) => { n.storage.servers = v; })} />
              {!web.length && <p className="text-[11px] text-muted-foreground">Add the web servers first.</p>}
            </div>
          )}
          {st.type === 'nfs' && (
            <div className="space-y-1">
              <Label className="text-xs">Storage server</Label>
              <ServerChips servers={servers} value={st.server ? [st.server] : []} role="storage" single disabled={locked}
                onChange={(v) => set((n) => { n.storage.server = v[0] || ''; })} />
            </div>
          )}
          {lockNote}
        </>
      ),
    },
    database: {
      icon: Database, color: 'text-rose-500', title: 'Databases', end: true, drop: true,
      count: (design.data_server ? 1 : 0) + (db.mode === 'replica' ? dbReplicas.length : 0),
      what: 'Where the sites\' databases live, and whether there are live copies.',
      sub: design.data_server ? `${db.mode === 'single' ? '' : 'Primary '}${names([design.data_server])}${db.mode === 'replica' && dbReplicas.length ? ` + ${dbReplicas.length} replica(s) · ${autoFailover ? 'auto failover' : 'manual failover'}` : ''}` : 'Drop the data server here',
      status: dbOK ? { tone: 'on', text: db.mode === 'single' ? 'One server' : `Primary + ${dbReplicas.length} replica(s)` } : { tone: 'todo', text: 'To finish' },
      body: (
        <>
          <div className="grid gap-2">
            <Choice active={db.mode === 'replica'} disabled={locked} title="Primary with replicas" text="Writes on the data server; replicas keep a live copy, ready to take over."
              onSelect={() => ask('db-replica', () => set((n) => { n.database.mode = 'replica'; }))} onExplain={() => show('db-replica')} />
            <Choice active={db.mode === 'single'} disabled={locked} title="One database server" text="Every web server connects to one server. No copies: keep backups."
              onSelect={() => ask('db-single', () => set((n) => { n.database.mode = 'single'; }))} onExplain={() => show('db-single')} />
            <Choice active={false} disabled title="Galera (every server writes)" text="It would merge each server's own panel database, so it is held back."
              badge={<Badge variant="outline" className="font-normal">Not available yet</Badge>} />
          </div>
          <div className="space-y-1">
            <Label className="flex items-center gap-1 text-xs"><Crown className="h-3 w-3 text-warning" />Data server — {db.mode === 'single' ? 'holds the databases' : 'the primary that takes the writes'}; also runs the file index and the sessions</Label>
            <ServerChips servers={servers} value={design.data_server ? [design.data_server] : []} role="database" single disabled={locked}
              onChange={(v) => set((n) => { n.data_server = v[0] || ''; if (n.database.mode === 'replica') n.database.members = n.database.members.filter((m) => m !== v[0]); })} />
          </div>
          {db.mode === 'replica' && (
            <div className="space-y-1">
              <Label className="text-xs">Replicas (database role, at least one)</Label>
              <ServerChips servers={servers.filter((s) => s.id !== design.data_server)} value={dbReplicas} role="database" disabled={locked}
                onChange={(v) => set((n) => { n.database.members = [n.data_server, ...v].filter(Boolean); })} />
            </div>
          )}
          {db.mode === 'replica' && (
            <FailoverPanel design={design} set={set} servers={servers} voters={voters} failover={current?.failover} current={current}
              byId={byId} onExplain={() => show('db-failover')} onPromote={(sid) => setPromote(sid)} />
          )}
          {lockNote}
        </>
      ),
    },
    sessions: {
      icon: Zap, color: 'text-red-500', title: 'Sessions', end: true,
      what: 'Keeps visitors signed in whichever web server answers.',
      sub: design.data_server ? `Redis on ${names([design.data_server])}` : 'Needs a data server',
      status: design.data_server ? { tone: 'on', text: 'Shared Redis' } : { tone: 'todo', text: 'Choose a data server' },
      body: <p>Logins and carts are kept in a shared Redis on the data server (Databases node). It is set up automatically when the group is built; there is nothing to choose.</p>,
    },
    wg: {
      icon: Lock, color: 'text-teal-500', title: 'Private network', topOut: true, trigger: true, end: true,
      what: 'An encrypted link between the servers, used for files, databases and sessions.',
      sub: wg.data?.enabled ? `WireGuard · ${wg.data.members?.length || 0} servers` : 'Off · turn on before building',
      status: wg.data?.enabled ? { tone: 'on', text: 'On' } : { tone: 'todo', text: 'Off' },
      body: (
        <>
          <p>Servers talk over WireGuard (interface akp0, 10.88.0.0/24, UDP 51888) instead of the open internet. Turn it on before building a group.</p>
          <Button asChild size="sm" variant="outline"><Link to="/servers"><ExternalLink />Manage it on the Servers page</Link></Button>
        </>
      ),
    },
  };
  defs.web.bottomIn = true;

  // ---- Test request: play a request through the design ------------------------------
  const runSteps = [
    { ids: ['visitors'], text: `A visitor opens ${domainsText.split(/[\s,]+/).filter(Boolean)[0] || 'one of the group\'s domains'}.` },
    ...(present.cdn ? [{ ids: ['cdn'], text: 'The domain is behind Cloudflare: the nearest Cloudflare city answers, serves cached files, and forwards the rest to your servers.' }] : []),
    { ids: ['dns'], text: dnsServers.length ? `Their resolver asks ns1/ns2 — ${names(dnsServers)} — the only servers that answer DNS.` : 'Their resolver asks the cluster\'s nameservers — any server answers with the same records.' },
    ...(geoOn ? [{ ids: ['geo'], text: 'GeoDNS looks the visitor\'s IP up in the local GeoIP database and picks the servers of their region.' }] : []),
    { ids: ['lb'], text: lbOn ? `The answer holds only the healthy web servers (${web.length} in the group${design.entry.health_check ? ', checked every 30 s' : ''}).` : 'One web server: nothing to balance — add a second one.' },
    { ids: ['web'], text: web.length ? `One of ${names(web)} runs the site.` : 'No web server yet — drop one on Web servers.' },
    { ids: ['storage', 'database', 'sessions', 'wg'], text: 'It reads the files, queries the database and checks the session, over the private network.' },
  ];
  useEffect(() => {
    if (run < 0) return undefined;
    const t = setTimeout(() => setRun((r) => (r + 1 >= runSteps.length + 3 ? -1 : r + 1)), run >= runSteps.length - 1 ? 1200 : 1100);
    return () => clearTimeout(t);
  }, [run, runSteps.length]);
  const ranIds = new Set(run < 0 ? [] : runSteps.slice(0, run + 1).flatMap((s) => s.ids));
  // A node that is off (GeoDNS) or per domain (CDN) is passed through: its edges light up too.
  const passIds = new Set([...ranIds, ...(ranIds.has('lb') && !geoOn ? ['geo'] : [])]);
  const onCanvas = (id) => !OPTIONAL[id] || present[id];
  const caption = run < 0 ? '' : runSteps[Math.min(run, runSteps.length - 1)].text;

  // ---- Nodes and edges ---------------------------------------------------------------
  const nodes = Object.entries(defs).filter(([id]) => onCanvas(id)).map(([id, d]) => ({
    id, type: 'flow', position: posOf(id), selected: selected === id, deletable: !!OPTIONAL[id],
    data: {
      icon: d.icon, color: d.color, label: d.title, sub: d.sub ?? d.status?.text, status: d.status, count: d.count,
      trigger: d.trigger, end: d.end, dim: d.dim, topOut: d.topOut, bottomIn: d.bottomIn,
      ran: ranIds.has(id), dropping: dropOn === id,
    },
  }));
  const edge = (source, target, { off, label, sourceHandle, targetHandle } = {}) => {
    const lit = passIds.has(source) && passIds.has(target);
    const color = lit ? 'hsl(var(--success))' : off ? 'hsl(var(--muted-foreground) / 0.45)' : 'hsl(var(--muted-foreground) / 0.8)';
    return {
      id: `${source}-${target}`, source, target, sourceHandle, targetHandle, animated: lit,
      markerEnd: { type: MarkerType.ArrowClosed, width: 14, height: 14, color },
      style: { stroke: color, strokeWidth: lit ? 2.5 : 1.75, strokeDasharray: off && !lit ? '6 5' : undefined },
      label, labelStyle: { fill: 'hsl(var(--muted-foreground))', fontSize: 10 }, labelBgStyle: { fill: 'hsl(var(--background))' }, labelBgPadding: [4, 2],
    };
  };
  const edges = [
    ...(present.cdn ? [edge('visitors', 'cdn'), edge('cdn', 'dns', { label: 'proxied' })] : [edge('visitors', 'dns')]),
    ...(present.geo ? [edge('dns', 'geo', { off: !geoOn }), edge('geo', 'lb', { off: !geoOn, label: geoOn ? 'by location' : 'off' })] : [edge('dns', 'lb')]),
    edge('lb', 'web', { label: lbOn ? (design.entry.health_check ? 'healthy only' : 'round-robin') : undefined }),
    edge('web', 'storage', { label: { juicefs: 'S3', glusterfs: 'replicated', nfs: 'NFS' }[st.type] }),
    edge('web', 'database', { label: db.mode === 'single' ? 'SQL' : 'writes → primary' }),
    edge('web', 'sessions'),
    edge('wg', 'web', { sourceHandle: 'top', targetHandle: 'bottom', off: !wg.data?.enabled, label: 'encrypted' }),
  ];

  const removeNode = (id) => {
    if (!OPTIONAL[id]) return;
    setDesign((d) => {
      const n = clone(d);
      delete n.layout?.[id];
      if (id === 'geo') n.entry.mode = 'roundrobin';
      return n;
    });
    if (selected === id) setSelected('');
  };
  const addNode = (id, at) => {
    if (present[id]) { setSelected(id); return; }
    const p = at || defaultLayout({ ...present, [id]: true })[id];
    setDesign((d) => ({ ...d, layout: { ...(d.layout || {}), [id]: [Math.round(p.x), Math.round(p.y)] } }));
    setSelected(id);
    if (id === 'geo' && geoPossible) {
      ask('geo', () => set((n) => {
        n.entry.mode = 'geodns';
        n.entry.health_check = true;
        if (!n.entry.rules?.length) n.entry.rules = [{ region: memberRegions[0] || '', match: [] }];
      }), 'I understand — turn on GeoDNS');
    } else if (id === 'cdn') {
      ask('cdn', () => {}, 'Got it');
    }
  };
  const onNodesChange = (changes) => {
    changes.filter((c) => c.type === 'remove').forEach((c) => removeNode(c.id));
    const moved = changes.filter((c) => c.type === 'position' && c.position);
    if (!moved.length) return;
    setDesign((d) => {
      const l = { ...(d.layout || {}) };
      moved.forEach((c) => { l[c.id] = [Math.round(c.position.x), Math.round(c.position.y)]; });
      return { ...d, layout: l };
    });
  };
  const tidy = () => {
    // Keep only which optional nodes are on the canvas, at their default places.
    const d = defaultLayout(present);
    setDesign((x) => ({ ...x, layout: Object.fromEntries(Object.keys(OPTIONAL).filter((id) => x.layout?.[id]).map((id) => [id, [d[id].x, d[id].y]])) }));
    setTimeout(() => fitView({ ...FIT, duration: 300 }), 30);
  };

  // ---- Drag a server from the panel onto a node ---------------------------------------
  const targetAt = (ev) => {
    const p = screenToFlowPosition({ x: ev.clientX, y: ev.clientY });
    return DROP_TARGETS.find((id) => {
      const q = posOf(id);
      return p.x >= q.x - 30 && p.x <= q.x + NODE + 30 && p.y >= q.y - 30 && p.y <= q.y + NODE + 50;
    }) || '';
  };
  const dropServer = (target, id) => {
    const s = byId[id];
    if (!s) return;
    if (target === 'dns') {
      if (!(s.roles || []).includes('dns')) { toast.error(`${s.name} has no dns role. Give it one on the Servers page.`); return; }
      setSelected('dns');
      if (!dnsServers.includes(id)) ask('dns-dedicated', () => setDNS([...dnsServers, id]));
      return;
    }
    if (locked) { toast.message(`The group is ${current.status}: take it down before changing its servers.`); return; }
    const role = target === 'web' ? 'web' : target === 'storage' ? 'storage' : 'database';
    if (!(s.roles || []).includes(role)) { toast.error(`${s.name} has no ${role} role. Give it one on the Servers page.`); return; }
    setSelected(target);
    if (target === 'web') {
      if (web.includes(id)) return;
      ask('web', () => set((n) => { n.members = [...n.members, id]; }));
    } else if (target === 'storage') {
      if (st.type === 'juicefs') { toast.message('Files are in an S3 bucket: choose "Replicated" or "One storage server" to place servers here.'); return; }
      if (st.type === 'nfs') set((n) => { n.storage.server = id; });
      else {
        if (!web.includes(id)) { toast.message(`Replicated copies live on the web servers: add ${s.name} to Web servers first.`); return; }
        set((n) => { n.storage.servers = [...new Set([...storageCopies, id])]; });
      }
    } else if (!design.data_server || db.mode === 'single') {
      set((n) => { n.data_server = id; n.database.members = [id, ...n.database.members.filter((m) => m !== id)]; });
    } else if (id !== design.data_server) {
      set((n) => { n.database.members = [...new Set([n.data_server, ...n.database.members, id])]; });
    }
  };

  if (cluster.isLoading || groups.isLoading) return <Skeleton className="h-[640px]" />;
  if (!ready) {
    return (
      <div className="space-y-3">
        <Card className="p-6 text-sm text-muted-foreground">The network settings live on the cluster's primary server.{cluster.data?.config?.role === 'node' ? '' : <> Create a cluster on the <Link to="/servers" className="text-primary underline">Servers</Link> page first.</>}</Card>
        {cluster.data?.config?.role === 'node' && <LocalFailover />}
      </div>
    );
  }

  const sel = selected && defs[selected];
  const SelIcon = sel?.icon;
  const sc = explain && SCENES[explain.id];
  const dark = typeof document !== 'undefined' && document.documentElement.classList.contains('dark');

  return (
    <div className="space-y-3">
      <Card className="flex flex-wrap items-end gap-2 p-3">
        <div className="space-y-1">
          <Label className="text-xs">Server group</Label>
          <Select value={groupID} onValueChange={(v) => { setGroupID(v); setSelected(''); }}>
            <SelectTrigger className="w-56"><SelectValue /></SelectTrigger>
            <SelectContent>
              <SelectItem value="new"><span className="flex items-center gap-1"><Plus className="h-3 w-3" />New group</span></SelectItem>
              {(groups.data || []).map((g) => <SelectItem key={g.id} value={g.id}>{g.name} · {g.status}</SelectItem>)}
            </SelectContent>
          </Select>
        </div>
        <div className="space-y-1"><Label className="text-xs">Name</Label><Input value={design.name} onChange={(e) => setDesign({ ...design, name: e.target.value })} className="w-44" placeholder="Europe HA" /></div>
        <div className="space-y-1"><Label className="text-xs">Region</Label><Input value={design.region} onChange={(e) => setDesign({ ...design, region: e.target.value })} className="w-36" placeholder="Germany" /></div>
        {current && (
          <Badge variant={failed.length ? 'warning' : 'success'} className="mb-2 gap-1 font-normal">
            {failed.length ? <XCircle className="h-3 w-3" /> : <CheckCircle2 className="h-3 w-3" />}
            {failed.length ? `${failed.length} check(s) to fix` : 'All checks pass'}
          </Badge>
        )}
        <div className="ml-auto flex gap-2">
          <Button variant="outline" onClick={() => setTemplatesOpen(true)}><LayoutTemplate />Templates</Button>
          <Button onClick={() => save.mutate()} disabled={save.isPending}>{save.isPending ? <Loader2 className="animate-spin" /> : <Save />}Save</Button>
          {current && <Button variant="outline" onClick={() => build.mutate()} disabled={!current.ready || locked || build.isPending} title={current.ready ? '' : 'Fix the checks first'}><Layers />Build</Button>}
        </div>
      </Card>
      <AdminTask id={taskID} onDone={() => qc.invalidateQueries({ queryKey: ['cluster'] })} />

      <div
        className="relative h-[calc(100vh-15rem)] min-h-[640px] overflow-hidden rounded-xl border bg-muted/20"
        onDragOver={(e) => {
          const types = e.dataTransfer.types;
          if (types.includes('application/akpanel-node')) { e.preventDefault(); e.dataTransfer.dropEffect = 'copy'; return; }
          if (!types.includes('application/akpanel-server')) return;
          e.preventDefault(); e.dataTransfer.dropEffect = 'copy';
          const t = targetAt(e); if (t !== dropOn) setDropOn(t);
        }}
        onDragLeave={(e) => { if (!e.currentTarget.contains(e.relatedTarget)) setDropOn(''); }}
        onDrop={(e) => {
          e.preventDefault();
          const nodeID = e.dataTransfer.getData('application/akpanel-node');
          if (nodeID && OPTIONAL[nodeID]) {
            const p = screenToFlowPosition({ x: e.clientX, y: e.clientY });
            addNode(nodeID, { x: p.x - NODE / 2, y: p.y - NODE / 2 });
            return;
          }
          const id = e.dataTransfer.getData('application/akpanel-server');
          const t = targetAt(e);
          setDropOn('');
          if (!id) return;
          if (t) dropServer(t, id);
          else toast.message('Drop the server on DNS, Web servers, Files or Databases.');
        }}
      >
        <ReactFlow
          nodes={nodes}
          edges={edges}
          nodeTypes={nodeTypes}
          onNodesChange={onNodesChange}
          onNodeClick={(_, n) => setSelected(n.id)}
          onPaneClick={() => setSelected('')}
          nodesConnectable={false}
          deleteKeyCode={['Backspace', 'Delete']}
          edgesFocusable={false}
          elementsSelectable
          fitView
          fitViewOptions={FIT}
          minZoom={0.35}
          maxZoom={1.6}
          proOptions={{ hideAttribution: true }}
          colorMode={dark ? 'dark' : 'light'}
        >
          <Background variant={BackgroundVariant.Dots} gap={22} size={1.6} />
          <Controls showInteractive={false} position="bottom-left">
            <ControlButton onClick={tidy} title="Tidy up" aria-label="Tidy up"><LayoutGrid /></ControlButton>
          </Controls>
        </ReactFlow>

        {/* Left panel, like n8n's nodes panel: servers to drag onto nodes, and optional nodes to add. */}
        <div className={cn('absolute left-3 top-3 z-10 transition-all', palette ? 'w-60' : 'w-auto')}>
          {palette ? (
            <Card className="max-h-[calc(100%-6rem)] overflow-hidden shadow-lg">
              <div className="flex items-center gap-1 border-b p-1.5">
                {[['servers', Server, 'Servers'], ['nodes', Plus, 'Add nodes']].map(([k, Icon, label]) => (
                  <button key={k} type="button" onClick={() => setPaletteTab(k)}
                    className={cn('flex flex-1 items-center justify-center gap-1 whitespace-nowrap rounded-md px-1.5 py-1 text-xs font-medium transition-colors', paletteTab === k ? 'bg-muted text-foreground' : 'text-muted-foreground hover:text-foreground')}>
                    <Icon className="h-3.5 w-3.5" />{label}
                  </button>
                ))}
                <Button size="icon" variant="ghost" className="h-6 w-6" onClick={() => setPalette(false)} aria-label="Hide panel"><ChevronLeft /></Button>
              </div>
              {paletteTab === 'servers' ? (
                <>
                  <p className="px-3 pt-2 text-[10.5px] leading-snug text-muted-foreground">Drag onto DNS, Web servers, Files or Databases.</p>
                  <div className="max-h-[22rem] space-y-1.5 overflow-y-auto p-2">
                    {servers.map((s) => {
                      const inUse = web.includes(s.id) || design.data_server === s.id || db.members.includes(s.id) || storageCopies.includes(s.id) || st.server === s.id || dnsServers.includes(s.id);
                      return (
                        <div key={s.id} draggable
                          onDragStart={(e) => { e.dataTransfer.setData('application/akpanel-server', s.id); e.dataTransfer.effectAllowed = 'copy'; }}
                          onDragEnd={() => setDropOn('')}
                          className="flex cursor-grab items-start gap-1.5 rounded-lg border bg-card px-2 py-1.5 text-xs transition-colors hover:border-primary/50 active:cursor-grabbing">
                          <GripVertical className="mt-0.5 h-3.5 w-3.5 shrink-0 text-muted-foreground/60" />
                          <div className="min-w-0 flex-1">
                            <p className="flex items-center gap-1.5 font-medium">
                              <span className={cn('h-1.5 w-1.5 shrink-0 rounded-full', s.online ? 'bg-success' : 'bg-destructive')} />
                              <span className="truncate">{s.name}</span>
                              {inUse && <CheckCircle2 className="ml-auto h-3 w-3 shrink-0 text-primary" />}
                            </p>
                            <p className="truncate text-[10px] text-muted-foreground">{s.region || 'no region'} · {(s.roles || []).join(', ') || 'no roles'}</p>
                          </div>
                        </div>
                      );
                    })}
                  </div>
                </>
              ) : (
                <>
                  <p className="px-3 pt-2 text-[10.5px] leading-snug text-muted-foreground">Drag a node onto the canvas, or click it. Remove one with Delete or its panel's trash button.</p>
                  <div className="space-y-1.5 p-2">
                    {Object.entries(OPTIONAL).map(([id, o]) => {
                      const Icon = o.icon;
                      const on = present[id];
                      return (
                        <div key={id} draggable={!on}
                          onDragStart={(e) => { e.dataTransfer.setData('application/akpanel-node', id); e.dataTransfer.effectAllowed = 'copy'; }}
                          onClick={() => addNode(id)}
                          className={cn('flex cursor-grab items-start gap-2 rounded-lg border bg-card p-2 text-xs transition-colors hover:border-primary/50 active:cursor-grabbing', on && 'cursor-pointer opacity-60')}>
                          <span className="flex h-8 w-8 shrink-0 items-center justify-center rounded-lg border bg-muted/40"><Icon className={cn('h-4 w-4', o.color)} /></span>
                          <div className="min-w-0 flex-1">
                            <p className="flex items-center gap-1 font-medium">{o.title}{on && <Badge variant="outline" className="ml-auto h-4 px-1 text-[9px] font-normal">on canvas</Badge>}</p>
                            <p className="text-[10px] leading-snug text-muted-foreground">{o.text}</p>
                          </div>
                        </div>
                      );
                    })}
                    <div className="rounded-lg border border-dashed p-2 text-[10px] leading-snug text-muted-foreground">
                      Dedicated DNS servers: drag servers with the dns role onto the <b>DNS</b> node.
                    </div>
                  </div>
                </>
              )}
            </Card>
          ) : (
            <Button size="sm" variant="secondary" className="shadow-lg" onClick={() => setPalette(true)}><Plus />Servers &amp; nodes<ChevronRight /></Button>
          )}
        </div>

        {/* Test request (bottom centre), like n8n's "Test workflow". */}
        <div className="pointer-events-none absolute inset-x-0 bottom-4 z-10 flex flex-col items-center gap-2 px-4">
          {caption && <p className="pointer-events-auto max-w-xl rounded-lg border bg-card/95 px-3 py-2 text-center text-xs shadow-lg backdrop-blur">{caption}</p>}
          <Button className="pointer-events-auto shadow-lg" onClick={() => { setSelected(''); setRun(run >= 0 ? -1 : 0); }}>
            {run >= 0 ? <X /> : <Play />}{run >= 0 ? 'Stop' : 'Test request'}
          </Button>
        </div>

        {/* Node settings (right), like n8n's node details view. */}
        {sel && (
          <Card className="absolute bottom-3 right-3 top-3 z-20 flex w-[26rem] max-w-[calc(100%-1.5rem)] flex-col overflow-hidden shadow-2xl">
            <div className="flex items-start gap-3 border-b p-3">
              <span className="flex h-10 w-10 shrink-0 items-center justify-center rounded-xl border bg-muted/40"><SelIcon className={cn('h-5 w-5', sel.color)} /></span>
              <div className="min-w-0 flex-1">
                <p className="flex flex-wrap items-center gap-2 font-semibold">
                  {sel.title}
                  {sel.status && <Badge variant={TONE[sel.status.tone]} className="font-normal">{sel.status.text}</Badge>}
                </p>
                <p className="text-xs text-muted-foreground">{sel.what}</p>
              </div>
              {OPTIONAL[selected] && <Button size="icon" variant="ghost" className="h-7 w-7 text-muted-foreground hover:text-destructive" onClick={() => removeNode(selected)} aria-label="Remove from the canvas" title="Remove from the canvas"><Trash2 /></Button>}
              <Button size="icon" variant="ghost" className="h-7 w-7" onClick={() => setSelected('')} aria-label="Close"><X /></Button>
            </div>
            {SCENES[selected] && (
              <div className="border-b px-3 py-2">
                <Button size="sm" variant="outline" onClick={() => show(selected, { onConfirm: () => markUnderstood(selected), label: 'Got it' })}><PlayCircle />How it works</Button>
              </div>
            )}
            <div className="flex-1 space-y-3 overflow-y-auto p-3 text-sm">{sel.body}</div>
            {current && selected === 'visitors' && failed.length > 0 && (
              <div className="space-y-1 border-t p-3">
                {failed.slice(0, 8).map((c, i) => <p key={i} className="text-[11px] text-destructive">{c.server}: {c.title}</p>)}
              </div>
            )}
          </Card>
        )}

        {/* Checks (bottom right) when no node is open. */}
        {!sel && current && (failed.length > 0 || current.health?.serving?.length > 0) && (
          <Card className="absolute bottom-4 right-3 z-10 hidden max-w-xs space-y-1 p-3 shadow-lg md:block">
            <p className="flex items-center gap-1.5 text-xs font-semibold">
              {failed.length ? <XCircle className="h-3.5 w-3.5 text-destructive" /> : <CheckCircle2 className="h-3.5 w-3.5 text-success" />}
              {failed.length ? `${failed.length} check(s) to fix before building` : 'All checks pass'}
            </p>
            {failed.slice(0, 6).map((c, i) => <p key={i} className="text-[11px] text-destructive">{c.server}: {c.title}</p>)}
            {current.health?.serving?.length > 0 && <p className="text-[11px] text-muted-foreground">Serving now: {current.health.serving.join(', ')}</p>}
          </Card>
        )}
      </div>

      <AlertDialog open={!!promote} onOpenChange={(o) => { if (!o) setPromote(''); }}>
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>Make {names([promote])} the data server?</AlertDialogTitle>
            <AlertDialogDescription>
              Only do this when {names([design.data_server])} is really down. {names([promote])} stops replicating, becomes writable, and every server of the group points akp-data-{groupID} at it.
              Writes the old data server had not sent yet are lost; when it comes back it is seeded again from {names([promote])}. AKpanel refuses if the old data server's database still answers.
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel>Cancel</AlertDialogCancel>
            <AlertDialogAction onClick={(e) => { e.preventDefault(); promoteM.mutate(promote); }} disabled={promoteM.isPending}>
              {promoteM.isPending ? <Loader2 className="animate-spin" /> : <Crown />}Promote
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
      <TemplatesDialog open={templatesOpen} onOpenChange={setTemplatesOpen} servers={servers} locked={locked}
        onApply={(t) => {
          if (!t.cluster) {
            set((n) => {
              t.apply(n);
              n.layout = Object.fromEntries(Object.entries(n.layout || {}).filter(([k]) => !OPTIONAL[k] || k === 'cdn'));
            });
          }
          if (t.dns) { setDnsPick(true); setDnsSel(t.dns); }
          setSelected(t.cluster ? 'dns' : '');
          setTimeout(() => fitView({ ...FIT, duration: 300 }), 60);
          toast.success(`"${t.title}" is on the canvas. Check each node, then Save.`);
        }} />
      <FlowExplainer scene={sc} open={!!sc} onOpenChange={(o) => { if (!o) setExplain(null); }}
        onConfirm={explain?.onConfirm} confirmLabel={explain?.label || 'I understand — use this'} />
    </div>
  );
}

/** NetworkDesigner: the cluster's network as an n8n-style canvas with animated explanations. */
export default function NetworkDesigner() {
  return (
    <div className="space-y-4">
      <PageHeader
        title="Network"
        description="How a visitor's request reaches your websites, drawn left to right: CDN, DNS, GeoDNS, the load balancer, the web servers, files, databases and sessions. Click a node to set it up, drag servers onto it, or press Test request to watch a request travel."
      />
      <ReactFlowProvider><Designer /></ReactFlowProvider>
    </div>
  );
}
