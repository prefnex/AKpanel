import React, { Suspense, lazy, useCallback, useEffect, useState } from 'react';
import { Routes, Route, Navigate, useLocation, useNavigate } from 'react-router-dom';
import { useQuery, useQueryClient } from '@tanstack/react-query';
import { AlertTriangle, Globe, Loader2, Lock, RefreshCw, Rocket, HardDrive } from 'lucide-react';
import { Button } from '../components/ui/button';
import { motion } from 'motion/react';
import AppShell from '../components/app/AppShell';
import AuthScreen from '../components/app/AuthScreen';
import AuthAside from '../components/app/AuthAside';
import { Skeleton } from '../components/ui/skeleton';
import { clientNav } from '../config/clientNav';
import { api, request } from '../lib/api';
import { showToast } from '../lib/toast';

const ClientDashboard = lazy(() => import('./components/ClientDashboard'));
const ClientWebsitesPage = lazy(() => import('./components/ClientWebsitesPage'));
const ClientDNSPage = lazy(() => import('./components/ClientDNSPage'));
const ClientSubdomainsPage = lazy(() => import('./components/ClientSubdomainsPage'));
const ClientAliasesPage = lazy(() => import('./components/ClientAliasesPage'));
const ClientRedirectsPage = lazy(() => import('./components/ClientRedirectsPage'));
const ClientSSLPage = lazy(() => import('./components/ClientSSLPage'));
const ClientForwardersPage = lazy(() => import('./components/mail/ClientForwardersPage'));
const ClientAutorespondersPage = lazy(() => import('./components/mail/ClientAutorespondersPage'));
const ClientFiltersPage = lazy(() => import('./components/mail/ClientFiltersPage'));
const ClientSpamPage = lazy(() => import('./components/mail/ClientSpamPage'));
const ClientMailRoutingPage = lazy(() => import('./components/mail/ClientMailRoutingPage'));
const ClientMailImportPage = lazy(() => import('./components/mail/ClientMailImportPage'));
const ClientSendingPage = lazy(() => import('./components/mail/ClientSendingPage'));
const ClientFixAccountPage = lazy(() => import('./components/tools/ClientFixAccountPage'));
const ClientGitPage = lazy(() => import('./components/tools/ClientGitPage'));
const ClientCloudflarePage = lazy(() => import('./components/tools/ClientCloudflarePage'));
const ClientAppsPage = lazy(() => import('./components/apps/ClientAppsPage'));
const ClientPostgresPage = lazy(() => import('./components/engines/ClientPostgresPage'));
const ClientMongoPage = lazy(() => import('./components/engines/ClientMongoPage'));
const ClientNodePage = lazy(() => import('./components/engines/ClientNodePage'));
const ClientRedisPage = lazy(() => import('./components/engines/ClientRedisPage'));
const ClientSecurityPage = lazy(() => import('./components/ClientSecurityPage'));
const ClientMalwarePage = lazy(() => import('./components/ClientMalwarePage'));
const ClientDatabasesPage = lazy(() => import('./components/ClientDatabasesPage'));
const FileManagerV2 = lazy(() => import('../components/FileManagerV2'));
const ClientFTPPage = lazy(() => import('./components/ClientFTPPage'));
const ClientCronPage = lazy(() => import('./components/ClientCronPage'));
const ClientPHPPage = lazy(() => import('./components/ClientPHPPage'));
const ClientEmailsPage = lazy(() => import('./components/ClientEmailsPage'));
const ClientBackupsPage = lazy(() => import('./components/ClientBackupsPage'));

const TOKEN_KEYS = ['akpanel_client_token', 'ak_client_token'];
const USER_KEYS = ['akpanel_client_user', 'ak_client_user'];

function readToken() {
  try {
    return TOKEN_KEYS.map((k) => localStorage.getItem(k)).find(Boolean) || '';
  } catch {
    return '';
  }
}

