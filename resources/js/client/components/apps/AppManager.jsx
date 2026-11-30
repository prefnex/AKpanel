import { useEffect, useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { toast } from 'sonner';
import {
  ArrowUpCircle, Download, Loader2, LogIn, Power, PowerOff, RefreshCw, Save, Trash2,
} from 'lucide-react';
import { Button } from '@/components/ui/button';
import { Badge } from '@/components/ui/badge';
import { Checkbox } from '@/components/ui/checkbox';
import { Input } from '@/components/ui/input';
import { Label } from '@/components/ui/label';
import { Skeleton } from '@/components/ui/skeleton';
import { Switch } from '@/components/ui/switch';
import { Textarea } from '@/components/ui/textarea';
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs';
import {
  Sheet, SheetContent, SheetDescription, SheetHeader, SheetTitle,
} from '@/components/ui/sheet';
import {
  Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle,
} from '@/components/ui/dialog';
import { api } from '@/lib/api';
import { CopyButton, PasswordInput } from '../clientUI';

function useAppAction(id, onOutput) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (body) => api.post('/api/client/apps/action', { id, ...body }),
    onSuccess: (r) => { toast.success(r.message); onOutput(r.data?.output || ''); qc.invalidateQueries({ queryKey: ['client', 'apps'] }); },
    onError: (e) => { toast.error(e.message, { duration: 10000 }); onOutput(e.body?.output || e.message); },
  });
}

function ItemList({ kind, items, act }) {
  const [slug, setSlug] = useState('');
  const busy = act.isPending;
  const updates = items.filter((p) => p.update === 'available').length;
  return (
    <div className="space-y-3">
      <div className="flex flex-wrap items-center gap-2">
        <Input value={slug} onChange={(e) => setSlug(e.target.value.trim().toLowerCase())} placeholder={`${kind} slug from wordpress.org`} className="h-9 max-w-xs font-mono text-xs" />
        <Button size="sm" variant="outline" disabled={!slug || busy} onClick={() => act.mutate({ action: `${kind}-install`, target: slug, value: 'activate' }, { onSuccess: () => setSlug('') })}><Download />Install</Button>
        {updates > 0 && <Button size="sm" disabled={busy} onClick={() => act.mutate({ action: `${kind}-update` })}><ArrowUpCircle />Update all ({updates})</Button>}
      </div>
      <div className="divide-y rounded-md border">
        {items.filter((p) => p.status !== 'must-use' && p.status !== 'dropin').map((p) => (
          <div key={p.name} className="flex items-center gap-3 px-3 py-2 text-sm">
            <div className="min-w-0 flex-1">
              <p className="truncate font-medium">{p.title || p.name}</p>
              <p className="font-mono text-[11px] text-muted-foreground">{p.name} · {p.version}{p.update === 'available' && <span className="text-info"> → {p.update_version}</span>}</p>
            </div>
            <Badge variant={p.status === 'active' ? 'success' : p.status === 'parent' ? 'info' : 'muted'} className="px-1.5 py-0 text-[11px]">{p.status}</Badge>
            {p.update === 'available' && <Button size="icon" variant="ghost" className="h-7 w-7" disabled={busy} onClick={() => act.mutate({ action: `${kind}-update`, target: p.name })} aria-label={`Update ${p.name}`}><ArrowUpCircle className="h-4 w-4" /></Button>}
            {kind === 'plugin' && (p.status === 'active'
              ? <Button size="icon" variant="ghost" className="h-7 w-7" disabled={busy} onClick={() => act.mutate({ action: 'plugin-deactivate', target: p.name })} aria-label={`Deactivate ${p.name}`}><PowerOff className="h-4 w-4" /></Button>
              : <Button size="icon" variant="ghost" className="h-7 w-7" disabled={busy} onClick={() => act.mutate({ action: 'plugin-activate', target: p.name })} aria-label={`Activate ${p.name}`}><Power className="h-4 w-4" /></Button>)}
            {kind === 'theme' && p.status !== 'active' && <Button size="sm" variant="ghost" className="h-7" disabled={busy} onClick={() => act.mutate({ action: 'theme-activate', target: p.name })}>Activate</Button>}
            {p.status !== 'active' && <Button size="icon" variant="ghost" className="h-7 w-7 text-muted-foreground hover:text-destructive" disabled={busy} onClick={() => act.mutate({ action: `${kind}-delete`, target: p.name })} aria-label={`Delete ${p.name}`}><Trash2 className="h-4 w-4" /></Button>}
          </div>
        ))}
      </div>
    </div>
  );
}

