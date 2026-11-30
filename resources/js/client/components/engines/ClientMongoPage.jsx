import { useEffect, useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { toast } from 'sonner';
import { ChevronLeft, ChevronRight, FolderTree, Loader2, Pencil, Plus, Search, Trash2 } from 'lucide-react';
import { Button } from '@/components/ui/button';
import { Badge } from '@/components/ui/badge';
import { Input } from '@/components/ui/input';
import { Skeleton } from '@/components/ui/skeleton';
import { Textarea } from '@/components/ui/textarea';
import {
  Sheet, SheetContent, SheetDescription, SheetHeader, SheetTitle,
} from '@/components/ui/sheet';
import {
  Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle,
} from '@/components/ui/dialog';
import { api } from '@/lib/api';
import { cn } from '@/lib/utils';
import EnginePage from './EnginePage';

const PAGE = 25;

function DocDialog({ value, onSave, onClose, saving }) {
  const [text, setText] = useState('');
  const [err, setErr] = useState('');
  useEffect(() => { if (value) { setText(value.text); setErr(''); } }, [value]);
  return (
    <Dialog open={!!value} onOpenChange={(o) => !o && onClose()}>
      <DialogContent className="sm:max-w-2xl">
        <DialogHeader>
          <DialogTitle>{value?.id ? 'Edit document' : 'Insert document'}</DialogTitle>
          <DialogDescription>Extended JSON, for example {'{"price": {"$numberDecimal": "9.99"}}'}.</DialogDescription>
        </DialogHeader>
        <Textarea value={text} onChange={(e) => setText(e.target.value)} className="h-80 font-mono text-xs" spellCheck={false} />
        {err && <p className="text-sm text-destructive">{err}</p>}
        <DialogFooter>
          <Button variant="outline" onClick={onClose}>Cancel</Button>
          <Button
            disabled={saving}
            onClick={() => {
              try { JSON.parse(text); } catch (e) { setErr(`Not valid JSON: ${e.message}`); return; }
              onSave(text);
            }}
          >{saving && <Loader2 className="animate-spin" />}Save</Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

function MongoBrowser({ db, onClose }) {
  const qc = useQueryClient();
  const [coll, setColl] = useState('');
  const [filter, setFilter] = useState('{}');
  const [applied, setApplied] = useState('{}');
  const [skip, setSkip] = useState(0);
  const [editing, setEditing] = useState(null);
  const [newColl, setNewColl] = useState('');
  const colls = useQuery({ queryKey: ['client', 'mongo', 'colls', db], queryFn: () => api.get(`/api/client/mongo/collections?db=${db}`).then((r) => r.data || []), enabled: !!db });
  useEffect(() => { setColl(''); setSkip(0); setFilter('{}'); setApplied('{}'); }, [db]);
  useEffect(() => { if (!coll && colls.data?.length) setColl((colls.data.find((c) => c.name !== 'default') || colls.data[0]).name); }, [colls.data, coll]);
  const docs = useQuery({
    queryKey: ['client', 'mongo', 'docs', db, coll, applied, skip],
    queryFn: () => api.get(`/api/client/mongo/find?db=${db}&coll=${encodeURIComponent(coll)}&filter=${encodeURIComponent(applied)}&skip=${skip}&limit=${PAGE}`).then((r) => r.data),
    enabled: !!db && !!coll,
  });
  const write = useMutation({
    mutationFn: (body) => api.post('/api/client/mongo/write', { db, coll, ...body }),
    onSuccess: (r) => { toast.success(r.message); setEditing(null); qc.invalidateQueries({ queryKey: ['client', 'mongo'] }); },
    onError: (e) => toast.error(e.message, { duration: 10000 }),
  });
  const total = docs.data?.total || 0;
  const idOf = (d) => JSON.stringify(d._id);

  return (
    <Sheet open={!!db} onOpenChange={(o) => !o && onClose()}>
      <SheetContent className="w-full overflow-y-auto sm:max-w-5xl">
        <SheetHeader>
          <SheetTitle className="font-mono">{db}</SheetTitle>
          <SheetDescription>Browse and edit documents. Filters use MongoDB query syntax.</SheetDescription>
        </SheetHeader>
        <div className="mt-5 grid gap-4 md:grid-cols-[13rem_1fr]">
          <div className="space-y-2">
            {colls.isLoading ? <Skeleton className="h-40" /> : (colls.data || []).map((c) => (
              <button
                key={c.name}
                type="button"
                onClick={() => { setColl(c.name); setSkip(0); }}
                className={cn('flex w-full items-center justify-between rounded-md px-2.5 py-1.5 text-left text-sm hover:bg-muted', coll === c.name && 'bg-muted font-medium')}
              >
                <span className="truncate font-mono text-xs">{c.name}</span>
                <span className="text-[11px] text-muted-foreground">{c.count}</span>
              </button>
            ))}
            <form onSubmit={(e) => { e.preventDefault(); write.mutate({ coll: newColl, op: 'create' }, { onSuccess: () => { setColl(newColl); setNewColl(''); } }); }} className="flex gap-1 pt-2">
              <Input value={newColl} onChange={(e) => setNewColl(e.target.value.replace(/[^A-Za-z0-9_.-]/g, ''))} placeholder="new collection" className="h-8 font-mono text-xs" />
              <Button size="icon" type="submit" variant="outline" className="h-8 w-8 shrink-0" disabled={!newColl} aria-label="Create collection"><Plus className="h-4 w-4" /></Button>
            </form>
          </div>
          <div className="min-w-0 space-y-3">
            {coll && (
              <>
                <form onSubmit={(e) => { e.preventDefault(); setSkip(0); setApplied(filter.trim() || '{}'); }} className="flex flex-wrap gap-2">
                  <Input value={filter} onChange={(e) => setFilter(e.target.value)} className="h-9 min-w-48 flex-1 font-mono text-xs" placeholder='{"status": "active"}' />
                  <Button size="sm" type="submit" variant="outline"><Search />Find</Button>
                  <Button size="sm" type="button" onClick={() => setEditing({ text: '{\n  \n}' })}><Plus />Insert</Button>
                  <Button size="sm" type="button" variant="ghost" className="text-destructive hover:text-destructive" onClick={() => { if (window.confirm(`Drop collection ${coll} and all its documents?`)) write.mutate({ op: 'drop' }, { onSuccess: () => setColl('') }); }}><Trash2 />Drop</Button>
                </form>
                <div className="flex items-center justify-between text-xs text-muted-foreground">
                  <span>{total} document{total === 1 ? '' : 's'}{docs.isError ? '' : ''}</span>
                  <span className="flex items-center gap-1">
                    <Button size="icon" variant="ghost" className="h-7 w-7" disabled={skip === 0} onClick={() => setSkip(Math.max(0, skip - PAGE))} aria-label="Previous page"><ChevronLeft className="h-4 w-4" /></Button>
                    {total ? `${skip + 1}–${Math.min(skip + PAGE, total)}` : '0'}
                    <Button size="icon" variant="ghost" className="h-7 w-7" disabled={skip + PAGE >= total} onClick={() => setSkip(skip + PAGE)} aria-label="Next page"><ChevronRight className="h-4 w-4" /></Button>
                  </span>
                </div>
                {docs.isError && <p className="text-sm text-destructive">{docs.error.message}</p>}
                {docs.isLoading ? <Skeleton className="h-64" /> : (
                  <div className="space-y-2">
                    {(docs.data?.docs || []).map((d) => (
                      <div key={idOf(d)} className="group relative rounded-md border bg-muted/20">
                        <pre className="max-h-64 overflow-auto p-3 font-mono text-[11px] leading-relaxed">{JSON.stringify(d, null, 2)}</pre>
                        <div className="absolute right-2 top-2 hidden gap-1 group-hover:flex">
                          <Button size="icon" variant="secondary" className="h-7 w-7" onClick={() => setEditing({ id: idOf(d), text: JSON.stringify(d, null, 2) })} aria-label="Edit document"><Pencil className="h-3.5 w-3.5" /></Button>
                          <Button size="icon" variant="secondary" className="h-7 w-7 hover:text-destructive" onClick={() => write.mutate({ op: 'delete', id: idOf(d) })} aria-label="Delete document"><Trash2 className="h-3.5 w-3.5" /></Button>
                        </div>
                      </div>
                    ))}
                  </div>
                )}
                {(colls.data || []).find((c) => c.name === coll)?.indexes?.length > 0 && (
                  <div className="flex flex-wrap items-center gap-1.5 text-xs">
                    <span className="text-muted-foreground">Indexes:</span>
                    {colls.data.find((c) => c.name === coll).indexes.map((i) => <Badge key={i.name} variant="outline" className="font-mono text-[10px]">{i.name}</Badge>)}
                  </div>
                )}
              </>
            )}
          </div>
        </div>
        <DocDialog
          value={editing}
          saving={write.isPending}
          onClose={() => setEditing(null)}
          onSave={(text) => write.mutate(editing.id ? { op: 'replace', id: editing.id, doc: text } : { op: 'insert', doc: text })}
        />
      </SheetContent>
    </Sheet>
  );
}

export default function ClientMongoPage({ username }) {
  const [browsing, setBrowsing] = useState('');
  const cfg = {
    title: 'MongoDB',
    description: 'MongoDB databases and users. Users sign in against the admin database and only reach the databases you give them.',
    base: 'mongo',
    access: { dbOwner: 'Owner', readWrite: 'Read & write', read: 'Read only' },
    defaultAccess: 'readWrite',
    connection: () => [['Host', '127.0.0.1:27017'], ['authSource', 'admin'], ['URI', `mongodb://${username}_USER:PASSWORD@127.0.0.1:27017/${username}_DB?authSource=admin`]],
    dbActions: (db) => <Button size="sm" variant="outline" onClick={() => setBrowsing(db.name)}><FolderTree />Browse</Button>,
  };
  return (
    <>
      <EnginePage cfg={cfg} username={username} />
      <MongoBrowser db={browsing} onClose={() => setBrowsing('')} />
    </>
  );
}
