import { useEffect, useState } from 'react';
import { AlertTriangle, Loader2, Save, ShieldBan } from 'lucide-react';
import { Button } from '@/components/ui/button';
import { Card } from '@/components/ui/card';
import { Input } from '@/components/ui/input';
import { Label } from '@/components/ui/label';
import { Skeleton } from '@/components/ui/skeleton';
import { Switch } from '@/components/ui/switch';
import PageHeader from '@/components/app/PageHeader';
import EmptyState from '@/components/app/EmptyState';
import { MailboxPicker, useMailboxes, useSelectedMailbox } from './shared';
import { useMailRules } from './ClientFiltersPage';

export default function ClientSpamPage() {
  const mailboxes = useMailboxes();
  const boxes = mailboxes.data || [];
  const [email, setEmail] = useSelectedMailbox(boxes);
  const { q, rules, spamActive, save } = useMailRules(email);
  const [spam, setSpam] = useState({ enabled: false, junk_score: 5, delete_score: 0 });
  useEffect(() => { if (rules) setSpam({ enabled: false, junk_score: 5, delete_score: 0, ...rules.spam }); }, [rules]);

  return (
    <div className="space-y-6">
      <PageHeader
        title="Spam filter"
        description="Every incoming message gets a spam score (higher is more likely spam). Choose what happens to high scores, per mailbox."
        actions={<MailboxPicker list={boxes} value={email} onChange={setEmail} />}
      />
      {spamActive === false && (
        <div className="flex gap-3 rounded-lg border border-warning/40 bg-warning/10 p-4 text-sm">
          <AlertTriangle className="h-5 w-5 shrink-0 text-warning" />
          <p>Spam scoring is turned off on this server, so these settings have no effect yet. Ask your host to enable it.</p>
        </div>
      )}
      {mailboxes.isLoading || q.isLoading ? <Skeleton className="h-48" /> : !boxes.length ? (
        <EmptyState icon={ShieldBan} title="No mailboxes" description="Create a mailbox first." />
      ) : (
        <Card className="space-y-5 p-5">
          <label className="flex items-center justify-between gap-4">
            <span>
              <span className="font-medium">Filter spam for {email}</span>
              <span className="block text-sm text-muted-foreground">Spam goes to the Junk folder instead of the inbox.</span>
            </span>
            <Switch checked={spam.enabled} onCheckedChange={(v) => setSpam({ ...spam, enabled: v })} />
          </label>
          <div className="grid gap-4 sm:grid-cols-2">
            <div className="space-y-2">
              <Label htmlFor="spam-junk">Move to Junk from score</Label>
              <Input id="spam-junk" type="number" min={1} max={20} value={spam.junk_score} disabled={!spam.enabled} onChange={(e) => setSpam({ ...spam, junk_score: Number(e.target.value) })} />
              <p className="text-xs text-muted-foreground">5 is the usual value. Lower catches more spam and more real mail.</p>
            </div>
            <div className="space-y-2">
              <Label htmlFor="spam-del">Delete outright from score</Label>
              <Input id="spam-del" type="number" min={0} max={30} value={spam.delete_score} disabled={!spam.enabled} onChange={(e) => setSpam({ ...spam, delete_score: Number(e.target.value) })} />
              <p className="text-xs text-muted-foreground">0 keeps everything in Junk. 15 or more only deletes certain spam.</p>
            </div>
          </div>
          <div className="flex justify-end">
            <Button onClick={() => save.mutate({ ...rules, spam })} disabled={save.isPending}>{save.isPending ? <Loader2 className="animate-spin" /> : <Save />}Save</Button>
          </div>
        </Card>
      )}
    </div>
  );
}
