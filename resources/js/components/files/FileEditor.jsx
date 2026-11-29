import { useEffect, useRef, useState } from 'react';
import Editor from '@monaco-editor/react';
import { Loader2, Save, X, WrapText } from 'lucide-react';
import { Button } from '@/components/ui/button';
import { Dialog, DialogContent, DialogDescription, DialogTitle } from '@/components/ui/dialog';
import { cn } from '@/lib/utils';
import { monacoLanguage } from './fileUtils';

function useDarkMode() {
  const [dark, setDark] = useState(() => document.documentElement.classList.contains('dark'));
  useEffect(() => {
    const obs = new window.MutationObserver(() => setDark(document.documentElement.classList.contains('dark')));
    obs.observe(document.documentElement, { attributes: true, attributeFilter: ['class'] });
    return () => obs.disconnect();
  }, []);
  return dark;
}

/**
 * FileEditor: tabbed code editor in a full-screen dialog. tabs: [{path, name, content, saved}].
 * Ctrl/Cmd+S saves the active tab; closing a tab with unsaved changes asks first.
 */
export default function FileEditor({ tabs, active, onActive, onChange, onClose, onCloseAll, onSave }) {
  const dark = useDarkMode();
  const [saving, setSaving] = useState(false);
  const [wrap, setWrap] = useState(false);
  const tab = tabs[active];
  const saveRef = useRef(null);

  const save = async () => {
    if (!tab || saving) return;
    setSaving(true);
    try { await onSave(active); } finally { setSaving(false); }
  };
  saveRef.current = save;

  useEffect(() => {
    const onKey = (e) => {
      if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === 's') {
        e.preventDefault();
        saveRef.current?.();
      }
    };
    window.addEventListener('keydown', onKey);
    return () => window.removeEventListener('keydown', onKey);
  }, []);

  const closeTab = (i) => {
    const t = tabs[i];
    if (t && t.content !== t.saved && !window.confirm(`Close ${t.name} without saving?`)) return;
    onClose(i);
  };
  const closeAll = () => {
    if (tabs.some((t) => t.content !== t.saved) && !window.confirm('Close the editor? Unsaved changes are lost.')) return;
    onCloseAll();
  };

  return (
    <Dialog open={tabs.length > 0} onOpenChange={(o) => !o && closeAll()}>
      <DialogContent className="flex h-[92vh] max-w-[96vw] flex-col gap-0 overflow-hidden p-0 sm:max-w-[96vw] [&>button]:hidden">
        <DialogTitle className="sr-only">Edit {tab?.name}</DialogTitle>
        <DialogDescription className="sr-only">{tab?.path}</DialogDescription>
        <div className="flex items-center gap-2 border-b bg-muted/30 px-2">
          <div className="flex min-w-0 flex-1 overflow-x-auto">
            {tabs.map((t, i) => (
              <div
                key={t.path}
                role="tab"
                tabIndex={0}
                aria-selected={i === active}
                onClick={() => onActive(i)}
                onKeyDown={(e) => e.key === 'Enter' && onActive(i)}
                className={cn(
                  'group flex max-w-[14rem] shrink-0 cursor-pointer items-center gap-1.5 border-b-2 px-3 py-2.5 text-xs',
                  i === active ? 'border-primary bg-background font-medium' : 'border-transparent text-muted-foreground hover:text-foreground',
                )}
                title={t.path}
              >
                <span className="truncate font-mono">{t.name}</span>
                {t.content !== t.saved && <span className="h-1.5 w-1.5 shrink-0 rounded-full bg-primary" aria-label="Unsaved" />}
                <button type="button" onClick={(e) => { e.stopPropagation(); closeTab(i); }} className="rounded p-0.5 opacity-60 hover:bg-muted hover:opacity-100" aria-label={`Close ${t.name}`}>
                  <X className="h-3 w-3" />
                </button>
              </div>
            ))}
          </div>
          <Button size="sm" variant="ghost" onClick={() => setWrap((w) => !w)} className={cn(wrap && 'bg-muted')} title="Wrap long lines"><WrapText /></Button>
          <Button size="sm" onClick={save} disabled={!tab || saving || tab.content === tab.saved}>
            {saving ? <Loader2 className="animate-spin" /> : <Save />}Save
          </Button>
          <Button size="icon" variant="ghost" className="h-8 w-8" onClick={closeAll} aria-label="Close editor"><X className="h-4 w-4" /></Button>
        </div>
        <div className="flex items-center justify-between border-b px-3 py-1 font-mono text-[11px] text-muted-foreground">
          <span className="truncate">{tab?.path}</span>
          <span className="shrink-0">{monacoLanguage(tab?.name || '')} · Ctrl+S to save</span>
        </div>
        <div className="min-h-0 flex-1">
          {tab && (
            <Editor
              key={tab.path}
              path={tab.path}
              defaultLanguage={monacoLanguage(tab.name)}
              value={tab.content}
              theme={dark ? 'vs-dark' : 'light'}
              onChange={(v) => onChange(active, v ?? '')}
              loading={<div className="flex h-full items-center justify-center text-sm text-muted-foreground"><Loader2 className="mr-2 h-4 w-4 animate-spin" />Loading editor…</div>}
              options={{
                fontSize: 13,
                minimap: { enabled: true },
                wordWrap: wrap ? 'on' : 'off',
                scrollBeyondLastLine: false,
                automaticLayout: true,
                tabSize: 4,
                renderWhitespace: 'selection',
                smoothScrolling: true,
              }}
            />
          )}
        </div>
      </DialogContent>
    </Dialog>
  );
}