function EnvEditor({ id }) {
  const q = useQuery({ queryKey: ['client', 'apps', 'env', id], queryFn: () => api.get(`/api/client/apps/env?id=${id}`).then((r) => r.data.content) });
  const [text, setText] = useState('');
  useEffect(() => { if (q.data != null) setText(q.data); }, [q.data]);
  const save = useMutation({
    mutationFn: () => api.post('/api/client/apps/env', { id, content: text }),
    onSuccess: (r) => toast.success(r.message),
    onError: (e) => toast.error(e.message),
  });
  if (q.isLoading) return <Skeleton className="h-64" />;
  return (
    <div className="space-y-2">
      <Textarea value={text} onChange={(e) => setText(e.target.value)} className="h-80 font-mono text-[11px]" spellCheck={false} />
      <div className="flex items-center justify-between">
        <p className="text-xs text-muted-foreground">Run "config:cache" afterwards if the configuration is cached.</p>
        <Button size="sm" onClick={() => save.mutate()} disabled={save.isPending || text === q.data}>{save.isPending ? <Loader2 className="animate-spin" /> : <Save />}Save .env</Button>
      </div>
    </div>
  );
}

const ARTISAN = ['migrate', 'optimize', 'optimize:clear', 'cache:clear', 'config:cache', 'config:clear', 'route:cache', 'view:clear', 'storage:link', 'queue:restart', 'about'];

