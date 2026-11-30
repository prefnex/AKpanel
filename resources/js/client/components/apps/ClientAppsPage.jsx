import { useEffect, useMemo, useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { toast } from 'sonner';
import { AppWindow, ExternalLink, Loader2, LogIn, Plus, Settings2 } from 'lucide-react';
import { Button } from '@/components/ui/button';
import { Badge } from '@/components/ui/badge';
import { Card } from '@/components/ui/card';
import { Input } from '@/components/ui/input';
import { InputGroup } from '@/components/ui/input-group';
import { Label } from '@/components/ui/label';
import { Skeleton } from '@/components/ui/skeleton';
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select';
import {
  Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle,
} from '@/components/ui/dialog';
import PageHeader from '@/components/app/PageHeader';
import EmptyState from '@/components/app/EmptyState';
import { api } from '@/lib/api';
import { PasswordInput, generatePassword } from '../clientUI';
import { useDomains } from '../domains/shared';
import { TaskProgress, useClientTask } from '../mail/shared';
import AppManager from './AppManager';

// Brand-neutral monograms so the catalog never ships third-party logos.
const MONO = { wordpress: 'Wp', joomla: 'Jo', drupal: 'Dr', laravel: 'La', symfony: 'Sy', codeigniter: 'Ci' };
const LOCALES = { en_US: 'English', ar: 'العربية', fr_FR: 'Français', de_DE: 'Deutsch', es_ES: 'Español', tr_TR: 'Türkçe', it_IT: 'Italiano', pt_BR: 'Português (BR)', ru_RU: 'Русский', nl_NL: 'Nederlands' };

export function AppMark({ app, className = 'h-10 w-10 text-sm' }) {
  return <div className={`flex shrink-0 items-center justify-center rounded-lg border bg-muted/50 font-semibold text-foreground ${className}`}>{MONO[app] || app?.slice(0, 2)}</div>;
}

function InstallDialog({ def, username, onClose, onStarted }) {
  const domains = useDomains();
  const sites = useMemo(() => (domains.data || []).filter((d) => d.kind !== 'alias' && d.site_type !== 'proxy'), [domains.data]);
  const [f, setF] = useState({});
  useEffect(() => {
    if (def) setF({ domain: '', path: '', site_title: '', admin_user: 'admin', admin_password: generatePassword(16), admin_email: '', locale: 'en_US', db_name: '', db_user: '', db_password: '' });
  }, [def]);
  useEffect(() => { if (def && !f.domain && sites.length) setF((x) => ({ ...x, domain: sites[0].domain, admin_email: x.admin_email || `admin@${sites[0].domain}` })); }, [def, sites, f.domain]);
  const set = (k) => (v) => setF((x) => ({ ...x, [k]: v }));
  const install = useMutation({
    mutationFn: () => api.post('/api/client/apps/install', { app: def.id, ...f, path: def.framework ? '' : f.path }),
    onSuccess: (r) => { onStarted(r.data.task_id); onClose(); },
    onError: (e) => toast.error(e.message, { duration: 12000 }),
  });
  const site = sites.find((s) => s.domain === f.domain);
  return (
    <Dialog open={!!def} onOpenChange={(o) => !o && onClose()}>
      <DialogContent className="max-h-[90vh] overflow-y-auto sm:max-w-xl">
        <DialogHeader>
          <DialogTitle className="flex items-center gap-3">{def && <AppMark app={def.id} className="h-9 w-9 text-xs" />}Install {def?.name}</DialogTitle>
          <DialogDescription>{def?.description} Needs PHP {def?.min_php}+.</DialogDescription>
        </DialogHeader>
        <form onSubmit={(e) => { e.preventDefault(); install.mutate(); }} className="space-y-5">
          <section className="space-y-3">
            <p className="text-sm font-medium">Where</p>
            <div className="grid gap-3 sm:grid-cols-2">
              <div className="space-y-2">
                <Label>Domain</Label>
                <Select value={f.domain || ''} onValueChange={set('domain')}>
                  <SelectTrigger><SelectValue placeholder="Domain" /></SelectTrigger>
                  <SelectContent>{sites.map((s) => <SelectItem key={s.domain} value={s.domain}>{s.domain} · PHP {s.php_version}</SelectItem>)}</SelectContent>
                </Select>
              </div>
              {!def?.framework && (
                <div className="space-y-2">
                  <Label htmlFor="app-path">Folder <span className="font-normal text-muted-foreground">(optional)</span></Label>
                  <InputGroup id="app-path" value={f.path || ''} onChange={(e) => set('path')(e.target.value.replace(/^\/+/, ''))} prefix="/" placeholder="blog" />
                </div>
              )}
            </div>
            {def?.framework ? (
              <p className="text-xs text-muted-foreground">{def.name} goes into <span className="font-mono">domains/{f.domain}/{def.folder}</span> and {f.domain} will serve its <span className="font-mono">{def.public_dir}/</span> folder. The current site files are kept.</p>
            ) : (
              <p className="text-xs text-muted-foreground">Address: <span className="font-mono">https://{f.domain}/{f.path}</span>{site ? <> · files in <span className="font-mono">{site.document_root}{f.path ? `/${f.path}` : ''}</span> (must be empty)</> : null}</p>
            )}
          </section>

          {(def?.needs_admin || def?.id === 'wordpress' || def?.id === 'laravel') && (
            <section className="space-y-3">
              <p className="text-sm font-medium">Site</p>
              <div className="grid gap-3 sm:grid-cols-2">
                <div className="space-y-2">
                  <Label htmlFor="app-title">Site name</Label>
                  <Input id="app-title" value={f.site_title || ''} onChange={(e) => set('site_title')(e.target.value)} placeholder="My site" />
                </div>
                {def?.id === 'wordpress' && (
                  <div className="space-y-2">
                    <Label>Language</Label>
                    <Select value={f.locale} onValueChange={set('locale')}>
                      <SelectTrigger><SelectValue /></SelectTrigger>
                      <SelectContent>{Object.entries(LOCALES).map(([k, v]) => <SelectItem key={k} value={k}>{v}</SelectItem>)}</SelectContent>
                    </Select>
                  </div>
                )}
              </div>
            </section>
          )}

          {def?.needs_admin && (
            <section className="space-y-3">
              <p className="text-sm font-medium">Administrator</p>
              <div className="grid gap-3 sm:grid-cols-2">
                <div className="space-y-2">
                  <Label htmlFor="app-admin">User name</Label>
                  <Input id="app-admin" value={f.admin_user || ''} onChange={(e) => set('admin_user')(e.target.value)} required />
                </div>
                <div className="space-y-2">
                  <Label htmlFor="app-email">Email</Label>
                  <Input id="app-email" type="email" value={f.admin_email || ''} onChange={(e) => set('admin_email')(e.target.value)} required />
                </div>
              </div>
              <div className="space-y-2">
                <Label htmlFor="app-pass">Password</Label>
                <PasswordInput id="app-pass" value={f.admin_password || ''} onChange={set('admin_password')} required />
              </div>
            </section>
          )}

          {def?.needs_db && (
            <section className="space-y-3">
              <p className="text-sm font-medium">Database <span className="font-normal text-muted-foreground">— created for you; leave empty for generated names</span></p>
              <div className="grid gap-3 sm:grid-cols-2">
                <div className="space-y-2">
                  <Label htmlFor="app-db">Database name</Label>
                  <InputGroup id="app-db" value={f.db_name || ''} onChange={(e) => set('db_name')(e.target.value.toLowerCase().replace(/[^a-z0-9_]/g, ''))} prefix={`${username}_`} placeholder="auto" maxLength={16} />
                </div>
                <div className="space-y-2">
                  <Label htmlFor="app-dbu">Database user</Label>
                  <InputGroup id="app-dbu" value={f.db_user || ''} onChange={(e) => set('db_user')(e.target.value.toLowerCase().replace(/[^a-z0-9_]/g, ''))} prefix={`${username}_`} placeholder="same as database" maxLength={16} />
                </div>
              </div>
              <div className="space-y-2">
                <Label htmlFor="app-dbp">Database password <span className="font-normal text-muted-foreground">(optional)</span></Label>
                <PasswordInput id="app-dbp" value={f.db_password || ''} onChange={set('db_password')} placeholder="Generated when empty" />
              </div>
            </section>
          )}
          <DialogFooter>
            <Button type="button" variant="outline" onClick={onClose}>Cancel</Button>
            <Button type="submit" disabled={install.isPending || !f.domain}>{install.isPending && <Loader2 className="animate-spin" />}Install {def?.name}</Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}

export default function ClientAppsPage({ username }) {
  const qc = useQueryClient();
  const q = useQuery({ queryKey: ['client', 'apps'], queryFn: () => api.get('/api/client/apps').then((r) => r.data) });
  const [installing, setInstalling] = useState(null);
  const [taskID, setTaskID] = useState('');
  const [managing, setManaging] = useState(null);
  const task = useClientTask(taskID).data;
  useEffect(() => { if (task?.status === 'completed' || task?.status === 'failed') qc.invalidateQueries({ queryKey: ['client'] }); }, [task?.status, qc]);

  const login = async (a) => {
    const w = window.open('about:blank', '_blank');
    try {
      const r = await api.get(`/api/client/apps/login?id=${a.id}`);
      if (w) w.location.href = r.data.url; else window.location.href = r.data.url;
    } catch (e) {
      w?.close();
      toast.error(e.message);
    }
  };

  const catalog = q.data?.catalog || [];
  const installed = q.data?.installed || [];
  const groups = catalog.reduce((acc, d) => ({ ...acc, [d.category]: [...(acc[d.category] || []), d] }), {});

  return (
    <div className="space-y-8">
      <PageHeader title="Applications" description="Install WordPress, Laravel and more in one step — database included — and manage them from here." />
      <TaskProgress id={taskID} />

      <section className="space-y-3">
        <h2 className="text-sm font-semibold">Installed</h2>
        {q.isLoading ? <Skeleton className="h-24" /> : !installed.length ? (
          <EmptyState icon={AppWindow} title="No applications yet" description="Pick one below to install it on a domain." />
        ) : (
          <Card className="divide-y">
            {installed.map((a) => (
              <div key={a.id} className="flex flex-col gap-3 p-4 md:flex-row md:items-center">
                <div className="flex min-w-0 flex-1 items-center gap-3">
                  <AppMark app={a.app} />
                  <div className="min-w-0">
                    <p className="flex flex-wrap items-center gap-2 font-medium">
                      {a.name}{a.version && <span className="font-mono text-xs text-muted-foreground">{a.version}</span>}
                      {a.status === 'installing' && <Badge variant="info" className="gap-1 px-1.5 py-0 text-[11px]"><Loader2 className="h-3 w-3 animate-spin" />Installing</Badge>}
                      {a.status === 'failed' && <Badge variant="danger" className="px-1.5 py-0 text-[11px]">Failed</Badge>}
                    </p>
                    <a href={a.url} target="_blank" rel="noopener" className="truncate font-mono text-xs text-muted-foreground hover:underline">{a.url}</a>
                  </div>
                </div>
                <div className="flex flex-wrap gap-2">
                  {a.status === 'ready' && ['wordpress', 'joomla', 'drupal'].includes(a.app) && <Button size="sm" variant="outline" onClick={() => login(a)}><LogIn />Admin</Button>}
                  <Button size="sm" variant="outline" asChild><a href={a.url} target="_blank" rel="noopener"><ExternalLink />Open</a></Button>
                  <Button size="sm" onClick={() => setManaging(a)}><Settings2 />Manage</Button>
                </div>
              </div>
            ))}
          </Card>
        )}
      </section>

      {Object.entries(groups).map(([cat, apps]) => (
        <section key={cat} className="space-y-3">
          <h2 className="text-sm font-semibold">{cat}</h2>
          <div className="grid gap-3 sm:grid-cols-2 xl:grid-cols-3">
            {apps.map((d) => (
              <Card key={d.id} className="flex items-start gap-3 p-4">
                <AppMark app={d.id} />
                <div className="min-w-0 flex-1">
                  <p className="font-medium">{d.name}</p>
                  <p className="text-xs text-muted-foreground">{d.description}</p>
                  <p className="mt-1 text-[11px] text-muted-foreground">PHP {d.min_php}+{d.needs_db ? ' · MySQL' : ''}</p>
                </div>
                <Button size="sm" variant="outline" onClick={() => setInstalling(d)}><Plus />Install</Button>
              </Card>
            ))}
          </div>
        </section>
      ))}

      <InstallDialog def={installing} username={username} onClose={() => setInstalling(null)} onStarted={(id) => { setTaskID(id); qc.invalidateQueries({ queryKey: ['client', 'apps'] }); }} />
      <AppManager install={managing} username={username} onClose={() => setManaging(null)} onLogin={login} />
    </div>
  );
}
