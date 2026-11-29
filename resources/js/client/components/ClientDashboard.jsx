import { Link } from 'react-router-dom';
import { motion } from 'motion/react';
import {
  ArchiveRestore, ArrowUpRight, Clock, Code2, Database, ExternalLink, FolderTree, Globe, HardDrive, Mail, Network,
  Server, ShieldCheck, Activity, Cpu,
} from 'lucide-react';
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from '@/components/ui/card';
import { Badge } from '@/components/ui/badge';
import { Button } from '@/components/ui/button';
import { Skeleton } from '@/components/ui/skeleton';
import StatCard from '@/components/app/StatCard';
import { api } from '@/lib/api';
import { staggerContainer, staggerItem } from '@/lib/motion';
import { DetailRow, UsageBar, openPhpMyAdmin } from './clientUI';

const TOOLS = [
  { title: 'Domains', desc: 'Sites, document roots and PHP per site', icon: Globe, to: '/websites' },
  { title: 'File manager', desc: 'Browse, edit and upload files', icon: FolderTree, href: '/filemanager/standalone' },
  { title: 'Databases', desc: 'MySQL databases and users', icon: Database, to: '/databases' },
  { title: 'Email', desc: 'Mailboxes and webmail', icon: Mail, to: '/emails' },
  { title: 'DNS records', desc: 'A, CNAME, MX and TXT records', icon: Network, to: '/dns' },
  { title: 'FTP', desc: 'Accounts and connection details', icon: Server, to: '/ftp' },
  { title: 'Cron jobs', desc: 'Scheduled commands', icon: Clock, to: '/cron' },
  { title: 'PHP settings', desc: 'Version and limits', icon: Code2, to: '/php' },
  { title: 'Backups', desc: 'Download, restore and schedule', icon: ArchiveRestore, to: '/backups' },
];

function ToolTile({ tool }) {
  const Icon = tool.icon;
  const inner = (
    <>
      <div className="flex h-9 w-9 shrink-0 items-center justify-center rounded-md border bg-muted/40 transition-colors group-hover:border-primary/40 group-hover:bg-primary/10">
        <Icon className="h-4 w-4 text-muted-foreground transition-colors group-hover:text-primary" />
      </div>
      <div className="min-w-0 flex-1">
        <p className="flex items-center gap-1 text-sm font-medium">{tool.title}{tool.href && <ExternalLink className="h-3 w-3 text-muted-foreground" />}</p>
        <p className="truncate text-xs text-muted-foreground">{tool.desc}</p>
      </div>
      <ArrowUpRight className="h-4 w-4 text-muted-foreground opacity-0 transition-opacity group-hover:opacity-100" />
    </>
  );
  const cls = 'group flex items-center gap-3 rounded-lg border p-3 transition-colors hover:border-primary/40 hover:bg-muted/30';
  return (
    <motion.div variants={staggerItem}>
      {tool.href
        ? <a href={tool.href} target="_blank" rel="noopener" className={cls}>{inner}</a>
        : <Link to={tool.to} className={cls}>{inner}</Link>}
    </motion.div>
  );
}