function readUser() {
  try {
    return JSON.parse(USER_KEYS.map((k) => localStorage.getItem(k)).find(Boolean) || 'null');
  } catch {
    return null;
  }
}

function PageFallback() {
  return (
    <div className="space-y-4">
      <Skeleton className="h-8 w-56" />
      <Skeleton className="h-4 w-80 max-w-full" />
      <Skeleton className="h-64" />
    </div>
  );
}

function UsageMeter({ label, used, total, unit = 'MB' }) {
  const pct = total ? Math.min(100, Math.round((used / total) * 100)) : 0;
  return (
    <div className="space-y-1">
      <div className="flex justify-between text-[11px]">
        <span className="text-muted-foreground">{label}</span>
        <span className="tabular">{used ?? 0} / {total ?? '∞'} {unit}</span>
      </div>
      <div className="h-1 overflow-hidden rounded-full bg-sidebar-accent">
        <motion.div
          className={pct >= 90 ? 'h-full bg-destructive' : pct >= 75 ? 'h-full bg-warning' : 'h-full bg-primary'}
          initial={{ width: 0 }}
          animate={{ width: `${pct}%` }}
          transition={{ duration: 0.6 }}
        />
      </div>
    </div>
  );
}

// LimitBanner: the account is over a plan limit. Sites are paused and nothing new can be added
// until usage drops; deleting things and "Check again" are always allowed.
function LimitBanner({ stats, onRecheck, checking }) {
  if (stats?.status !== 'suspended') return null;
  return (
    <div className="mb-6 flex flex-col gap-3 rounded-lg border border-destructive/40 bg-destructive/10 p-4 sm:flex-row sm:items-center">
      <AlertTriangle className="h-5 w-5 shrink-0 text-destructive" />
      <div className="min-w-0 flex-1 text-sm">
        <p className="font-medium text-destructive">{stats.suspended_reason || 'Your account is over a plan limit'}</p>
        <p className="text-muted-foreground">Your websites are paused and new files, mail or databases cannot be added. Delete what you no longer need (or ask your host for a bigger plan), then check again — everything comes back on its own.</p>
      </div>
      <Button size="sm" variant="outline" onClick={onRecheck} disabled={checking}>
        {checking ? <Loader2 className="animate-spin" /> : <RefreshCw />}Check again
      </Button>
    </div>
  );
}

// Legacy client pages call fetch() directly with their own headers; make sure every
// /api/client/ request carries the session and reacts to suspension.
function useLegacyClientFetch(onSignedOut) {
  useEffect(() => {
    const originalFetch = window.fetch.bind(window);
    window.fetch = async (input, init = {}) => {
      const url = typeof input === 'string' ? input : input?.url || '';
      if (url.startsWith('/api/client/') && !url.includes('/api/client/auth/login')) {
        const token = readToken();
        const headers = new Headers(init.headers || {});
        if (token && !headers.has('Authorization')) headers.set('Authorization', `Bearer ${token}`);
        init = { ...init, headers };
      }
      const res = await originalFetch(input, init);
      if (url.startsWith('/api/client/') && res.status === 401 && !url.includes('/auth/login')) onSignedOut();
      if (res.status === 403) {
        try {
          const body = await res.clone().json();
          if (String(body?.message || '').toLowerCase().includes('suspend')) onSignedOut(body.message);
        } catch {
          /* not JSON */
        }
      }
      return res;
    };
    return () => {
      window.fetch = originalFetch;
    };
  }, [onSignedOut]);
}

