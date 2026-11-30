import { useState } from 'react';
import { useMutation } from '@tanstack/react-query';
import { toast } from 'sonner';
import { Download, Inbox, Loader2 } from 'lucide-react';
import { Button } from '@/components/ui/button';
import { Card } from '@/components/ui/card';
import { Input } from '@/components/ui/input';
import { Label } from '@/components/ui/label';
import { Switch } from '@/components/ui/switch';
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select';
import PageHeader from '@/components/app/PageHeader';
import EmptyState from '@/components/app/EmptyState';
import { api } from '@/lib/api';
import { MailboxPicker, TaskProgress, useMailboxes, useSelectedMailbox } from './shared';

const PORTS = { ssl: 993, starttls: 143, none: 143 };

export default function ClientMailImportPage() {
  const mailboxes = useMailboxes();
  const boxes = mailboxes.data || [];
  const [email, setEmail] = useSelectedMailbox(boxes);
  const [f, setF] = useState({ host: '', port: 993, security: 'ssl', user: '', password: '', folder: '', skip_verify: false });
  const [taskID, setTaskID] = useState('');
  const set = (k) => (v) => setF((x) => ({ ...x, [k]: v }));
  const start = useMutation({
    mutationFn: () => api.post('/api/client/mail/import', { ...f, email, port: Number(f.port) || 993 }),
    onSuccess: (r) => { setTaskID(r.data.task_id); setF((x) => ({ ...x, password: '' })); toast.success(r.message); },
    onError: (e) => toast.error(e.message, { duration: 10000 }),
  });

  return (
    <div className="space-y-6">
      <PageHeader title="Email importer" description="Copy every folder and message from a mailbox on another server (any IMAP provider) into one of your mailboxes. Nothing is deleted on either side; running it again only adds what is new." />
      {!mailboxes.isLoading && !boxes.length ? (
        <EmptyState icon={Inbox} title="No mailboxes" description="Create the mailbox to import into first." />
      ) : (
        <Card className="p-5">
          <form onSubmit={(e) => { e.preventDefault(); start.mutate(); }} className="space-y-5">
            <div className="grid gap-4 md:grid-cols-2">
              <div className="space-y-2">
                <Label>Import into</Label>
                <MailboxPicker list={boxes} value={email} onChange={setEmail} className="w-full" />
              </div>
              <div className="space-y-2">
                <Label htmlFor="imp-folder">Into folder <span className="font-normal text-muted-foreground">(optional)</span></Label>
                <Input id="imp-folder" value={f.folder} onChange={(e) => set('folder')(e.target.value)} placeholder="Leave empty to merge into the same folders" />
              </div>
            </div>
            <div className="grid gap-4 md:grid-cols-[1fr_10rem_7rem]">
              <div className="space-y-2">
                <Label htmlFor="imp-host">IMAP server</Label>
                <Input id="imp-host" value={f.host} onChange={(e) => set('host')(e.target.value.trim())} placeholder="imap.gmail.com" className="font-mono" required />
              </div>
              <div className="space-y-2">
                <Label>Security</Label>
                <Select value={f.security} onValueChange={(v) => setF((x) => ({ ...x, security: v, port: PORTS[v] }))}>
                  <SelectTrigger><SelectValue /></SelectTrigger>
                  <SelectContent><SelectItem value="ssl">SSL/TLS</SelectItem><SelectItem value="starttls">STARTTLS</SelectItem><SelectItem value="none">None</SelectItem></SelectContent>
                </Select>
              </div>
              <div className="space-y-2">
                <Label htmlFor="imp-port">Port</Label>
                <Input id="imp-port" type="number" value={f.port} onChange={(e) => set('port')(e.target.value)} />
              </div>
            </div>
            <div className="grid gap-4 md:grid-cols-2">
              <div className="space-y-2">
                <Label htmlFor="imp-user">Login</Label>
                <Input id="imp-user" value={f.user} onChange={(e) => set('user')(e.target.value)} placeholder="you@oldhost.com" autoComplete="off" required />
              </div>
              <div className="space-y-2">
                <Label htmlFor="imp-pass">Password</Label>
                <Input id="imp-pass" type="password" value={f.password} onChange={(e) => set('password')(e.target.value)} autoComplete="new-password" required />
                <p className="text-xs text-muted-foreground">Used once for this import and never stored. Gmail and Outlook need an app password.</p>
              </div>
            </div>
            <label className="flex items-center gap-2 text-sm"><Switch checked={f.skip_verify} onCheckedChange={set('skip_verify')} />Accept a self-signed certificate on the old server</label>
            <div className="flex justify-end">
              <Button type="submit" disabled={start.isPending || !email || !f.host || !f.user || !f.password}>{start.isPending ? <Loader2 className="animate-spin" /> : <Download />}Start import</Button>
            </div>
          </form>
        </Card>
      )}
      <TaskProgress id={taskID} />
    </div>
  );
}