export default function ClientDashboard({ stats }) {
  const loading = !stats;
  const s = stats || {};
  const limit = (used, max) => (max > 0 ? `${used} of ${max}` : `${used} · unlimited`);

  return (
    <div className="space-y-6">
      <div className="flex flex-col gap-4 pb-2 sm:flex-row sm:items-end sm:justify-between">
        <div className="space-y-1">
          <h1 className="text-2xl font-semibold tracking-tight">{loading ? <Skeleton className="h-8 w-56" /> : `Hello, ${s.username}`}</h1>
          <p className="flex flex-wrap items-center gap-2 text-sm text-muted-foreground">
            {s.main_domain && <a href={`https://${s.main_domain}`} target="_blank" rel="noopener" className="inline-flex items-center gap-1 font-medium text-foreground hover:underline">{s.main_domain}<ExternalLink className="h-3 w-3" /></a>}
            {s.package_name && <Badge variant="muted">{s.package_name}</Badge>}
            {s.php_version && <Badge variant="outline" className="font-mono">PHP {s.php_version}</Badge>}
            {s.autossl && <Badge variant="success"><ShieldCheck className="h-3 w-3" />AutoSSL</Badge>}
          </p>
        </div>
        <div className="flex gap-2">
          <Button variant="outline" onClick={() => openPhpMyAdmin(api)}><Database />phpMyAdmin</Button>
          <Button asChild><a href="/filemanager/standalone" target="_blank" rel="noopener"><FolderTree />File manager</a></Button>
        </div>
      </div>

      <motion.div variants={staggerContainer()} initial="initial" animate="animate" className="grid gap-3 sm:grid-cols-2 xl:grid-cols-4">
        <StatCard label="Disk" value={s.disk_used_mb || 0} suffix="MB" hint={s.disk_quota_mb ? `of ${s.disk_quota_mb.toLocaleString()} MB` : 'Unlimited'} percent={s.disk_quota_mb ? s.disk_pct : undefined} icon={HardDrive} loading={loading} />
        <StatCard label="Bandwidth" value={s.bandwidth_used_mb || 0} suffix="MB" hint={s.bandwidth_limit_mb ? `of ${s.bandwidth_limit_mb.toLocaleString()} MB this month` : 'Unlimited'} percent={s.bandwidth_limit_mb ? s.bandwidth_pct : undefined} icon={Activity} loading={loading} />
        <StatCard label="Domains" value={s.domains_used || 0} hint={limit(s.domains_used || 0, s.max_domains || 0)} icon={Globe} loading={loading} />
        <StatCard label="Mailboxes" value={s.emails_used || 0} hint={limit(s.emails_used || 0, s.max_emails || 0)} icon={Mail} loading={loading} />
      </motion.div>

      <div className="grid gap-4 lg:grid-cols-[1fr_22rem]">
        <Card>
          <CardHeader className="pb-3">
            <CardTitle className="text-base">Tools</CardTitle>
            <CardDescription>Everything for your sites, mail and data.</CardDescription>
          </CardHeader>
          <CardContent>
            <motion.div variants={staggerContainer(0.03)} initial="initial" animate="animate" className="grid gap-2 sm:grid-cols-2 2xl:grid-cols-3">
              {TOOLS.map((t) => <ToolTile key={t.title} tool={t} />)}
            </motion.div>
          </CardContent>
        </Card>

        <div className="space-y-4">
          <Card>
            <CardHeader className="pb-2"><CardTitle className="text-base">Plan usage</CardTitle></CardHeader>
            <CardContent className="space-y-3">
              <div><p className="mb-1 text-xs text-muted-foreground">Databases</p><UsageBar used={s.databases_used || 0} total={s.max_databases || 0} /></div>
              <div><p className="mb-1 text-xs text-muted-foreground">FTP accounts</p><UsageBar used={s.ftp_used || 0} total={s.max_ftp || 0} /></div>
              <div><p className="mb-1 text-xs text-muted-foreground">Files (inodes)</p><UsageBar used={s.inodes_used || 0} total={s.inodes_limit || 0} /></div>
            </CardContent>
          </Card>
          <Card>
            <CardHeader className="pb-2">
              <CardTitle className="flex items-center gap-2 text-base"><Cpu className="h-4 w-4" />Resources</CardTitle>
            </CardHeader>
            <CardContent className="space-y-3">
              <div><p className="mb-1 text-xs text-muted-foreground">Memory in use (all your PHP and processes)</p><UsageBar used={s.memory_used_mb || 0} total={s.memory_mb || 0} unit="MB" /></div>
              <div className="grid grid-cols-2 gap-2 text-xs">
                <div className="rounded-md border p-2"><p className="text-muted-foreground">CPU</p><p className="font-medium">{s.cpu_percent ? `${s.cpu_percent}% (${(s.cpu_percent / 100).toFixed(s.cpu_percent % 100 ? 1 : 0)} core)` : 'No cap'}</p></div>
                <div className="rounded-md border p-2"><p className="text-muted-foreground">Processes</p><p className="font-medium">{s.max_processes || 'No cap'}</p></div>
                <div className="rounded-md border p-2"><p className="text-muted-foreground">PHP per request</p><p className="font-medium">{s.ram_limit_mb ? `${s.ram_limit_mb} MB` : 'No cap'}</p></div>
                <div className="rounded-md border p-2"><p className="text-muted-foreground">Disk I/O</p><p className="font-medium">{s.io_mbps ? `${s.io_mbps} MB/s` : 'No cap'}</p></div>
              </div>
            </CardContent>
          </Card>
          <Card>
            <CardHeader className="pb-1"><CardTitle className="text-base">Account details</CardTitle></CardHeader>
            <CardContent className="divide-y">
              <DetailRow label="Server IP" value={s.server_ip || s.ip_address} />
              <DetailRow label="Home folder" value={s.home_dir} />
              {(s.nameservers || []).map((ns, i) => <DetailRow key={ns} label={`Nameserver ${i + 1}`} value={ns} />)}
            </CardContent>
          </Card>
        </div>
      </div>
    </div>
  );
}
