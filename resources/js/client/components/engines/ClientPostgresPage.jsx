import { toast } from 'sonner';
import { ExternalLink } from 'lucide-react';
import { Button } from '@/components/ui/button';
import { api } from '@/lib/api';
import EnginePage from './EnginePage';

async function openAdminer(database) {
  const w = window.open('about:blank', '_blank');
  try {
    const r = await api.post('/api/client/postgres/adminer', { database: database || '' });
    if (w) w.location.href = r.data.url; else window.location.href = r.data.url;
  } catch (e) {
    w?.close();
    toast.error(e.message);
  }
}

const CFG = {
  title: 'PostgreSQL',
  description: 'PostgreSQL databases and users. Each user gets exactly the rights you choose per database; other accounts can never connect to yours.',
  base: 'postgres',
  access: { owner: 'Owner', all: 'All privileges', rw: 'Read & write', read: 'Read only' },
  defaultAccess: 'rw',
  connection: () => [['Host', '127.0.0.1'], ['Port', '5432']],
  headerActions: (d) => d.adminer && <Button variant="outline" onClick={() => openAdminer('')}><ExternalLink />Adminer</Button>,
  dbActions: (db) => <Button size="sm" variant="outline" onClick={() => openAdminer(db.name)}><ExternalLink />Open</Button>,
};

export default function ClientPostgresPage({ username }) {
  return <EnginePage cfg={CFG} username={username} />;
}
