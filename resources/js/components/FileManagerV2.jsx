import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { useQuery } from '@tanstack/react-query';
import {
  ArrowLeft, ArrowUp, Archive, ChevronDown, ChevronRight, ClipboardPaste, Copy, CopyPlus, Download, Eye, FilePlus,
  FileSearch, Folder, FolderInput, FolderOpen, FolderPlus, FolderTree, GitBranch, Globe, HardDrive, Home, KeyRound,
  LayoutGrid, Link2, List, Loader2, MoreHorizontal, PackageOpen, Pencil, RefreshCw, Scissors, Search, ShieldCheck,
  Sigma, SquareCheck, Trash2, Upload, UploadCloud, Wrench, X,
} from 'lucide-react';
import { Button } from './ui/button';
import { Input } from './ui/input';
import { Label } from './ui/label';
import { Badge } from './ui/badge';
import { Checkbox } from './ui/checkbox';
import { Switch } from './ui/switch';
import { Skeleton } from './ui/skeleton';
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from './ui/select';
import {
  Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle,
} from './ui/dialog';
import {
  DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuSeparator, DropdownMenuTrigger,
} from './ui/dropdown-menu';
import ConfirmDialog from './app/ConfirmDialog';
import ThemeToggle from './app/ThemeToggle';
import { api, request } from '@/lib/api';
import { cn } from '@/lib/utils';
import FileEditor from './files/FileEditor';
import UploadPanel from './files/UploadPanel';
import { filesFromDrop, useUploads } from './files/useUploads';
import {
  KIND_ICON, bitsToOctal, fileKind, humanSize, isEditable, joinPath, octalToBits, parentOf, relativeTime,
} from './files/fileUtils';

// ── small pieces ─────────────────────────────────────────────────────────────────────────

function ItemIcon({ item, className }) {
  const k = KIND_ICON[fileKind(item)] || KIND_ICON.file;
  const Icon = k.icon;
  return <Icon className={cn('shrink-0', k.cls, className)} />;
}

function TreeNode({ path, label, depth, current, onOpen, load, icon: IconOverride, startOpen = false }) {
  const [open, setOpen] = useState(startOpen);
  const [children, setChildren] = useState(null);
  const active = current === path;
  useEffect(() => {
    if (open && children === null) load(path).then(setChildren).catch(() => setChildren([]));
  }, [open]); // eslint-disable-line react-hooks/exhaustive-deps
  const Icon = IconOverride || (open ? FolderOpen : Folder);
  return (
    <div>
      <div
        className={cn('group flex cursor-pointer items-center gap-1 rounded-md py-1 pr-2 text-xs transition-colors', active ? 'bg-primary/10 font-medium text-primary' : 'text-muted-foreground hover:bg-muted hover:text-foreground')}
        style={{ paddingLeft: depth * 12 + 4 }}
        onClick={() => onOpen(path)}
      >
        <button type="button" onClick={(e) => { e.stopPropagation(); setOpen((o) => !o); }} className="rounded p-0.5 hover:bg-muted-foreground/10" aria-label={open ? 'Collapse' : 'Expand'}>
          {open ? <ChevronDown className="h-3 w-3" /> : <ChevronRight className="h-3 w-3" />}
        </button>
        <Icon className={cn('h-3.5 w-3.5 shrink-0', !IconOverride && 'text-amber-500')} />
        <span className="truncate">{label}</span>
      </div>
      {open && children && children.map((c) => (
        <TreeNode key={c} path={c} label={c.split('/').filter(Boolean).pop()} depth={depth + 1} current={current} onOpen={onOpen} load={load} />
      ))}
    </div>
  );
}