export default function ClientApp() {
  const location = useLocation();
  const navigate = useNavigate();
  const qc = useQueryClient();
  const [token, setToken] = useState(readToken);
  const [user, setUser] = useState(readUser);

  const signOutLocal = useCallback((message) => {
    [...TOKEN_KEYS, ...USER_KEYS].forEach((k) => localStorage.removeItem(k));
    qc.clear();
    setToken('');
    setUser(null);
    if (message) showToast(message, 'error');
  }, [qc]);

  useLegacyClientFetch(signOutLocal);

  useEffect(() => {
    const onUnauthorized = (e) => {
      const url = String(e.detail?.url || '');
      if (url.startsWith('/api/client/') && !url.includes('/auth/login')) signOutLocal();
    };
    window.addEventListener('akpanel:unauthorized', onUnauthorized);
    return () => window.removeEventListener('akpanel:unauthorized', onUnauthorized);
  }, [signOutLocal]);

  const statsQuery = useQuery({
    queryKey: ['client', 'stats'],
    queryFn: () => api.get('/api/client/stats').then((r) => r.data),
    enabled: !!token,
    refetchInterval: 30_000,
  });
  const stats = statsQuery.data;
  const [rechecking, setRechecking] = useState(false);
  const recheck = async () => {
    setRechecking(true);
    try {
      const r = await api.post('/api/client/account/recheck', {});
      showToast(r.message, r.data?.status === 'suspended' ? 'error' : 'success');
      qc.invalidateQueries({ queryKey: ['client'] });
    } catch (e) {
      showToast(e.message, 'error');
    }
    setRechecking(false);
  };

  const handleLogout = async () => {
    try {
      await request('/api/client/auth/logout', { method: 'POST' });
    } catch {
      /* local sign-out still happens */
    }
    signOutLocal();
  };

  if (!token) {
    return (
      <AuthScreen
        title="Sign in to your hosting"
        subtitle="Manage websites, mail, databases and files."
        icon={Globe}
        usernameLabel="Account username"
        usernamePlaceholder="e.g. client1"
        onSubmit={async ({ username, password, otp }) => {
          let data;
          try {
            data = await api.post('/api/client/auth/login', { username, password, otp });
          } catch (e) {
            // A cluster primary sends accounts that live on another server to that server's panel.
            if (e.body?.redirect && /^https:\/\//.test(e.body.redirect)) { window.location.href = e.body.redirect; return; }
            throw e;
          }
          TOKEN_KEYS.forEach((k) => localStorage.setItem(k, data.token));
          USER_KEYS.forEach((k) => localStorage.setItem(k, JSON.stringify(data.user)));
          setUser(data.user);
          setToken(data.token);
        }}
        footer={
          <p className="text-center text-xs text-muted-foreground">
            Server administrators sign in on port <span className="font-mono">2087</span>.
          </p>
        }
        aside={
          <AuthAside
            heading="Your sites, your space"
            points={[
              { icon: Lock, title: 'Private by design', text: 'Your files, PHP and cron jobs run under your own isolated account.' },
              { icon: Rocket, title: 'Deploy in minutes', text: 'Domains, SSL, databases and mailboxes from one place.' },
              { icon: HardDrive, title: 'Know your limits', text: 'Disk, bandwidth and quotas are always visible.' },
            ]}
          />
        }
      />
    );
  }

  const username = user?.username || stats?.username || 'user';
  const isFileManager = ['/files', '/filemanager', '/filemanager/standalone'].includes(location.pathname);
  // The file manager always opens in its own tab, optionally at a site's folder.
  const openFileManager = (dir) => {
    const q = dir ? `?path=${encodeURIComponent(dir)}` : '';
    window.open(`/filemanager/standalone${q}`, '_blank', 'noopener');
  };
  const fileManager = (
    <FileManagerV2
      showToast={showToast}
      standalone
      apiBase="/api/client/files"
      jailRoot={`/home/${username}`}
      dashboardHref="/"
    />
  );

  if (location.pathname === '/filemanager/standalone') {
    return (
      <div className="flex h-screen w-screen flex-col overflow-hidden">
        <Suspense fallback={<PageFallback />}>{fileManager}</Suspense>
      </div>
    );
  }

  return (
    <AppShell
      nav={clientNav}
      brand={{ name: stats?.main_domain || 'My hosting', subtitle: stats?.package_name || 'Client portal', icon: Globe }}
      user={{ name: username, detail: user?.email || stats?.email || 'Hosting account' }}
      badges={{
        '/websites': stats?.domains_used || undefined,
        '/databases': stats?.databases_used || undefined,
        '/emails': stats?.emails_used || undefined,
      }}
      onLogout={handleLogout}
      fullBleed={isFileManager}
      sidebarFooter={
        stats && (
          <div className="space-y-2 rounded-md border border-sidebar-border p-2.5 group-data-[collapsible=icon]:hidden">
            <UsageMeter label="Disk" used={stats.disk_used_mb} total={stats.disk_quota_mb} />
            <UsageMeter label="Bandwidth" used={stats.bandwidth_used_mb} total={stats.bandwidth_limit_mb} />
          </div>
        )
      }
    >
      <LimitBanner stats={stats} onRecheck={recheck} checking={rechecking} />
      <Suspense fallback={<PageFallback />}>
        <Routes location={location}>
          <Route path="/" element={<ClientDashboard stats={stats} showToast={showToast} />} />
          <Route path="/dashboard" element={<Navigate to="/" replace />} />
          <Route path="/websites" element={<ClientWebsitesPage showToast={showToast} onNavigateFiles={openFileManager} />} />
          <Route path="/subdomains" element={<ClientSubdomainsPage onNavigateFiles={openFileManager} />} />
          <Route path="/aliases" element={<ClientAliasesPage />} />
          <Route path="/redirects" element={<ClientRedirectsPage />} />
          <Route path="/ssl" element={<ClientSSLPage />} />
          <Route path="/dns" element={<ClientDNSPage showToast={showToast} />} />
          <Route path="/databases" element={<ClientDatabasesPage showToast={showToast} username={username} />} />
          <Route path="/files" element={<Navigate to="/filemanager/standalone" replace />} />
          <Route path="/filemanager" element={<Navigate to="/filemanager/standalone" replace />} />
          <Route path="/ftp" element={<ClientFTPPage showToast={showToast} username={username} serverIP={stats?.server_ip} />} />
          <Route path="/emails" element={<ClientEmailsPage showToast={showToast} />} />
          <Route path="/email/forwarders" element={<ClientForwardersPage />} />
          <Route path="/email/autoresponders" element={<ClientAutorespondersPage />} />
          <Route path="/email/filters" element={<ClientFiltersPage />} />
          <Route path="/email/spam" element={<ClientSpamPage />} />
          <Route path="/email/routing" element={<ClientMailRoutingPage />} />
          <Route path="/email/import" element={<ClientMailImportPage />} />
          <Route path="/email/sending" element={<ClientSendingPage />} />
          <Route path="/postgres" element={<ClientPostgresPage username={username} />} />
          <Route path="/mongo" element={<ClientMongoPage username={username} />} />
          <Route path="/node" element={<ClientNodePage />} />
          <Route path="/redis" element={<ClientRedisPage />} />
          <Route path="/security" element={<ClientSecurityPage />} />
          <Route path="/malware" element={<ClientMalwarePage />} />
          <Route path="/apps" element={<ClientAppsPage username={username} />} />
          <Route path="/tools/fix" element={<ClientFixAccountPage />} />
          <Route path="/git" element={<ClientGitPage />} />
          <Route path="/cloudflare" element={<ClientCloudflarePage />} />
          <Route path="/cron" element={<ClientCronPage showToast={showToast} username={username} />} />
          <Route path="/php" element={<ClientPHPPage showToast={showToast} username={username} serverIP={stats?.server_ip} />} />
          <Route path="/backups" element={<ClientBackupsPage showToast={showToast} stats={stats} />} />
          <Route path="*" element={<Navigate to="/" replace />} />
        </Routes>
      </Suspense>
    </AppShell>
  );
}