export default function AppManager({ install, onClose, onLogin }) {
  const qc = useQueryClient();
  const id = install?.id;
  const [output, setOutput] = useState('');
  const [newPass, setNewPass] = useState('');
  const [removing, setRemoving] = useState(false);
  const [keepFiles, setKeepFiles] = useState(false);
  const [keepDB, setKeepDB] = useState(false);
  useEffect(() => { setOutput(''); setNewPass(''); }, [id]);
  const q = useQuery({ queryKey: ['client', 'apps', 'details', id], queryFn: () => api.get(`/api/client/apps/details?id=${id}`).then((r) => r.data), enabled: !!id });
  const act = useAppAction(id, (o) => { setOutput(o); qc.invalidateQueries({ queryKey: ['client', 'apps', 'details', id] }); });
  const remove = useMutation({
    mutationFn: () => api.post('/api/client/apps/remove', { id, keep_files: keepFiles, keep_database: keepDB }),
    onSuccess: (r) => { toast.success(r.message); setRemoving(false); qc.invalidateQueries({ queryKey: ['client'] }); onClose(); },
    onError: (e) => toast.error(e.message),
  });
  const d = q.data;
  const a = d?.install || install;
  const wp = a?.app === 'wordpress';
  const laravel = a?.app === 'laravel';

  const info = a && [
    ['Address', a.url], ['Folder', a.dir], ['PHP', a.php], ['Database', a.db_name], ['Database user', a.db_user], ['Administrator', a.admin_user], ['Installed', a.created_at],
  ].filter(([, v]) => v);

  return (
    <Sheet open={!!install} onOpenChange={(o) => !o && onClose()}>
      <SheetContent className="w-full overflow-y-auto sm:max-w-2xl">
        <SheetHeader>
          <SheetTitle>{a?.name} {d?.version && <span className="font-mono text-sm text-muted-foreground">{d.version}</span>}</SheetTitle>
          <SheetDescription>{a?.url}</SheetDescription>
        </SheetHeader>
        {q.isLoading ? <Skeleton className="mt-6 h-64" /> : (
          <Tabs defaultValue="overview" className="mt-5">
            <TabsList>
              <TabsTrigger value="overview">Overview</TabsTrigger>
              {wp && <TabsTrigger value="plugins">Plugins</TabsTrigger>}
              {wp && <TabsTrigger value="themes">Themes</TabsTrigger>}
              {laravel && <TabsTrigger value="artisan">Artisan</TabsTrigger>}
              {['laravel', 'symfony', 'codeigniter'].includes(a?.app) && <TabsTrigger value="env">.env</TabsTrigger>}
            </TabsList>

            <TabsContent value="overview" className="space-y-5 pt-3">
              {d?.error && <p className="text-sm text-destructive">{d.error}</p>}
              <dl className="grid gap-x-4 gap-y-2 text-sm sm:grid-cols-[9rem_1fr]">
                {info?.map(([k, v]) => (
                  <div key={k} className="contents">
                    <dt className="text-muted-foreground">{k}</dt>
                    <dd className="flex min-w-0 items-center gap-1 font-mono text-xs"><span className="truncate">{v}</span><CopyButton value={v} className="h-6 w-6" /></dd>
                  </div>
                ))}
              </dl>

              {wp && (
                <div className="space-y-3 rounded-lg border p-4">
                  <div className="flex flex-wrap items-center gap-2">
                    <Button size="sm" onClick={() => onLogin(a)}><LogIn />Log in as administrator</Button>
                    {d?.core_update
                      ? <Button size="sm" variant="outline" disabled={act.isPending} onClick={() => act.mutate({ action: 'core-update' })}><ArrowUpCircle />Update WordPress to {d.core_update}</Button>
                      : <Badge variant="success">WordPress is up to date</Badge>}
                    <Button size="sm" variant="ghost" disabled={act.isPending} onClick={() => act.mutate({ action: 'cache-flush' })}><RefreshCw />Flush cache</Button>
                  </div>
                  <label className="flex items-center justify-between gap-3 text-sm">Maintenance mode<Switch checked={!!d?.maintenance} disabled={act.isPending} onCheckedChange={(v) => act.mutate({ action: v ? 'maintenance-on' : 'maintenance-off' })} /></label>
                  <label className="flex items-center justify-between gap-3 text-sm">Debug mode (WP_DEBUG, logs to wp-content/debug.log)<Switch checked={!!d?.debug} disabled={act.isPending} onCheckedChange={(v) => act.mutate({ action: v ? 'debug-on' : 'debug-off' })} /></label>
                  <div className="space-y-2">
                    <Label>Reset the password of {a.admin_user}</Label>
                    <div className="flex gap-2">
                      <div className="flex-1"><PasswordInput value={newPass} onChange={setNewPass} placeholder="New password" /></div>
                      <Button variant="outline" disabled={newPass.length < 8 || act.isPending} onClick={() => act.mutate({ action: 'reset-password', value: newPass }, { onSuccess: () => setNewPass('') })}>Set</Button>
                    </div>
                  </div>
                </div>
              )}

              {laravel && (
                <div className="space-y-3 rounded-lg border p-4">
                  <label className="flex items-center justify-between gap-3 text-sm">
                    <span>Task scheduler<span className="block text-xs text-muted-foreground">Runs "artisan schedule:run" every minute.</span></span>
                    <Switch checked={!!d?.scheduler} disabled={act.isPending} onCheckedChange={(v) => act.mutate({ action: v ? 'scheduler-on' : 'scheduler-off' })} />
                  </label>
                  <label className="flex items-center justify-between gap-3 text-sm">
                    Maintenance mode (artisan down)
                    <Switch checked={!!d?.maintenance} disabled={act.isPending} onCheckedChange={(v) => act.mutate({ action: 'artisan', value: v ? 'down' : 'up' })} />
                  </label>
                </div>
              )}

              {a?.app === 'drupal' && (
                <div className="flex flex-wrap gap-2">
                  <Button size="sm" variant="outline" onClick={() => onLogin(a)}><LogIn />Admin login page</Button>
                  <Button size="sm" variant="outline" disabled={act.isPending} onClick={() => act.mutate({ action: 'cache-rebuild' })}><RefreshCw />Rebuild cache</Button>
                  <Button size="sm" variant="outline" disabled={act.isPending} onClick={() => act.mutate({ action: 'update-db' })}><ArrowUpCircle />Run database updates</Button>
                </div>
              )}

              <div className="flex justify-end border-t pt-4">
                <Button variant="ghost" className="text-destructive hover:text-destructive" onClick={() => setRemoving(true)}><Trash2 />Uninstall</Button>
              </div>
            </TabsContent>

            {wp && <TabsContent value="plugins" className="pt-3"><ItemList kind="plugin" items={d?.plugins || []} act={act} /></TabsContent>}
            {wp && <TabsContent value="themes" className="pt-3"><ItemList kind="theme" items={d?.themes || []} act={act} /></TabsContent>}
            {laravel && (
              <TabsContent value="artisan" className="space-y-3 pt-3">
                <div className="flex flex-wrap gap-2">
                  {ARTISAN.map((cmd) => <Button key={cmd} size="sm" variant="outline" className="font-mono text-xs" disabled={act.isPending} onClick={() => act.mutate({ action: 'artisan', value: cmd })}>{cmd}</Button>)}
                </div>
              </TabsContent>
            )}
            {['laravel', 'symfony', 'codeigniter'].includes(a?.app) && <TabsContent value="env" className="pt-3"><EnvEditor id={id} /></TabsContent>}
          </Tabs>
        )}
        {act.isPending && <p className="mt-4 flex items-center gap-2 text-sm text-muted-foreground"><Loader2 className="h-4 w-4 animate-spin" />Working…</p>}
        {output && <pre className="mt-4 max-h-72 overflow-auto rounded-md bg-muted/50 p-3 font-mono text-[11px] leading-relaxed">{output}</pre>}

        <Dialog open={removing} onOpenChange={setRemoving}>
          <DialogContent className="sm:max-w-md">
            <DialogHeader>
              <DialogTitle>Uninstall {a?.name}?</DialogTitle>
              <DialogDescription>Its files and database are deleted unless you keep them.</DialogDescription>
            </DialogHeader>
            <div className="space-y-2 text-sm">
              <label className="flex items-center gap-2"><Checkbox checked={keepFiles} onCheckedChange={(v) => setKeepFiles(!!v)} />Keep the files ({a?.dir})</label>
              {a?.db_name && <label className="flex items-center gap-2"><Checkbox checked={keepDB} onCheckedChange={(v) => setKeepDB(!!v)} />Keep the database {a.db_name}</label>}
            </div>
            <DialogFooter>
              <Button variant="outline" onClick={() => setRemoving(false)}>Cancel</Button>
              <Button variant="destructive" onClick={() => remove.mutate()} disabled={remove.isPending}>{remove.isPending && <Loader2 className="animate-spin" />}Uninstall</Button>
            </DialogFooter>
          </DialogContent>
        </Dialog>
      </SheetContent>
    </Sheet>
  );
}
