import { useState } from 'react';
import { useMutation } from '@tanstack/react-query';
import { toast } from 'sonner';
import { Loader2, Wrench } from 'lucide-react';
import { Button } from '@/components/ui/button';
import { Card } from '@/components/ui/card';
import { Switch } from '@/components/ui/switch';
import PageHeader from '@/components/app/PageHeader';
import { api } from '@/lib/api';
import { TaskProgress } from '../mail/shared';

const ITEMS = [
  { key: 'permissions', title: 'Fix permissions', text: 'Every file back to your account, folders 755 and files 644. Fixes "403 Forbidden" and uploads that cannot be changed after moving a site here.' },
  { key: 'protect_php', title: 'Protect PHP files', text: 'PHP files 640, so only your account can read them (configuration files with passwords stay private). Needs "Fix permissions".', requires: 'permissions' },
  { key: 'symlinks', title: 'Internal Server Error from .htaccess', text: 'Change Options FollowSymLinks to SymLinksIfOwnerMatch in every .htaccess — the server refuses the first one with a 500 error.' },
  { key: 'remove_handler', title: 'Remove AddHandler', text: 'Delete AddHandler / SetHandler lines for PHP from .htaccess files. They come from other hosts and make PHP files download instead of run.' },
];

export default function ClientFixAccountPage() {
  const [opt, setOpt] = useState({ permissions: true, protect_php: false, symlinks: false, remove_handler: false });
  const [taskID, setTaskID] = useState('');
  const run = useMutation({
    mutationFn: () => api.post('/api/client/tools/fix', opt),
    onSuccess: (r) => setTaskID(r.data.task_id),
    onError: (e) => toast.error(e.message),
  });
  return (
    <div className="space-y-6">
      <PageHeader title="Fix account issues" description="One-click repairs for the problems sites usually have after being copied from another host." />
      <Card className="divide-y">
        {ITEMS.map((it) => {
          const disabled = it.requires && !opt[it.requires];
          return (
            <label key={it.key} className="flex cursor-pointer items-start gap-4 p-4">
              <Switch checked={!!opt[it.key] && !disabled} disabled={disabled} onCheckedChange={(v) => setOpt((o) => ({ ...o, [it.key]: v }))} className="mt-0.5" />
              <span>
                <span className="font-medium">{it.title}</span>
                <span className="block text-sm text-muted-foreground">{it.text}</span>
              </span>
            </label>
          );
        })}
      </Card>
      <div className="flex justify-end">
        <Button onClick={() => run.mutate()} disabled={run.isPending || !(opt.permissions || opt.symlinks || opt.remove_handler)}>
          {run.isPending ? <Loader2 className="animate-spin" /> : <Wrench />}Fix selected issues
        </Button>
      </div>
      <TaskProgress id={taskID} />
    </div>
  );
}