function NameDialog({ state, onClose, onSubmit }) {
  const [value, setValue] = useState('');
  const [busy, setBusy] = useState(false);
  useEffect(() => { if (state) setValue(state.initial || ''); }, [state]);
  return (
    <Dialog open={!!state} onOpenChange={(o) => !o && onClose()}>
      <DialogContent className="sm:max-w-md">
        <DialogHeader>
          <DialogTitle>{state?.title}</DialogTitle>
          {state?.description && <DialogDescription>{state.description}</DialogDescription>}
        </DialogHeader>
        <form
          onSubmit={async (e) => {
            e.preventDefault();
            setBusy(true);
            try { await onSubmit(value.trim()); onClose(); } catch { /* toast shown by caller */ }
            setBusy(false);
          }}
          className="space-y-4"
        >
          <div className="space-y-1.5">
            <Label htmlFor="fm-name">{state?.label || 'Name'}</Label>
            <Input id="fm-name" value={value} onChange={(e) => setValue(e.target.value)} className="font-mono" autoFocus onFocus={(e) => {
              const dot = e.target.value.lastIndexOf('.');
              if (state?.selectStem && dot > 0) e.target.setSelectionRange(0, dot); else e.target.select();
            }} placeholder={state?.placeholder} />
          </div>
          <DialogFooter>
            <Button type="button" variant="outline" onClick={onClose}>Cancel</Button>
            <Button type="submit" disabled={!value.trim() || busy || value.includes('/')}>{busy && <Loader2 className="animate-spin" />}{state?.action || 'Save'}</Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}

function ChmodDialog({ item, jailed, onClose, onSubmit }) {
  const [mode, setMode] = useState('0644');
  const [owner, setOwner] = useState('');
  const [recursive, setRecursive] = useState(false);
  const [busy, setBusy] = useState(false);
  useEffect(() => {
    if (item) {
      setMode(item.octal_perm ? `0${String(item.octal_perm).slice(-3)}` : (item.is_dir ? '0755' : '0644'));
      setOwner(item.owner ? `${item.owner}:${item.group || item.owner}` : '');
      setRecursive(false);
    }
  }, [item]);
  const bits = octalToBits(mode);
  const who = ['Owner', 'Group', 'Others'];
  const setBit = (i, k, v) => {
    const next = bits.map((b, j) => (j === i ? { ...b, [k]: v } : b));
    setMode(bitsToOctal(next));
  };
  return (
    <Dialog open={!!item} onOpenChange={(o) => !o && onClose()}>
      <DialogContent className="sm:max-w-md">
        <DialogHeader>
          <DialogTitle>Permissions</DialogTitle>
          <DialogDescription className="truncate font-mono">{item?.path}</DialogDescription>
        </DialogHeader>
        <div className="space-y-4">
          <div className="overflow-hidden rounded-md border">
            <div className="grid grid-cols-4 bg-muted/50 px-3 py-2 text-xs font-medium text-muted-foreground">
              <span />
              <span className="text-center">Read</span><span className="text-center">Write</span><span className="text-center">Execute</span>
            </div>
            {who.map((w, i) => (
              <div key={w} className="grid grid-cols-4 items-center border-t px-3 py-2 text-sm">
                <span>{w}</span>
                {['r', 'w', 'x'].map((k) => (
                  <span key={k} className="flex justify-center"><Checkbox checked={bits[i][k]} onCheckedChange={(v) => setBit(i, k, !!v)} /></span>
                ))}
              </div>
            ))}
          </div>
          <div className="grid grid-cols-2 gap-3">
            <div className="space-y-1.5">
              <Label htmlFor="fm-mode">Numeric</Label>
              <Input id="fm-mode" value={mode} onChange={(e) => setMode(e.target.value.replace(/[^0-7]/g, '').slice(0, 4))} className="font-mono" />
            </div>
            {!jailed && (
              <div className="space-y-1.5">
                <Label htmlFor="fm-owner">Owner:group</Label>
                <Input id="fm-owner" value={owner} onChange={(e) => setOwner(e.target.value)} className="font-mono" placeholder="www-data:www-data" />
              </div>
            )}
          </div>
          {item?.is_dir && (
            <label className="flex items-center justify-between gap-3 rounded-md border p-3 text-sm">
              <span>Apply to everything inside</span>
              <Switch checked={recursive} onCheckedChange={setRecursive} />
            </label>
          )}
          <p className="text-xs text-muted-foreground">Usual values: folders 755, files 644, config files with secrets 600.</p>
        </div>
        <DialogFooter>
          <Button variant="outline" onClick={onClose}>Cancel</Button>
          <Button
            disabled={busy || !/^0?[0-7]{3}$/.test(mode)}
            onClick={async () => {
              setBusy(true);
              const [o, g] = owner.split(':');
              try { await onSubmit({ path: item.path, mode, owner: jailed ? '' : o || '', group: jailed ? '' : g || '', recursive }); onClose(); } catch { /* toast */ }
              setBusy(false);
            }}
          >
            {busy && <Loader2 className="animate-spin" />}Apply
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

function ContextMenu({ menu, onClose, children }) {
  const ref = useRef(null);
  const [pos, setPos] = useState({ x: 0, y: 0 });
  useEffect(() => {
    if (!menu) return undefined;
    const el = ref.current;
    const w = el?.offsetWidth || 220;
    const h = el?.offsetHeight || 300;
    setPos({ x: Math.min(menu.x, window.innerWidth - w - 8), y: Math.min(menu.y, window.innerHeight - h - 8) });
    const close = (e) => { if (!ref.current?.contains(e.target)) onClose(); };
    const esc = (e) => e.key === 'Escape' && onClose();
    window.addEventListener('mousedown', close);
    window.addEventListener('keydown', esc);
    window.addEventListener('blur', onClose);
    return () => {
      window.removeEventListener('mousedown', close);
      window.removeEventListener('keydown', esc);
      window.removeEventListener('blur', onClose);
    };
  }, [menu, onClose]);
  if (!menu) return null;
  return (
    <div ref={ref} className="fixed z-50 min-w-[13rem] rounded-md border bg-popover p-1 text-popover-foreground shadow-lg animate-in fade-in-0 zoom-in-95" style={{ left: pos.x, top: pos.y }} role="menu">
      {children}
    </div>
  );
}

function MenuItem({ icon: Icon, label, shortcut, onClick, danger, disabled }) {
  return (
    <button
      type="button"
      role="menuitem"
      disabled={disabled}
      onClick={onClick}
      className={cn('flex w-full items-center gap-2 rounded-sm px-2 py-1.5 text-left text-sm outline-none transition-colors hover:bg-accent focus:bg-accent disabled:pointer-events-none disabled:opacity-40', danger && 'text-destructive')}
    >
      <Icon className="h-4 w-4 opacity-70" />
      <span className="flex-1">{label}</span>
      {shortcut && <span className="text-[10px] tracking-widest text-muted-foreground">{shortcut}</span>}
    </button>
  );
}

const MenuSep = () => <div className="-mx-1 my-1 h-px bg-border" />;

// ── main ─────────────────────────────────────────────────────────────────────────────────

/**
 * FileManagerV2: the panel file manager (root: whole server under /var/www/sites by default;
 * client portal: jailed to the account home). Uploads stream with live progress; drop files
 * or whole folders anywhere on the list.
 */
export default function FileManagerV2({ showToast, apiBase = '/api/files', jailRoot = '', dashboardHref }) {
  const jailed = Boolean(jailRoot);
  const homePath = jailed ? String(jailRoot).replace(/\/+$/, '') : '/var/www/sites';
  const dashLink = dashboardHref || '/';
  const toast = useCallback((msg, kind = 'success') => showToast?.(msg, kind), [showToast]);

  const initialPath = useMemo(() => {
    const want = new URLSearchParams(window.location.search).get('path');
    if (!want || !want.startsWith('/') || want.includes('..')) return homePath;
    if (jailed && want !== homePath && !want.startsWith(`${homePath}/`)) return homePath;
    return want.replace(/\/+$/, '') || homePath;
  }, []); // eslint-disable-line react-hooks/exhaustive-deps

  const [path, setPath] = useState(initialPath);
  const [items, setItems] = useState([]);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState('');
  const [selected, setSelected] = useState(new Set());
  const [anchor, setAnchor] = useState(null);
  const [filter, setFilter] = useState('');
  const [sort, setSort] = useState({ key: 'name', asc: true });
  const [view, setView] = useState(() => localStorage.getItem('akp_fm_view') || 'list');
  const [showHidden, setShowHidden] = useState(() => localStorage.getItem('akp_fm_hidden') !== '0');
  const [clipboard, setClipboard] = useState(null);
  const [menu, setMenu] = useState(null);
  const [editingPath, setEditingPath] = useState(false);
  const [pathInput, setPathInput] = useState(initialPath);
  const [dragOver, setDragOver] = useState(false);
  const [sidebar, setSidebar] = useState(true);

  const [tabs, setTabs] = useState([]);
  const [activeTab, setActiveTab] = useState(0);
  const [nameDialog, setNameDialog] = useState(null);
  const [chmodItem, setChmodItem] = useState(null);
  const [confirmDelete, setConfirmDelete] = useState(null);
  const [preview, setPreview] = useState(null);
  const [archiveDialog, setArchiveDialog] = useState(null);
  const [moveDialog, setMoveDialog] = useState(null);
  const [remoteDialog, setRemoteDialog] = useState(false);
  const [gitDialog, setGitDialog] = useState(false);
  const [grepDialog, setGrepDialog] = useState(false);
  const [checksum, setChecksum] = useState(null);
  const [busy, setBusy] = useState('');

  const fileInput = useRef(null);
  const folderInput = useRef(null);
  const listRef = useRef(null);
  const dragDepth = useRef(0);

  const stats = useQuery({
    queryKey: ['client', 'stats'],
    queryFn: () => api.get('/api/client/stats').then((r) => r.data),
    enabled: jailed,
    refetchInterval: 60_000,
  });

  const call = useCallback(async (endpoint, body) => {
    try {
      return body === undefined ? await api.get(`${apiBase}${endpoint}`) : await api.post(`${apiBase}${endpoint}`, body);
    } catch (e) {
      toast(e.message, 'error');
      throw e;
    }
  }, [apiBase, toast]);

  const load = useCallback(async (target = path, { quiet } = {}) => {
    if (!quiet) setLoading(true);
    setError('');
    try {
      const r = await api.get(`${apiBase}?path=${encodeURIComponent(target)}`);
      const p = r.current_path || target;
      setItems(r.data || []);
      setPath(p);
      setPathInput(p);
      if (p !== path) {
        setSelected(new Set());
        setAnchor(null);
        setFilter('');
        const url = new URL(window.location.href);
        url.searchParams.set('path', p);
        window.history.replaceState(null, '', url);
      }
    } catch (e) {
      setError(e.message);
      if (!quiet) toast(e.message, 'error');
    }
    setLoading(false);
  }, [apiBase, path, toast]);

  useEffect(() => { load(initialPath); }, []); // eslint-disable-line react-hooks/exhaustive-deps

  const refresh = useCallback(() => load(path, { quiet: true }), [load, path]);
  const loadSubdirs = useCallback(async (p) => {
    const r = await api.get(`${apiBase}/subdirs?path=${encodeURIComponent(p)}`);
    return r.data || [];
  }, [apiBase]);

  const uploads = useUploads({
    apiBase,
    onUploaded: (dest) => { if (dest === path || dest.startsWith(`${path}/`)) refresh(); },
  });

  // ── derived ──
  const visible = useMemo(() => {
    let list = items;
    if (!showHidden) list = list.filter((i) => !i.name.startsWith('.'));
    if (filter) {
      const f = filter.toLowerCase();
      list = list.filter((i) => i.name.toLowerCase().includes(f));
    }
    const dir = sort.asc ? 1 : -1;
    return [...list].sort((a, b) => {
      if (a.is_dir !== b.is_dir) return a.is_dir ? -1 : 1;
      let r = 0;
      if (sort.key === 'size') r = (a.size || 0) - (b.size || 0);
      else if (sort.key === 'mod_time') r = new Date(a.mod_time) - new Date(b.mod_time);
      else if (sort.key === 'type') r = fileKind(a).localeCompare(fileKind(b)) || a.name.localeCompare(b.name);
      else r = a.name.localeCompare(b.name, undefined, { numeric: true, sensitivity: 'base' });
      return r * dir;
    });
  }, [items, filter, sort, showHidden]);

  const selectedItems = useMemo(() => visible.filter((i) => selected.has(i.path)), [visible, selected]);
  const single = selectedItems.length === 1 ? selectedItems[0] : null;
  const atHome = jailed ? path === homePath : parentOf(path) === '/';

  // ── navigation ──
  const open = (p) => {
    if (jailed && p !== homePath && !p.startsWith(`${homePath}/`)) {
      toast('That folder is outside your home directory', 'error');
      return;
    }
    load(p);
  };
  const goUp = () => { if (!atHome) open(parentOf(path)); };

  const crumbs = useMemo(() => {
    const base = jailed ? homePath : '';
    const rest = path.slice(base.length).split('/').filter(Boolean);
    const out = [{ label: jailed ? 'Home' : '/', path: jailed ? homePath : '/' }];
    let acc = base;
    rest.forEach((seg) => { acc = `${acc}/${seg}`; out.push({ label: seg, path: acc }); });
    return out;
  }, [path, homePath, jailed]);

  // ── selection ──
  const clickItem = (e, item, index) => {
    if (e.shiftKey && anchor != null) {
      const [a, b] = [Math.min(anchor, index), Math.max(anchor, index)];
      setSelected(new Set(visible.slice(a, b + 1).map((i) => i.path)));
      return;
    }
    if (e.ctrlKey || e.metaKey) {
      const next = new Set(selected);
      if (next.has(item.path)) next.delete(item.path); else next.add(item.path);
      setSelected(next);
      setAnchor(index);
      return;
    }
    setSelected(new Set([item.path]));
    setAnchor(index);
  };
  const toggleOne = (item, index) => {
    const next = new Set(selected);
    if (next.has(item.path)) next.delete(item.path); else next.add(item.path);
    setSelected(next);
    setAnchor(index);
  };

  // ── actions ──
  const openItem = async (item) => {
    if (item.is_dir) { open(item.path); return; }
    const k = fileKind(item);
    if (k === 'image' && item.name.toLowerCase().split('.').pop() !== 'svg') { showPreview(item); return; } // eslint-disable-line no-use-before-define
    if (k === 'archive') { setSelected(new Set([item.path])); return; }
    if (!isEditable(item)) { download(item); return; } // eslint-disable-line no-use-before-define
    const existing = tabs.findIndex((t) => t.path === item.path);
    if (existing >= 0) { setActiveTab(existing); return; }
    if (item.size > 5 * 1024 * 1024) { toast('Files over 5 MB open faster after downloading', 'error'); return; }
    setBusy('Opening…');
    try {
      const r = await api.get(`${apiBase}/read?path=${encodeURIComponent(item.path)}`);
      const content = r.content ?? '';
      setTabs((t) => [...t, { path: item.path, name: item.name, content, saved: content }]);
      setActiveTab(tabs.length);
    } catch (e) { toast(e.message, 'error'); }
    setBusy('');
  };

  const saveTab = async (i) => {
    const t = tabs[i];
    const r = await call('/save', { path: t.path, content: t.content });
    setTabs((all) => all.map((x, j) => (j === i ? { ...x, saved: x.content } : x)));
    toast(r.message || `${t.name} saved`);
    refresh();
  };

  const download = (item) => {
    const a = document.createElement('a');
    a.href = `${apiBase}/download?path=${encodeURIComponent(item.path)}`;
    a.download = item.name;
    document.body.appendChild(a);
    a.click();
    a.remove();
  };

  const showPreview = async (item) => {
    try {
      const res = await request(`${apiBase}/download?path=${encodeURIComponent(item.path)}`, { raw: true });
      if (!res.ok) throw new Error(`Cannot load image (HTTP ${res.status})`);
      const blob = await res.blob();
      setPreview({ item, url: URL.createObjectURL(blob) });
    } catch (e) { toast(e.message, 'error'); }
  };

  const createItem = (isDir) => setNameDialog({
    title: isDir ? 'New folder' : 'New file',
    label: isDir ? 'Folder name' : 'File name',
    placeholder: isDir ? 'assets' : 'index.php',
    action: 'Create',
    submit: async (name) => {
      await call('/create', { path: joinPath(path, name), name: '', is_dir: isDir });
      toast(`${isDir ? 'Folder' : 'File'} ${name} created`);
      await refresh();
    },
  });

  const renameItem = (item) => setNameDialog({
    title: `Rename ${item.is_dir ? 'folder' : 'file'}`,
    initial: item.name,
    selectStem: !item.is_dir,
    action: 'Rename',
    submit: async (name) => {
      if (name === item.name) return;
      await call('/rename', { old_path: item.path, new_path: joinPath(parentOf(item.path), name) });
      toast(`Renamed to ${name}`);
      await refresh();
    },
  });

  const deleteItems = async (list) => {
    setBusy(`Deleting ${list.length} ${list.length === 1 ? 'item' : 'items'}…`);
    let ok = 0;
    for (const it of list) {
      try { await call('/delete', { path: it.path }); ok += 1; } catch { /* reported */ } // eslint-disable-line no-await-in-loop
    }
    setBusy('');
    if (ok) toast(`${ok} ${ok === 1 ? 'item' : 'items'} deleted`);
    setSelected(new Set());
    refresh();
  };

  const paste = async () => {
    if (!clipboard) return;
    setBusy(clipboard.mode === 'cut' ? 'Moving…' : 'Copying…');
    try {
      const r = await call(clipboard.mode === 'cut' ? '/move' : '/copy', { dest_dir: path, sources: clipboard.paths });
      toast(r.message || 'Done');
      if (clipboard.mode === 'cut') setClipboard(null);
    } catch { /* toast */ }
    setBusy('');
    refresh();
  };

  const duplicate = async (item) => {
    try { await call('/duplicate', { path: item.path }); toast(`${item.name} duplicated`); refresh(); } catch { /* toast */ }
  };

  const extract = async (item) => {
    setBusy(`Extracting ${item.name}…`);
    try { const r = await call('/extract', { archive_path: item.path, dest_dir: path }); toast(r.message || 'Extracted'); } catch { /* toast */ }
    setBusy('');
    refresh();
  };

  const fixPermissions = async (list) => {
    setBusy('Fixing permissions…');
    try {
      const r = await call('/permissions', { path, paths: list.map((i) => i.path) });
      toast(r.message || 'Permissions fixed');
    } catch { /* toast */ }
    setBusy('');
    refresh();
  };

  const dirSize = async (item) => {
    try {
      const r = await api.get(`${apiBase}/dirsize?path=${encodeURIComponent(item.path)}`);
      toast(`${item.name}: ${r.size}`);
    } catch (e) { toast(e.message, 'error'); }
  };

  const showChecksum = async (item) => {
    try {
      const r = await api.get(`${apiBase}/checksum?path=${encodeURIComponent(item.path)}`);
      setChecksum({ item, sums: r.data || {} });
    } catch (e) { toast(e.message, 'error'); }
  };

  const startUploads = (fileList, relKey) => {
    const entries = Array.from(fileList || []).map((file) => {
      const rel = relKey ? file.webkitRelativePath || '' : '';
      const sub = rel ? rel.split('/').slice(0, -1).join('/') : '';
      return { file, rel, dest: sub ? joinPath(path, sub) : path };
    });
    if (!entries.length) return;
    const free = stats.data?.disk_quota_mb ? (stats.data.disk_quota_mb - stats.data.disk_used_mb) * 1024 * 1024 : Infinity;
    const total = entries.reduce((a, e) => a + e.file.size, 0);
    if (total > free) toast(`These files (${humanSize(total)}) are larger than the space left on your plan (${humanSize(Math.max(0, free))}) — some will fail`, 'error');
    uploads.add(entries);
  };

  const onDrop = async (e) => {
    e.preventDefault();
    dragDepth.current = 0;
    setDragOver(false);
    if (!e.dataTransfer?.types?.includes('Files')) return;
    const found = await filesFromDrop(e.dataTransfer);
    const entries = found.map(({ file, rel }) => {
      const sub = rel ? rel.split('/').slice(0, -1).join('/') : '';
      return { file, rel, dest: sub ? joinPath(path, sub) : path };
    });
    if (entries.length) uploads.add(entries);
  };

  // ── keyboard ──
  useEffect(() => {
    const onKey = (e) => {
      const tag = (e.target?.tagName || '').toLowerCase();
      if (['input', 'textarea', 'select'].includes(tag) || e.target?.isContentEditable) return;
      if (document.querySelector('[role="dialog"]') || tabs.length) return;
      const mod = e.ctrlKey || e.metaKey;
      if (mod && e.key.toLowerCase() === 'a') { e.preventDefault(); setSelected(new Set(visible.map((i) => i.path))); }
      else if (mod && e.key.toLowerCase() === 'c' && selectedItems.length) { setClipboard({ mode: 'copy', paths: selectedItems.map((i) => i.path) }); toast(`${selectedItems.length} copied`); }
      else if (mod && e.key.toLowerCase() === 'x' && selectedItems.length) { setClipboard({ mode: 'cut', paths: selectedItems.map((i) => i.path) }); toast(`${selectedItems.length} cut`); }
      else if (mod && e.key.toLowerCase() === 'v' && clipboard) { e.preventDefault(); paste(); }
      else if (e.key === 'Delete' && selectedItems.length) setConfirmDelete(selectedItems);
      else if (e.key === 'F2' && single) renameItem(single);
      else if (e.key === 'Enter' && single) openItem(single);
      else if (e.key === 'Backspace') { e.preventDefault(); goUp(); }
      else if (e.key === 'Escape') setSelected(new Set());
    };
    window.addEventListener('keydown', onKey);
    return () => window.removeEventListener('keydown', onKey);
  }); // re-bound every render on purpose: handlers read the latest state

  // ── menus ──
  const itemActions = (item) => {
    const list = selected.has(item.path) && selectedItems.length > 1 ? selectedItems : [item];
    const many = list.length > 1;
    return (
      <>
        {!many && <MenuItem icon={item.is_dir ? FolderOpen : isEditable(item) ? Pencil : Eye} label={item.is_dir ? 'Open' : isEditable(item) ? 'Edit' : 'Open'} shortcut="↵" onClick={() => { setMenu(null); openItem(item); }} />}
        {!many && !item.is_dir && <MenuItem icon={Download} label="Download" onClick={() => { setMenu(null); download(item); }} />}
        {!many && fileKind(item) === 'archive' && <MenuItem icon={PackageOpen} label="Extract here" onClick={() => { setMenu(null); extract(item); }} />}
        <MenuSep />
        <MenuItem icon={Copy} label={many ? `Copy ${list.length} items` : 'Copy'} shortcut="Ctrl C" onClick={() => { setMenu(null); setClipboard({ mode: 'copy', paths: list.map((i) => i.path) }); }} />
        <MenuItem icon={Scissors} label="Cut" shortcut="Ctrl X" onClick={() => { setMenu(null); setClipboard({ mode: 'cut', paths: list.map((i) => i.path) }); }} />
        <MenuItem icon={FolderInput} label="Move or copy to…" onClick={() => { setMenu(null); setMoveDialog({ paths: list.map((i) => i.path), mode: 'move', dest: path }); }} />
        {!many && <MenuItem icon={CopyPlus} label="Duplicate" onClick={() => { setMenu(null); duplicate(item); }} />}
        {!many && <MenuItem icon={Pencil} label="Rename" shortcut="F2" onClick={() => { setMenu(null); renameItem(item); }} />}
        <MenuItem icon={Archive} label="Compress…" onClick={() => { setMenu(null); setArchiveDialog({ paths: list.map((i) => i.path), name: many ? 'archive' : item.name.replace(/\.[^.]+$/, '') }); }} />
        <MenuSep />
        {!many && <MenuItem icon={KeyRound} label="Permissions…" onClick={() => { setMenu(null); setChmodItem(item); }} />}
        <MenuItem icon={Wrench} label="Fix ownership & permissions" onClick={() => { setMenu(null); fixPermissions(list); }} />
        {!many && item.is_dir && <MenuItem icon={Sigma} label="Calculate size" onClick={() => { setMenu(null); dirSize(item); }} />}
        {!many && !item.is_dir && <MenuItem icon={ShieldCheck} label="Checksums" onClick={() => { setMenu(null); showChecksum(item); }} />}
        <MenuSep />
        <MenuItem icon={Trash2} label={many ? `Delete ${list.length} items` : 'Delete'} shortcut="Del" danger onClick={() => { setMenu(null); setConfirmDelete(list); }} />
      </>
    );
  };

  const backgroundActions = (
    <>
      <MenuItem icon={FolderPlus} label="New folder" onClick={() => { setMenu(null); createItem(true); }} />
      <MenuItem icon={FilePlus} label="New file" onClick={() => { setMenu(null); createItem(false); }} />
      <MenuItem icon={Upload} label="Upload files" onClick={() => { setMenu(null); fileInput.current?.click(); }} />
      <MenuSep />
      <MenuItem icon={ClipboardPaste} label={clipboard ? `Paste ${clipboard.paths.length} ${clipboard.paths.length === 1 ? 'item' : 'items'}` : 'Paste'} shortcut="Ctrl V" disabled={!clipboard} onClick={() => { setMenu(null); paste(); }} />
      <MenuItem icon={SquareCheck} label="Select all" shortcut="Ctrl A" onClick={() => { setMenu(null); setSelected(new Set(visible.map((i) => i.path))); }} />
      <MenuItem icon={RefreshCw} label="Refresh" onClick={() => { setMenu(null); refresh(); }} />
    </>
  );

  const sortHeader = (key, label, className) => (
    <button type="button" onClick={() => setSort((s) => ({ key, asc: s.key === key ? !s.asc : true }))} className={cn('flex items-center gap-1 font-medium hover:text-foreground', className)}>
      {label}{sort.key === key && <span className="text-[10px]">{sort.asc ? '▲' : '▼'}</span>}
    </button>
  );

  const quickPlaces = jailed
    ? [{ label: 'Home', path: homePath, icon: Home }, { label: 'Websites', path: `${homePath}/domains`, icon: Globe }]
    : [{ label: 'Sites', path: '/var/www/sites', icon: Globe }, { label: 'Account homes', path: '/home', icon: Home }, { label: 'Logs', path: '/var/log', icon: FileSearch }];
  // Root may browse these trees (the server refuses everything else).
  const treeRoots = jailed
    ? [{ path: homePath, label: 'Home', icon: Home }]
    : ['/var/www', '/home', '/etc/nginx', '/etc/apache2', '/etc/akpanel', '/etc/bind', '/var/log', '/opt', '/tmp'].map((p) => ({ path: p, label: p, icon: HardDrive }));

  const usage = stats.data;
  const totalSize = visible.reduce((a, i) => a + (i.is_dir ? 0 : i.size || 0), 0);

  return (
    <div className="flex h-full min-h-0 w-full flex-col bg-background text-foreground">
      {/* Top bar */}
      <header className="flex h-14 shrink-0 items-center gap-2 border-b px-3">
        <Button variant="ghost" size="sm" asChild><a href={dashLink}><ArrowLeft />Dashboard</a></Button>
        <div className="mx-1 h-6 w-px bg-border" />
        <Button variant="ghost" size="icon" className="h-8 w-8" onClick={() => setSidebar((s) => !s)} aria-label="Toggle folders"><FolderTree className="h-4 w-4" /></Button>
        <Button variant="ghost" size="icon" className="h-8 w-8" onClick={goUp} disabled={atHome} aria-label="Up one folder"><ArrowUp className="h-4 w-4" /></Button>
        {editingPath ? (
          <form onSubmit={(e) => { e.preventDefault(); setEditingPath(false); open(pathInput.replace(/\/+$/, '') || '/'); }} className="min-w-0 flex-1">
            <Input value={pathInput} onChange={(e) => setPathInput(e.target.value)} onBlur={() => setEditingPath(false)} autoFocus className="h-8 font-mono text-xs" />
          </form>
        ) : (
          <nav className="flex min-w-0 flex-1 items-center overflow-x-auto rounded-md border bg-muted/30 px-1.5 py-1" onDoubleClick={() => setEditingPath(true)} title="Double-click to type a path">
            {crumbs.map((c, i) => (
              <span key={c.path} className="flex shrink-0 items-center">
                {i > 0 && <ChevronRight className="h-3.5 w-3.5 text-muted-foreground" />}
                <button type="button" onClick={() => (c.path === '/' && !jailed ? setEditingPath(true) : open(c.path))} className={cn('rounded px-1.5 py-0.5 font-mono text-xs hover:bg-muted', i === crumbs.length - 1 ? 'font-semibold' : 'text-muted-foreground')}>
                  {i === 0 && jailed ? <span className="flex items-center gap-1"><Home className="h-3 w-3" />{c.label}</span> : c.label}
                </button>
              </span>
            ))}
          </nav>
        )}
        <div className="relative hidden w-56 md:block">
          <Search className="pointer-events-none absolute left-2.5 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-muted-foreground" />
          <Input value={filter} onChange={(e) => setFilter(e.target.value)} placeholder="Filter this folder" className="h-8 pl-8 text-xs" />
          {filter && <button type="button" onClick={() => setFilter('')} className="absolute right-2 top-1/2 -translate-y-1/2 text-muted-foreground hover:text-foreground" aria-label="Clear filter"><X className="h-3.5 w-3.5" /></button>}
        </div>
        <ThemeToggle />
      </header>

      {/* Toolbar */}
      <div className="flex shrink-0 items-center gap-1.5 overflow-x-auto border-b px-3 py-2 [&>*]:shrink-0">
        <DropdownMenu>
          <DropdownMenuTrigger asChild><Button size="sm"><Upload />Upload<ChevronDown className="opacity-60" /></Button></DropdownMenuTrigger>
          <DropdownMenuContent align="start">
            <DropdownMenuItem onSelect={() => fileInput.current?.click()}><Upload />Files…</DropdownMenuItem>
            <DropdownMenuItem onSelect={() => folderInput.current?.click()}><FolderInput />A whole folder…</DropdownMenuItem>
            <DropdownMenuSeparator />
            <DropdownMenuItem onSelect={() => setRemoteDialog(true)}><Link2 />From a URL…</DropdownMenuItem>
            {jailed && <DropdownMenuItem onSelect={() => setGitDialog(true)}><GitBranch />Clone a Git repository…</DropdownMenuItem>}
          </DropdownMenuContent>
        </DropdownMenu>
        <Button size="sm" variant="outline" onClick={() => createItem(true)}><FolderPlus />Folder</Button>
        <Button size="sm" variant="outline" onClick={() => createItem(false)}><FilePlus />File</Button>
        {clipboard && (
          <Button size="sm" variant="outline" onClick={paste} className="border-primary/40">
            <ClipboardPaste />Paste {clipboard.paths.length}
            <span role="button" tabIndex={0} onClick={(e) => { e.stopPropagation(); setClipboard(null); }} onKeyDown={(e) => e.key === 'Enter' && setClipboard(null)} className="ml-1 rounded p-0.5 hover:bg-muted" aria-label="Clear clipboard"><X className="h-3 w-3" /></span>
          </Button>
        )}
        <div className="mx-1 h-6 w-px bg-border" />
        {selectedItems.length > 0 ? (
          <>
            <Badge variant="secondary" className="mr-1">{selectedItems.length} selected</Badge>
            {single && !single.is_dir && <Button size="sm" variant="ghost" onClick={() => download(single)}><Download />Download</Button>}
            {single && fileKind(single) === 'archive' && <Button size="sm" variant="ghost" onClick={() => extract(single)}><PackageOpen />Extract</Button>}
            {single && <Button size="sm" variant="ghost" onClick={() => renameItem(single)}><Pencil />Rename</Button>}
            <Button size="sm" variant="ghost" onClick={() => setClipboard({ mode: 'copy', paths: selectedItems.map((i) => i.path) })}><Copy />Copy</Button>
            <Button size="sm" variant="ghost" onClick={() => setClipboard({ mode: 'cut', paths: selectedItems.map((i) => i.path) })}><Scissors />Cut</Button>
            <Button size="sm" variant="ghost" onClick={() => setArchiveDialog({ paths: selectedItems.map((i) => i.path), name: single ? single.name.replace(/\.[^.]+$/, '') : 'archive' })}><Archive />Compress</Button>
            {single && <Button size="sm" variant="ghost" onClick={() => setChmodItem(single)}><KeyRound />Permissions</Button>}
            <Button size="sm" variant="ghost" className="text-destructive hover:text-destructive" onClick={() => setConfirmDelete(selectedItems)}><Trash2 />Delete</Button>
            <Button size="sm" variant="ghost" onClick={() => setSelected(new Set())}><X />Clear</Button>
          </>
        ) : (
          <>
            <Button size="sm" variant="ghost" onClick={() => setGrepDialog(true)}><FileSearch />Search in files</Button>
            <Button size="sm" variant="ghost" onClick={() => fixPermissions([{ path }])}><Wrench />Fix permissions</Button>
          </>
        )}
        <div className="ml-auto flex items-center gap-1">
          {busy && <span className="mr-2 flex items-center gap-1.5 text-xs text-muted-foreground"><Loader2 className="h-3.5 w-3.5 animate-spin" />{busy}</span>}
          <DropdownMenu>
            <DropdownMenuTrigger asChild><Button size="icon" variant="ghost" className="h-8 w-8" aria-label="View options"><MoreHorizontal className="h-4 w-4" /></Button></DropdownMenuTrigger>
            <DropdownMenuContent align="end">
              <DropdownMenuItem onSelect={() => { const v = !showHidden; setShowHidden(v); localStorage.setItem('akp_fm_hidden', v ? '1' : '0'); }}>
                <Eye />{showHidden ? 'Hide dotfiles' : 'Show dotfiles'}
              </DropdownMenuItem>
              <DropdownMenuItem onSelect={() => setSelected(new Set(visible.map((i) => i.path)))}><SquareCheck />Select all</DropdownMenuItem>
            </DropdownMenuContent>
          </DropdownMenu>
          <div className="flex rounded-md border p-0.5">
            <button type="button" onClick={() => { setView('list'); localStorage.setItem('akp_fm_view', 'list'); }} className={cn('rounded p-1', view === 'list' ? 'bg-muted text-foreground' : 'text-muted-foreground')} aria-label="List view"><List className="h-4 w-4" /></button>
            <button type="button" onClick={() => { setView('grid'); localStorage.setItem('akp_fm_view', 'grid'); }} className={cn('rounded p-1', view === 'grid' ? 'bg-muted text-foreground' : 'text-muted-foreground')} aria-label="Grid view"><LayoutGrid className="h-4 w-4" /></button>
          </div>
          <Button size="icon" variant="ghost" className="h-8 w-8" onClick={refresh} aria-label="Refresh"><RefreshCw className={cn('h-4 w-4', loading && 'animate-spin')} /></Button>
        </div>
        <input ref={fileInput} type="file" multiple className="hidden" onChange={(e) => { startUploads(e.target.files, false); e.target.value = ''; }} />
        <input ref={folderInput} type="file" multiple className="hidden" webkitdirectory="" directory="" onChange={(e) => { startUploads(e.target.files, true); e.target.value = ''; }} />
      </div>

      <div className="flex min-h-0 flex-1">
        {/* Sidebar */}
        {sidebar && (
          <aside className="hidden w-60 shrink-0 flex-col border-r md:flex">
            <div className="space-y-0.5 border-b p-2">
              {quickPlaces.map((q) => (
                <button key={q.path} type="button" onClick={() => open(q.path)} className={cn('flex w-full items-center gap-2 rounded-md px-2 py-1.5 text-xs transition-colors', path === q.path ? 'bg-primary/10 font-medium text-primary' : 'text-muted-foreground hover:bg-muted hover:text-foreground')}>
                  <q.icon className="h-3.5 w-3.5" />{q.label}
                </button>
              ))}
            </div>
            <div className="min-h-0 flex-1 overflow-y-auto p-2">
              {treeRoots.map((r) => (
                <TreeNode key={r.path} path={r.path} label={r.label} depth={0} current={path} onOpen={open} load={loadSubdirs} icon={r.icon} startOpen={jailed} />
              ))}
            </div>
            {jailed && usage && (
              <div className="space-y-1.5 border-t p-3 text-xs">
                <div className="flex justify-between"><span className="text-muted-foreground">Disk</span><span className="tabular">{humanSize((usage.disk_used_mb || 0) * 1024 * 1024)}{usage.disk_quota_mb ? ` of ${humanSize(usage.disk_quota_mb * 1024 * 1024)}` : ''}</span></div>
                {usage.disk_quota_mb > 0 && (
                  <div className="h-1.5 overflow-hidden rounded-full bg-muted">
                    <div className={cn('h-full rounded-full', usage.disk_pct >= 90 ? 'bg-destructive' : usage.disk_pct >= 75 ? 'bg-warning' : 'bg-primary')} style={{ width: `${Math.min(100, usage.disk_pct || 0)}%` }} />
                  </div>
                )}
                {usage.status === 'suspended' && <p className="text-destructive">{usage.suspended_reason}. Delete files to free space.</p>}
              </div>
            )}
          </aside>
        )}

        {/* Listing */}
        <main
          ref={listRef}
          className="relative min-w-0 flex-1 overflow-auto"
          onContextMenu={(e) => { if (e.target === e.currentTarget || e.target.closest('[data-fm-empty]')) { e.preventDefault(); setSelected(new Set()); setMenu({ x: e.clientX, y: e.clientY, item: null }); } }}
          onClick={(e) => { if (e.target === e.currentTarget) setSelected(new Set()); }}
          onDragEnter={(e) => { if (e.dataTransfer?.types?.includes('Files')) { dragDepth.current += 1; setDragOver(true); } }}
          onDragLeave={() => { dragDepth.current = Math.max(0, dragDepth.current - 1); if (!dragDepth.current) setDragOver(false); }}
          onDragOver={(e) => { if (e.dataTransfer?.types?.includes('Files')) e.preventDefault(); }}
          onDrop={onDrop}
        >
          {loading && !items.length ? (
            <div className="space-y-2 p-4">{Array.from({ length: 8 }).map((_, i) => <Skeleton key={i} className="h-9" />)}</div>
          ) : error && !items.length ? (
            <div className="flex h-full flex-col items-center justify-center gap-3 p-8 text-center">
              <p className="text-sm text-destructive">{error}</p>
              <Button size="sm" variant="outline" onClick={() => open(homePath)}><Home />Back to {jailed ? 'home' : 'sites'}</Button>
            </div>
          ) : !visible.length ? (
            <div data-fm-empty className="flex h-full min-h-[20rem] flex-col items-center justify-center gap-3 p-8 text-center">
              <UploadCloud className="h-10 w-10 text-muted-foreground/60" />
              <div>
                <p className="font-medium">{filter ? `Nothing matches “${filter}”` : 'This folder is empty'}</p>
                <p className="text-sm text-muted-foreground">Drop files or folders here, or use Upload.</p>
              </div>
              <div className="flex gap-2">
                <Button size="sm" onClick={() => fileInput.current?.click()}><Upload />Upload files</Button>
                <Button size="sm" variant="outline" onClick={() => createItem(false)}><FilePlus />New file</Button>
              </div>
            </div>
          ) : view === 'list' ? (
            <table className="w-full table-fixed text-sm">
              <thead className="sticky top-0 z-10 bg-background/95 text-xs text-muted-foreground backdrop-blur">
                <tr className="border-b">
                  <th className="w-10 px-3 py-2">
                    <Checkbox
                      checked={selectedItems.length > 0 && selectedItems.length === visible.length ? true : selectedItems.length ? 'indeterminate' : false}
                      onCheckedChange={(c) => setSelected(c ? new Set(visible.map((i) => i.path)) : new Set())}
                      aria-label="Select all"
                    />
                  </th>
                  <th className="px-2 py-2 text-left">{sortHeader('name', 'Name')}</th>
                  <th className="hidden w-28 px-2 py-2 text-right sm:table-cell">{sortHeader('size', 'Size', 'ml-auto')}</th>
                  <th className="hidden w-36 px-2 py-2 text-left md:table-cell">{sortHeader('mod_time', 'Modified')}</th>
                  <th className="hidden w-36 px-2 py-2 text-left lg:table-cell">Permissions</th>
                  {!jailed && <th className="hidden w-32 px-2 py-2 text-left xl:table-cell">Owner</th>}
                  <th className="w-10" />
                </tr>
              </thead>
              <tbody>
                {visible.map((item, index) => {
                  const sel = selected.has(item.path);
                  const cut = clipboard?.mode === 'cut' && clipboard.paths.includes(item.path);
                  return (
                    <tr
                      key={item.path}
                      className={cn('group cursor-default border-b border-border/50 transition-colors', sel ? 'bg-primary/10' : 'hover:bg-muted/50', cut && 'opacity-50')}
                      onClick={(e) => clickItem(e, item, index)}
                      onDoubleClick={() => openItem(item)}
                      onContextMenu={(e) => {
                        e.preventDefault();
                        if (!sel) { setSelected(new Set([item.path])); setAnchor(index); }
                        setMenu({ x: e.clientX, y: e.clientY, item });
                      }}
                    >
                      <td className="px-3 py-1.5" onClick={(e) => { e.stopPropagation(); toggleOne(item, index); }}>
                        <Checkbox checked={sel} aria-label={`Select ${item.name}`} />
                      </td>
                      <td className="px-2 py-1.5">
                        <div className="flex min-w-0 items-center gap-2.5">
                          <ItemIcon item={item} className="h-4 w-4" />
                          <button type="button" onClick={(e) => { e.stopPropagation(); if (item.is_dir) openItem(item); else clickItem(e, item, index); }} className={cn('truncate text-left', item.is_dir && 'font-medium hover:underline')} title={item.name}>{item.name}</button>
                        </div>
                      </td>
                      <td className="hidden px-2 py-1.5 text-right text-xs tabular text-muted-foreground sm:table-cell">{item.is_dir ? '—' : humanSize(item.size)}</td>
                      <td className="hidden px-2 py-1.5 text-xs text-muted-foreground md:table-cell" title={item.date_formatted}>{relativeTime(item.mod_time)}</td>
                      <td className="hidden whitespace-nowrap px-2 py-1.5 font-mono text-xs text-muted-foreground lg:table-cell">{item.octal_perm ? String(item.octal_perm).slice(-3) : ''} <span className="opacity-60">{item.permissions}</span></td>
                      {!jailed && <td className="hidden truncate px-2 py-1.5 font-mono text-xs text-muted-foreground xl:table-cell">{item.owner}:{item.group}</td>}
                      <td className="px-1 py-1.5 text-right">
                        <button
                          type="button"
                          onClick={(e) => {
                            e.stopPropagation();
                            if (!sel) { setSelected(new Set([item.path])); setAnchor(index); }
                            const r = e.currentTarget.getBoundingClientRect();
                            setMenu({ x: r.right - 210, y: r.bottom + 4, item });
                          }}
                          className="rounded p-1 text-muted-foreground opacity-0 hover:bg-muted hover:text-foreground group-hover:opacity-100"
                          aria-label={`Actions for ${item.name}`}
                        >
                          <MoreHorizontal className="h-4 w-4" />
                        </button>
                      </td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          ) : (
            <div className="grid grid-cols-[repeat(auto-fill,minmax(7.5rem,1fr))] gap-2 p-3">
              {visible.map((item, index) => {
                const sel = selected.has(item.path);
                return (
                  <div
                    key={item.path}
                    className={cn('flex cursor-default flex-col items-center gap-2 rounded-lg border p-3 text-center transition-colors', sel ? 'border-primary/50 bg-primary/10' : 'border-transparent hover:bg-muted/60')}
                    onClick={(e) => clickItem(e, item, index)}
                    onDoubleClick={() => openItem(item)}
                    onContextMenu={(e) => { e.preventDefault(); if (!sel) setSelected(new Set([item.path])); setMenu({ x: e.clientX, y: e.clientY, item }); }}
                  >
                    <ItemIcon item={item} className="h-10 w-10" />
                    <span className="line-clamp-2 w-full break-all text-xs" title={item.name}>{item.name}</span>
                    <span className="text-[10px] text-muted-foreground">{item.is_dir ? 'Folder' : humanSize(item.size)}</span>
                  </div>
                );
              })}
            </div>
          )}

          {dragOver && (
            <div className="pointer-events-none absolute inset-2 z-20 flex flex-col items-center justify-center gap-2 rounded-xl border-2 border-dashed border-primary bg-primary/10 backdrop-blur-[1px]">
              <UploadCloud className="h-10 w-10 text-primary" />
              <p className="font-medium text-primary">Drop to upload into {path.split('/').pop() || '/'}</p>
              <p className="text-xs text-muted-foreground">Files and whole folders</p>
            </div>
          )}
        </main>
      </div>

      {/* Status bar */}
      <footer className="flex h-8 shrink-0 items-center justify-between gap-3 border-t px-3 text-[11px] text-muted-foreground">
        <span>{visible.length} {visible.length === 1 ? 'item' : 'items'} · {humanSize(totalSize)}{selectedItems.length ? ` · ${selectedItems.length} selected` : ''}</span>
        <span className="hidden sm:block">Double-click to open · Right-click for actions · Drop files to upload</span>
      </footer>

      <ContextMenu menu={menu} onClose={() => setMenu(null)}>
        {menu?.item ? itemActions(menu.item) : backgroundActions}
      </ContextMenu>

      <UploadPanel uploads={uploads} />

      <FileEditor
        tabs={tabs}
        active={Math.min(activeTab, Math.max(0, tabs.length - 1))}
        onActive={setActiveTab}
        onChange={(i, v) => setTabs((all) => all.map((t, j) => (j === i ? { ...t, content: v } : t)))}
        onClose={(i) => { setTabs((all) => all.filter((_, j) => j !== i)); setActiveTab((a) => Math.max(0, a >= i ? a - 1 : a)); }}
        onCloseAll={() => setTabs([])}
        onSave={saveTab}
      />

      <NameDialog state={nameDialog} onClose={() => setNameDialog(null)} onSubmit={(v) => nameDialog.submit(v)} />
      <ChmodDialog item={chmodItem} jailed={jailed} onClose={() => setChmodItem(null)} onSubmit={async (b) => { const r = await call('/chmod', b); toast(r.message || 'Permissions updated'); refresh(); }} />

      <ConfirmDialog
        open={!!confirmDelete}
        onOpenChange={(o) => !o && setConfirmDelete(null)}
        title={confirmDelete?.length === 1 ? `Delete ${confirmDelete[0].name}?` : `Delete ${confirmDelete?.length} items?`}
        description={confirmDelete?.some((i) => i.is_dir) ? 'Folders are deleted with everything inside. This cannot be undone.' : 'This cannot be undone.'}
        actionLabel="Delete"
        onConfirm={() => { const list = confirmDelete; setConfirmDelete(null); deleteItems(list); }}
      />

      <ArchiveDialog state={archiveDialog} onClose={() => setArchiveDialog(null)} onSubmit={async ({ name, format }) => {
        const ext = format === 'zip' ? '.zip' : '.tar.gz';
        setBusy('Compressing…');
        try { const r = await call('/archive', { dest_archive: joinPath(path, name + ext), format, items: archiveDialog.paths }); toast(r.message || 'Archive created'); } finally { setBusy(''); refresh(); }
      }} />

      <MoveDialog state={moveDialog} onClose={() => setMoveDialog(null)} jailed={jailed} homePath={homePath} onSubmit={async ({ dest, mode }) => {
        const r = await call(mode === 'move' ? '/move' : '/copy', { dest_dir: dest, sources: moveDialog.paths });
        toast(r.message || 'Done');
        setSelected(new Set());
        refresh();
      }} />

      <RemoteDialog open={remoteDialog} onClose={() => setRemoteDialog(false)} onSubmit={async ({ url, filename }) => {
        setBusy('Downloading from URL…');
        try { const r = await call('/remote-download', { url, dest_dir: path, filename }); toast(r.message || 'Downloaded'); } finally { setBusy(''); refresh(); }
      }} />

      {jailed && <GitDialog open={gitDialog} onClose={() => setGitDialog(false)} path={path} onSubmit={async ({ repo, dest }) => {
        setBusy('Cloning…');
        try { const r = await call('/git-clone', { repo_url: repo, dest_path: joinPath(path, dest) }); toast(r.message || 'Cloned'); } finally { setBusy(''); refresh(); }
      }} />}

      <GrepDialog open={grepDialog} onClose={() => setGrepDialog(false)} path={path} apiBase={apiBase} onOpen={(p) => { setGrepDialog(false); open(parentOf(p)); }} />

      <Dialog open={!!checksum} onOpenChange={(o) => !o && setChecksum(null)}>
        <DialogContent className="sm:max-w-xl">
          <DialogHeader><DialogTitle>Checksums</DialogTitle><DialogDescription className="truncate font-mono">{checksum?.item.path}</DialogDescription></DialogHeader>
          <div className="space-y-2">
            {Object.entries(checksum?.sums || {}).map(([k, v]) => (
              <div key={k} className="rounded-md border p-2">
                <p className="text-[11px] uppercase text-muted-foreground">{k}</p>
                <p className="break-all font-mono text-xs">{v}</p>
              </div>
            ))}
          </div>
        </DialogContent>
      </Dialog>

      <Dialog open={!!preview} onOpenChange={(o) => { if (!o) { URL.revokeObjectURL(preview?.url); setPreview(null); } }}>
        <DialogContent className="max-w-4xl">
          <DialogHeader><DialogTitle className="truncate">{preview?.item.name}</DialogTitle><DialogDescription>{humanSize(preview?.item.size)}</DialogDescription></DialogHeader>
          <div className="flex max-h-[70vh] items-center justify-center overflow-auto rounded-md bg-[repeating-conic-gradient(hsl(var(--muted))_0%_25%,transparent_0%_50%)] bg-[length:16px_16px]">
            {preview && <img src={preview.url} alt={preview.item.name} className="max-h-[70vh] max-w-full object-contain" />}
          </div>
          <DialogFooter><Button variant="outline" onClick={() => download(preview.item)}><Download />Download</Button></DialogFooter>
        </DialogContent>
      </Dialog>
    </div>
  );
}

// ── dialogs ──────────────────────────────────────────────────────────────────────────────

function ArchiveDialog({ state, onClose, onSubmit }) {
  const [name, setName] = useState('');
  const [format, setFormat] = useState('zip');
  const [busy, setBusy] = useState(false);
  useEffect(() => { if (state) { setName(state.name || 'archive'); setFormat('zip'); } }, [state]);
  return (
    <Dialog open={!!state} onOpenChange={(o) => !o && onClose()}>
      <DialogContent className="sm:max-w-md">
        <DialogHeader><DialogTitle>Compress {state?.paths.length} {state?.paths.length === 1 ? 'item' : 'items'}</DialogTitle><DialogDescription>The archive is created in this folder.</DialogDescription></DialogHeader>
        <form className="space-y-4" onSubmit={async (e) => { e.preventDefault(); setBusy(true); try { await onSubmit({ name, format }); onClose(); } catch { /* toast */ } setBusy(false); }}>
          <div className="grid grid-cols-[1fr_8rem] gap-3">
            <div className="space-y-1.5"><Label htmlFor="ar-name">Name</Label><Input id="ar-name" value={name} onChange={(e) => setName(e.target.value.replace(/[/\\]/g, ''))} className="font-mono" autoFocus /></div>
            <div className="space-y-1.5">
              <Label>Format</Label>
              <Select value={format} onValueChange={setFormat}>
                <SelectTrigger><SelectValue /></SelectTrigger>
                <SelectContent><SelectItem value="zip">.zip</SelectItem><SelectItem value="tar.gz">.tar.gz</SelectItem></SelectContent>
              </Select>
            </div>
          </div>
          <DialogFooter><Button type="button" variant="outline" onClick={onClose}>Cancel</Button><Button type="submit" disabled={!name || busy}>{busy && <Loader2 className="animate-spin" />}Compress</Button></DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}

function MoveDialog({ state, onClose, onSubmit, jailed, homePath }) {
  const [dest, setDest] = useState('');
  const [mode, setMode] = useState('move');
  const [busy, setBusy] = useState(false);
  useEffect(() => { if (state) { setDest(state.dest); setMode(state.mode); } }, [state]);
  const valid = dest.startsWith('/') && (!jailed || dest === homePath || dest.startsWith(`${homePath}/`));
  return (
    <Dialog open={!!state} onOpenChange={(o) => !o && onClose()}>
      <DialogContent className="sm:max-w-md">
        <DialogHeader><DialogTitle>Move or copy {state?.paths.length} {state?.paths.length === 1 ? 'item' : 'items'}</DialogTitle><DialogDescription>Type the destination folder.</DialogDescription></DialogHeader>
        <form className="space-y-4" onSubmit={async (e) => { e.preventDefault(); setBusy(true); try { await onSubmit({ dest: dest.replace(/\/+$/, '') || '/', mode }); onClose(); } catch { /* toast */ } setBusy(false); }}>
          <div className="space-y-1.5"><Label htmlFor="mv-dest">Destination</Label><Input id="mv-dest" value={dest} onChange={(e) => setDest(e.target.value)} className="font-mono" autoFocus /></div>
          <div className="flex gap-2">
            {['move', 'copy'].map((m) => (
              <button key={m} type="button" onClick={() => setMode(m)} className={cn('flex-1 rounded-md border px-3 py-2 text-sm capitalize', mode === m ? 'border-primary bg-primary/10 text-primary' : 'hover:bg-muted')}>{m}</button>
            ))}
          </div>
          <DialogFooter><Button type="button" variant="outline" onClick={onClose}>Cancel</Button><Button type="submit" disabled={!valid || busy}>{busy && <Loader2 className="animate-spin" />}{mode === 'move' ? 'Move' : 'Copy'}</Button></DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}

function RemoteDialog({ open, onClose, onSubmit }) {
  const [url, setUrl] = useState('');
  const [filename, setFilename] = useState('');
  const [busy, setBusy] = useState(false);
  useEffect(() => { if (open) { setUrl(''); setFilename(''); } }, [open]);
  return (
    <Dialog open={open} onOpenChange={(o) => !o && onClose()}>
      <DialogContent className="sm:max-w-lg">
        <DialogHeader><DialogTitle>Download from a URL</DialogTitle><DialogDescription>The server fetches the file straight into this folder — handy for WordPress zips and large files.</DialogDescription></DialogHeader>
        <form className="space-y-4" onSubmit={async (e) => { e.preventDefault(); setBusy(true); try { await onSubmit({ url, filename }); onClose(); } catch { /* toast */ } setBusy(false); }}>
          <div className="space-y-1.5"><Label htmlFor="rd-url">URL</Label><Input id="rd-url" type="url" value={url} onChange={(e) => setUrl(e.target.value)} placeholder="https://wordpress.org/latest.zip" className="font-mono" autoFocus required /></div>
          <div className="space-y-1.5"><Label htmlFor="rd-name">Save as <span className="font-normal text-muted-foreground">(optional)</span></Label><Input id="rd-name" value={filename} onChange={(e) => setFilename(e.target.value.replace(/[/\\]/g, ''))} className="font-mono" /></div>
          <DialogFooter><Button type="button" variant="outline" onClick={onClose}>Cancel</Button><Button type="submit" disabled={!url || busy}>{busy && <Loader2 className="animate-spin" />}Download</Button></DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}

function GitDialog({ open, onClose, onSubmit, path }) {
  const [repo, setRepo] = useState('');
  const [dest, setDest] = useState('');
  const [busy, setBusy] = useState(false);
  useEffect(() => { if (open) { setRepo(''); setDest(''); } }, [open]);
  const guess = repo.split('/').pop()?.replace(/\.git$/, '') || '';
  return (
    <Dialog open={open} onOpenChange={(o) => !o && onClose()}>
      <DialogContent className="sm:max-w-lg">
        <DialogHeader><DialogTitle>Clone a Git repository</DialogTitle><DialogDescription>Public https repositories, cloned into a new folder in {path}.</DialogDescription></DialogHeader>
        <form className="space-y-4" onSubmit={async (e) => { e.preventDefault(); setBusy(true); try { await onSubmit({ repo, dest: dest || guess }); onClose(); } catch { /* toast */ } setBusy(false); }}>
          <div className="space-y-1.5"><Label htmlFor="git-url">Repository URL</Label><Input id="git-url" type="url" value={repo} onChange={(e) => setRepo(e.target.value)} placeholder="https://github.com/laravel/laravel.git" className="font-mono" autoFocus required /></div>
          <div className="space-y-1.5"><Label htmlFor="git-dest">Folder</Label><Input id="git-dest" value={dest} onChange={(e) => setDest(e.target.value.replace(/[/\\]/g, ''))} placeholder={guess || 'my-app'} className="font-mono" /></div>
          <DialogFooter><Button type="button" variant="outline" onClick={onClose}>Cancel</Button><Button type="submit" disabled={!repo || busy || !(dest || guess)}>{busy && <Loader2 className="animate-spin" />}Clone</Button></DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}

function GrepDialog({ open, onClose, path, apiBase, onOpen }) {
  const [query, setQuery] = useState('');
  const [results, setResults] = useState(null);
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState('');
  useEffect(() => { if (open) { setResults(null); setErr(''); } }, [open]);
  return (
    <Dialog open={open} onOpenChange={(o) => !o && onClose()}>
      <DialogContent className="sm:max-w-2xl">
        <DialogHeader><DialogTitle>Search in files</DialogTitle><DialogDescription className="truncate">Text inside files under <span className="font-mono">{path}</span></DialogDescription></DialogHeader>
        <form className="flex gap-2" onSubmit={async (e) => {
          e.preventDefault();
          setBusy(true); setErr('');
          try { const r = await api.post(`${apiBase}/grep`, { dir_path: path, query }); setResults(r.data || []); } catch (x) { setErr(x.message); }
          setBusy(false);
        }}>
          <Input value={query} onChange={(e) => setQuery(e.target.value)} placeholder="DB_PASSWORD, function name, text…" className="font-mono" autoFocus />
          <Button type="submit" disabled={!query || busy}>{busy ? <Loader2 className="animate-spin" /> : <Search />}Search</Button>
        </form>
        {err && <p className="text-sm text-destructive">{err}</p>}
        {results && (
          <div className="max-h-[50vh] divide-y overflow-y-auto rounded-md border">
            {!results.length && <p className="p-4 text-center text-sm text-muted-foreground">No matches.</p>}
            {results.map((r, i) => (
              <button key={`${r.file_path}:${r.line_number}:${i}`} type="button" onClick={() => onOpen(r.file_path)} className="block w-full px-3 py-2 text-left hover:bg-muted/60">
                <p className="truncate font-mono text-xs"><span className="font-medium">{r.file_path}</span><span className="text-muted-foreground">:{r.line_number}</span></p>
                <p className="truncate font-mono text-[11px] text-muted-foreground">{r.snippet}</p>
              </button>
            ))}
          </div>
        )}
      </DialogContent>
    </Dialog>
  );
}
