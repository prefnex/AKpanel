import {
  LayoutDashboard, Globe, Network, Database, FolderTree, Server, Mail, Clock, Code2, Archive,
  Layers, Link2, Shuffle, ShieldCheck, Forward, MailCheck, Filter, ShieldBan, Route, Download,
  GitBranch, Cloud, Wrench, AppWindow, Hexagon, Leaf, Rows3, Zap, Lock, ScanSearch, Send,
} from 'lucide-react';

// Client portal navigation (sidebar, breadcrumbs, ⌘K).
export const clientNav = [
  {
    label: 'Overview',
    items: [
      { title: 'Dashboard', url: '/', icon: LayoutDashboard },
      { title: 'Applications', url: '/apps', icon: AppWindow },
    ],
  },
  {
    label: 'Domains',
    items: [
      { title: 'Domains', url: '/websites', icon: Globe },
      { title: 'Subdomains', url: '/subdomains', icon: Layers },
      { title: 'Parked domains', url: '/aliases', icon: Link2 },
      { title: 'Redirects', url: '/redirects', icon: Shuffle },
      { title: 'SSL/TLS', url: '/ssl', icon: ShieldCheck },
      { title: 'DNS zone editor', url: '/dns', icon: Network },
      { title: 'Cloudflare', url: '/cloudflare', icon: Cloud },
      { title: 'PHP settings', url: '/php', icon: Code2 },
    ],
  },
  {
    label: 'Data',
    items: [
      { title: 'MySQL databases', url: '/databases', icon: Database },
      { title: 'PostgreSQL', url: '/postgres', icon: Rows3 },
      { title: 'MongoDB', url: '/mongo', icon: Leaf },
      { title: 'Redis', url: '/redis', icon: Zap },
      // Opens in its own browser tab: the file manager is a full-screen workspace.
      { title: 'File manager', url: '/filemanager/standalone', icon: FolderTree, newTab: true },
      { title: 'FTP accounts', url: '/ftp', icon: Server },
      { title: 'Backups', url: '/backups', icon: Archive },
    ],
  },
  {
    label: 'Email',
    items: [
      { title: 'Email accounts', url: '/emails', icon: Mail },
      { title: 'Forwarders', url: '/email/forwarders', icon: Forward },
      { title: 'Auto-replies', url: '/email/autoresponders', icon: MailCheck },
      { title: 'Email filters', url: '/email/filters', icon: Filter },
      { title: 'Spam filter', url: '/email/spam', icon: ShieldBan },
      { title: 'Email routing', url: '/email/routing', icon: Route },
      { title: 'Email importer', url: '/email/import', icon: Download },
      { title: 'Sending & deliverability', url: '/email/sending', icon: Send },
    ],
  },
  {
    label: 'Advanced',
    items: [
      { title: 'Node.js apps', url: '/node', icon: Hexagon },
      { title: 'Cron jobs', url: '/cron', icon: Clock },
      { title: 'Git version control', url: '/git', icon: GitBranch },
      { title: 'Fix account issues', url: '/tools/fix', icon: Wrench },
      { title: 'Security', url: '/security', icon: Lock },
      { title: 'Malware scanner', url: '/malware', icon: ScanSearch },
    ],
  },
];
