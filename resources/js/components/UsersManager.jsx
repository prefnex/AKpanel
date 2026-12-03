import React, { useState, useEffect } from 'react';
import {
  Users, 
  UserPlus, 
  Trash2, 
  Key, 
  Globe, 
  HardDrive, 
  Activity, 
  Layers, 
  Terminal, 
  ExternalLink, 
  Search, 
  RefreshCw,
  Sparkles,
  Wrench,
  Download,
  ShieldCheck,
  CheckCircle2,
  AlertTriangle,
  Server,
  Cpu,
  Mail,
  FileCode,
  Sliders,
  Settings,
  Edit2,
  Gauge,
  Zap
} from 'lucide-react';
import AccountLimitsDialog from './users/AccountLimitsDialog';
import { Card } from './ui/card';
import { Button } from './ui/button';
import { Input } from './ui/input';
import { Badge } from './ui/badge';
import { Dialog, DialogContent, DialogHeader, DialogTitle, DialogFooter } from './ui/dialog';
import { Switch } from './ui/switch';

export default function UsersManager({ showToast }) {
  const [users, setUsers] = useState([]);
  const [packages, setPackages] = useState([]);
  const [loading, setLoading] = useState(false);
  const [search, setSearch] = useState('');
  const [filterType, setFilterType] = useState('all'); // all, active, suspended, reseller

  // Modals state
  const [isCreateOpen, setIsCreateOpen] = useState(false);
  const [isPassModalOpen, setIsPassModalOpen] = useState(false);
  const [isPkgModalOpen, setIsPkgModalOpen] = useState(false);
  const [selectedUser, setSelectedUser] = useState(null);
  const [newPassword, setNewPassword] = useState('');
  const [targetPackage, setTargetPackage] = useState('');
  const [limitsUser, setLimitsUser] = useState(null);

  // Create Form State (Matching Screenshot 3)
  const [formData, setFormData] = useState({
    main_domain: '',
    username: '',
    password: '',
    email: '',
    server_ip: '',
    document_root: '/public_html',
    package_id: 'standard',
    is_reseller: false,
    language: 'en',
    inode_limit: 0,
    process_limit: 40,
    open_files_limit: 200,
    backup_enabled: true,
    shell_access: false,
    autossl: true,
    create_mysql: true,
    want_ipv6: false,
    node: 'auto',
  });
  // Multi-server cluster (primary): accounts come from every server; new ones are placed.
  const [clusterInfo, setClusterInfo] = useState({ on: false, warnings: [] });
  const [placement, setPlacement] = useState([]);
  const [haGroups, setHAGroups] = useState([]);

  // Null until the server reports whether per-user IPv6 allocation is switched on.
  const [ipv6Offer, setIpv6Offer] = useState(null);

  const [provisionTaskId, setProvisionTaskId] = useState(localStorage.getItem('akpanel_user_provision_task') || '');
  const [provisionLogs, setProvisionLogs] = useState([]);
  const [provisionProgress, setProvisionProgress] = useState(0);
  const [provisionStep, setProvisionStep] = useState('');
  const [provisionStatus, setProvisionStatus] = useState('idle'); // idle | running | completed | failed
  const [provisionError, setProvisionError] = useState('');
  const [isProvisioning, setIsProvisioning] = useState(false);
  const [availableIpOptions, setAvailableIpOptions] = useState([]);

  const fetchUsers = async () => {
    setLoading(true);
    try {
      const res = await fetch('/api/users');
      if (res.ok) {
        const json = await res.json();
        setUsers(json.data || []);
        setClusterInfo({ on: !!json.cluster, warnings: json.warnings || [] });
      }
    } catch (e) {
      console.error(e);
    } finally {
      setLoading(false);
    }
  };

  useEffect(() => {
    if (!clusterInfo.on || !isCreateOpen) return;
    fetch(`/api/cluster/placement?package_id=${encodeURIComponent(formData.package_id || '')}`)
      .then((r) => (r.ok ? r.json() : null))
      .then((j) => setPlacement(j?.data || []))
      .catch(() => setPlacement([]));
    fetch('/api/cluster/groups')
      .then((r) => (r.ok ? r.json() : null))
      .then((j) => setHAGroups((j?.data || []).filter((g) => g.status === 'ready')))
      .catch(() => setHAGroups([]));
  }, [clusterInfo.on, isCreateOpen, formData.package_id]);

  const fetchIpv6Offer = async () => {
    try {
      const res = await fetch('/api/settings/server');
      if (!res.ok) return;
      const json = await res.json();
      const capability = json.ipv6 || {};
      const settings = json.data || {};
      if (capability.available && capability.can_allocate && settings.ipv6_enabled && settings.ipv6_per_user) {
        setIpv6Offer({ subnet: capability.subnet });
        setFormData(prev => ({ ...prev, want_ipv6: true }));
      } else {
        setIpv6Offer(null);
      }
    } catch (e) {
      console.error(e);
    }
  };

  const fetchPackages = async () => {
    try {
      const res = await fetch('/api/packages');
      if (res.ok) {
        const json = await res.json();
        setPackages(json.data || []);
        if (json.data?.length > 0 && !formData.package_id) {
          setFormData(prev => ({ ...prev, package_id: json.data[0].id }));
        }
      }
    } catch (e) {
      console.error(e);
    }
  };

  const fetchIps = async () => {
    try {
      const res = await fetch('/api/ips');
      const statsRes = await fetch('/api/system/stats');
      let primaryIp = '127.0.0.1';
      if (statsRes.ok) {
        const sJson = await statsRes.json();
        if (sJson.data?.system_info?.server_ip) {
          primaryIp = sJson.data.system_info.server_ip;
        }
      }
      const options = [{ value: primaryIp, label: `${primaryIp} (Shared)` }];
      if (res.ok) {
        const json = await res.json();
        if (json.data && Array.isArray(json.data)) {
          json.data.forEach(ip => {
            const ipVal = ip.ip_address || ip.ip;
            if (!ipVal) return;
            const label = `${ipVal} (${ip.type || 'Dedicated'})`;
            if (!options.some(o => o.value === ipVal)) {
              options.push({ value: ipVal, label });
            }
          });
        }
      }
      setAvailableIpOptions(options);
      setFormData(prev => ({ ...prev, server_ip: prev.server_ip || options[0]?.value || primaryIp }));
    } catch (e) {
      setAvailableIpOptions([{ value: '127.0.0.1', label: 'Dynamic Shared IP' }]);
    }
  };

  useEffect(() => {
    fetchUsers();
    fetchPackages();
    fetchIps();
    fetchIpv6Offer();
  }, []);

  useEffect(() => {
    if (!provisionTaskId) return;
    let cancelled = false;
    const poll = async () => {
      try {
        const res = await fetch(`/api/users/provision/status?task_id=${provisionTaskId}`);
        if (!res.ok) return;
        const json = await res.json();
        const task = json.data;
        if (!task || cancelled) return;
        setProvisionLogs(task.logs || []);
        setProvisionProgress(task.progress || 0);
        setProvisionStep(task.current_step || '');
        if (task.status === 'completed') {
          setIsProvisioning(false);
          setProvisionStatus('completed');
          setProvisionError('');
          localStorage.removeItem('akpanel_user_provision_task');
          setProvisionTaskId('');
          setIsCreateOpen(false);
          const who = task.subject || formData.username || 'account';
          showToast(`User created successfully: ${who}`, 'success');
          fetchUsers();
        } else if (task.status === 'failed') {
          setIsProvisioning(false);
          setProvisionStatus('failed');
          setProvisionError(task.error || 'Provisioning failed');
          localStorage.removeItem('akpanel_user_provision_task');
          const shortErr = (task.error || 'Provisioning failed').split('\n')[0];
          showToast(shortErr, 'error');
        } else if (task.status === 'running') {
          setProvisionStatus('running');
        }
      } catch (e) {
        console.error(e);
      }
    };
    poll();
    const id = setInterval(poll, 2000);
    return () => {
      cancelled = true;
      clearInterval(id);
    };
  }, [provisionTaskId]);

  useEffect(() => {
    const recover = async () => {
      const storedId = provisionTaskId || localStorage.getItem('akpanel_user_provision_task');
      if (!storedId) return;
      try {
        const res = await fetch(`/api/users/provision/status?task_id=${storedId}`);
        if (!res.ok) return;
        const json = await res.json();
        const task = json.data;
        if (!task) return;
        setProvisionLogs(task.logs || []);
        setProvisionProgress(task.progress || 0);
        setProvisionStep(task.current_step || '');
        if (task.status === 'running') {
          setProvisionTaskId(storedId);
          localStorage.setItem('akpanel_user_provision_task', storedId);
          setIsProvisioning(true);
          setProvisionStatus('running');
        } else if (task.status === 'failed') {
          setProvisionStatus('failed');
          setProvisionError(task.error || 'Provisioning failed');
          localStorage.removeItem('akpanel_user_provision_task');
        }
      } catch (e) {
        console.error(e);
      }
    };
    recover();
  }, []);

  const generateRandomPassword = () => {
    const chars = 'abcdefghjkmnpqrstuvwxyzABCDEFGHJKLMNPQRSTUVWXYZ23456789!@#$%&*';
    let pass = '';
    for (let i = 0; i < 14; i++) {
      pass += chars.charAt(Math.floor(Math.random() * chars.length));
    }
    setFormData(prev => ({ ...prev, password: pass }));
  };

  const handleDomainChange = (domain) => {
    const cleanDomain = domain.toLowerCase().replace(/^(https?:\/\/)?(www\.)?/, '').trim();
    // Auto-generate username from domain (up to 8 alphanumeric chars)
    const suggestedUser = cleanDomain.split('.')[0].replace(/[^a-z0-9]/g, '').slice(0, 8);
    setFormData(prev => ({
      ...prev,
      main_domain: cleanDomain,
      username: prev.username ? prev.username : suggestedUser,
    }));
  };

  const handleCreateUser = async (e) => {
    e.preventDefault();
    setIsProvisioning(true);
    setProvisionStatus('running');
    setProvisionError('');
    setProvisionLogs([]);
    setProvisionProgress(0);
    setProvisionStep('');
    try {
      const res = await fetch('/api/users/provision', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(formData),
      });
      const json = await res.json();
      if (!res.ok) throw new Error(json.message);

      if (json.task_id) {
        setProvisionTaskId(json.task_id);
        localStorage.setItem('akpanel_user_provision_task', json.task_id);
        showToast('User provisioning started — track progress below');
      } else {
        showToast(json.message);
        setIsCreateOpen(false);
        fetchUsers();
      }
    } catch (err) {
      setIsProvisioning(false);
      setProvisionStatus('failed');
      setProvisionError(err.message);
      showToast(err.message, 'error');
    }
  };

  const resetProvisionUI = () => {
    setProvisionStatus('idle');
    setProvisionError('');
    setProvisionLogs([]);
    setProvisionProgress(0);
    setProvisionStep('');
    setProvisionTaskId('');
    setIsProvisioning(false);
  };

  const handleToggleActive = async (user) => {
    const isSuspended = user.status === 'suspended';
    const action = isSuspended ? 'unsuspend' : 'suspend';

    try {
      const res = await fetch(`/api/users/${action}`, {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ username: user.username, reason: 'Admin toggle switch' }),
      });
      const json = await res.json();
      if (!res.ok) throw new Error(json.message);

      showToast(json.message);
      fetchUsers();
    } catch (err) {
      showToast(err.message, 'error');
    }
  };

  // Recreates the Linux user, home layout, PHP-FPM pool and vhosts from the panel record.
  const handleRepair = async (user) => {
    try {
      showToast(`Repairing ${user.username}…`);
      const res = await fetch('/api/users/repair', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ username: user.username }),
      });
      const json = await res.json();
      const log = (json.data?.log || []).join(' · ');
      if (!res.ok) throw new Error(`${json.message}${log ? ` — ${log}` : ''}`);
      showToast(`${json.message}${log ? `: ${log}` : ''}`);
      fetchUsers();
    } catch (err) {
      showToast(err.message, 'error');
    }
  };

  const handleFixPermissions = async (user) => {
    try {
      const res = await fetch('/api/users/fix-permissions', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ username: user.username }),
      });
      const json = await res.json();
      if (!res.ok) throw new Error(json.message);

      showToast(`Permissions repaired for ${user.username} (chown & chmod 755/644)`);
    } catch (err) {
      showToast(err.message, 'error');
    }
  };

  const handleChangePackage = async (e) => {
    e.preventDefault();
    if (!selectedUser || !targetPackage) return;

    try {
      const res = await fetch('/api/users/change-package', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ username: selectedUser.username, package_id: targetPackage }),
      });
      const json = await res.json();
      if (!res.ok) throw new Error(json.message);

      showToast(json.message);
      setIsPkgModalOpen(false);
      setSelectedUser(null);
      fetchUsers();
    } catch (err) {
      showToast(err.message, 'error');
    }
  };

  const handleResetPassword = async (e) => {
    e.preventDefault();
    if (!selectedUser || !newPassword) return;

    try {
      const res = await fetch('/api/users/reset-password', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ username: selectedUser.username, password: newPassword }),
      });
      const json = await res.json();
      if (!res.ok) throw new Error(json.message);

      showToast(json.message);
      setIsPassModalOpen(false);
      setSelectedUser(null);
      setNewPassword('');
    } catch (err) {
      showToast(err.message, 'error');
    }
  };

  const handleDeleteUser = async (user) => {
    if (!confirm(`CAUTION: Permanently delete '${user.username}'? This will delete all files in ${user.home_dir}, databases, and VirtualHosts!`)) return;

    try {
      const res = await fetch('/api/users/delete', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ username: user.username }),
      });
      const json = await res.json();
      if (!res.ok) throw new Error(json.message);

      showToast(json.message);
      fetchUsers();
    } catch (err) {
      showToast(err.message, 'error');
    }
  };

  const handleExportCSV = () => {
    const headers = ['Username', 'Main Domain', 'IP Address', 'Email', 'Package', 'Status', 'Disk Used MB', 'Disk Quota MB', 'Inodes', 'Setup Time'];
    const rows = users.map(u => [
      u.username,
      u.main_domain || '',
      u.ip_address || 'Shared',
      u.email || '',
      u.package_name || u.package_id,
      u.status,
      u.disk_used_mb || 0,
      u.disk_quota_mb || 'Unlimited',
      u.inodes_used || 0,
      u.setup_time || u.created_at || ''
    ]);

    const csvContent = 'data:text/csv;charset=utf-8,' + [headers.join(','), ...rows.map(e => e.join(','))].join('\n');
    const encodedUri = encodeURI(csvContent);
    const link = document.createElement('a');
    link.setAttribute('href', encodedUri);
    link.setAttribute('download', `akpanel_accounts_${new Date().toISOString().slice(0, 10)}.csv`);
    document.body.appendChild(link);
    link.click();
    document.body.removeChild(link);
    showToast('Accounts list exported to CSV');
  };

  // Filter accounts
  const filteredUsers = users.filter(u => {
    const matchesSearch = u.username.toLowerCase().includes(search.toLowerCase()) || 
      (u.main_domain && u.main_domain.toLowerCase().includes(search.toLowerCase())) ||
      (u.email && u.email.toLowerCase().includes(search.toLowerCase()));

    if (!matchesSearch) return false;

    if (filterType === 'active') return u.status === 'active';
    if (filterType === 'suspended') return u.status === 'suspended';
    if (filterType === 'reseller') return u.is_reseller;
    return true;
  });

  const totalDiskUsedMB = users.reduce((acc, u) => acc + (u.disk_used_mb || u.DiskUsedMB || 0), 0);

  return (
    <div className="space-y-6 select-none">
      {/* Header & Global Disk Meter (Matching Screenshot 2 Top) */}
      <div className="flex flex-wrap items-center justify-between gap-4 border-b border-zinc-800/80 pb-4">
        <div>
          <h1 className="text-2xl font-bold text-white tracking-tight flex items-center gap-2.5">
            <Users className="w-6 h-6 text-blue-400" />
            <span>List Accounts</span>
          </h1>
          <span className="text-xs text-zinc-400 font-mono mt-0.5 block">
            Total number of accounts: <strong className="text-white font-bold">{users.length}</strong>
          </span>
        </div>

        {/* Global Server Disk Meter Bar */}
        <div className="flex-1 max-w-md hidden md:block">
          <div className="flex items-center justify-between text-[11px] font-mono text-zinc-400 mb-1">
            <span className="flex items-center gap-1.5 text-zinc-300">
              <HardDrive className="w-3.5 h-3.5 text-emerald-400" />
              <span>Disk Usage / Users</span>
            </span>
            <span className="text-emerald-400 font-bold">{(totalDiskUsedMB / 1024).toFixed(2)} GB Total</span>
          </div>
          <div className="w-full h-2.5 rounded-full bg-zinc-900 border border-zinc-800 overflow-hidden">
            <div 
              className="h-full rounded-full bg-gradient-to-r from-emerald-500 to-teal-400 transition-all duration-500" 
              style={{ width: `${Math.min(100, Math.max(5, (totalDiskUsedMB / 102400) * 100))}%` }} 
            />
          </div>
        </div>

        <div className="flex items-center gap-2">
          <Button
            size="sm"
            variant="outline"
            onClick={handleExportCSV}
            className="rounded-2xl border-zinc-800 hover:border-zinc-700 text-xs font-semibold text-zinc-300 gap-1.5"
          >
            <Download className="w-3.5 h-3.5 text-amber-400" />
            <span>Export to Csv</span>
          </Button>

          <Button
            onClick={() => {
              generateRandomPassword();
              setIsCreateOpen(true);
            }}
            className="rounded-2xl bg-blue-600 hover:bg-blue-500 text-white font-bold text-xs gap-1.5 shadow-lg shadow-blue-600/20"
          >
            <UserPlus className="w-4 h-4" />
            <span>New Account</span>
          </Button>
        </div>
      </div>

      {/* Filter and Search Bar (Matching Screenshot 2 Controls) */}
      <div className="flex flex-wrap items-center justify-between gap-3 bg-[#121215] border border-zinc-800/80 rounded-2xl p-3 shadow-sm">
        <div className="relative w-64 md:w-80">
          <Search className="w-3.5 h-3.5 text-zinc-500 absolute left-3 top-2.5" />
          <Input
            type="text"
            placeholder="Search username, domain, email..."
            value={search}
            onChange={(e) => setSearch(e.target.value)}
            className="pl-9 h-8 bg-zinc-950 border-zinc-800 rounded-xl text-xs text-white"
          />
        </div>

        {/* Radio Filter Pills */}
        <div className="flex items-center gap-2 text-xs font-medium">
          {[
            { id: 'all', label: 'All' },
            { id: 'active', label: 'Active' },
            { id: 'suspended', label: 'Suspended' },
            { id: 'reseller', label: 'Reseller' }
          ].map(f => (
            <button
              key={f.id}
              onClick={() => setFilterType(f.id)}
              className={`px-3 py-1 rounded-xl text-xs transition font-mono ${
                filterType === f.id 
                  ? 'bg-blue-600/20 border border-blue-500/40 text-blue-400 font-bold' 
                  : 'text-zinc-400 hover:text-white hover:bg-zinc-900 border border-transparent'
              }`}
            >
              {f.label}
            </button>
          ))}
        </div>
      </div>

      {clusterInfo.warnings.length > 0 && (
        <div className="rounded-2xl border border-amber-500/30 bg-amber-500/10 p-3 text-xs text-amber-300">
          {clusterInfo.warnings.map((w) => <p key={w}>{w}</p>)}
        </div>
      )}

      {/* Accounts Table (Matching Screenshot 2 Columns) */}
      <Card className="bg-[#121215] border-zinc-800/80 rounded-3xl p-4 shadow-sm overflow-hidden">
        <div className="overflow-x-auto">
          <table className="w-full text-left text-xs font-sans">
            <thead className="bg-zinc-900/80 uppercase text-[10px] text-zinc-400 border-b border-zinc-800 font-mono tracking-wider">
              <tr>
                <th className="py-3 px-3">Username</th>
                <th className="py-3 px-3">Domain</th>
                {clusterInfo.on && <th className="py-3 px-3">Server</th>}
                <th className="py-3 px-3">IP Address</th>
                <th className="py-3 px-3">Email</th>
                <th className="py-3 px-3">Setup Time</th>
                <th className="py-3 px-3">Package</th>
                <th className="py-3 px-3">Reseller</th>
                <th className="py-3 px-3">Bandwidth</th>
                <th className="py-3 px-3">Disk Usage</th>
                <th className="py-3 px-3 text-center">Actions</th>
              </tr>
            </thead>
            <tbody className="divide-y divide-zinc-800/50">
              {filteredUsers.length === 0 ? (
                <tr>
                  <td colSpan={clusterInfo.on ? 11 : 10} className="text-center py-10 text-zinc-500 font-sans">
                    No accounts match the selected filter.
                  </td>
                </tr>
              ) : (
                filteredUsers.map((u, i) => {
                  const diskUsed = u.disk_used_mb ?? u.DiskUsedMB ?? 0;
                  const diskQuota = u.disk_quota_mb ?? u.DiskQuotaMB ?? 0;
                  const bwUsed = u.bandwidth_used_mb ?? u.BandwidthUsedMB ?? 0;
                  const bwLimit = u.bandwidth_limit_mb ?? u.BandwidthLimitMB ?? 0;
                  const diskPct = diskQuota > 0 ? Math.min(100, Math.round((diskUsed / diskQuota) * 100)) : 5;
                  const isSuspended = u.status === 'suspended';

                  return (
                    <tr key={i} className="hover:bg-zinc-900/40 transition group">
                      {/* Username */}
                      <td className="py-3 px-3">
                        <div className="font-bold text-white flex items-center gap-1.5 font-mono">
                          <span>{u.username}</span>
                          {u.username === 'root' || u.username === 'admin' ? (
                            <Badge className="bg-purple-500/10 border-purple-500/30 text-purple-400 text-[8px] px-1 py-0">ROOT</Badge>
                          ) : null}
                        </div>
                      </td>
                      {/* Domain */}
                      <td className="py-3 px-3">
                        {u.main_domain ? (
                          <a
                            href={`http://${u.main_domain}`}
                            target="_blank"
                            rel="noopener noreferrer"
                            className="font-mono text-cyan-400 hover:underline flex items-center gap-1"
                          >
                            <span>{u.main_domain}</span>
                            <ExternalLink className="w-3 h-3 text-zinc-500 opacity-0 group-hover:opacity-100 transition" />
                          </a>
                        ) : (
                          <span className="text-zinc-500 font-mono">None</span>
                        )}
                      </td>
                      {clusterInfo.on && (
                        <td className="py-3 px-3">
                          <span className={u.node_offline ? 'text-red-400' : 'text-zinc-300'}>{u.group_name ? `Group: ${u.group_name}` : (u.node_name || '—')}</span>
                          {u.node_offline && <span className="block text-[10px] text-red-400">not answering</span>}
                        </td>
                      )}

                      {/* IP Address */}
                      <td className="py-3 px-3 font-mono text-zinc-400 text-[11px]">
                        {u.ip_address || availableIpOptions[0]?.value || 'Shared IP'}
                      </td>

                      {/* Email */}
                      <td className="py-3 px-3 font-mono text-zinc-400 text-[11px] truncate max-w-[150px]">
                        {u.email || 'admin@' + (u.main_domain || 'domain.com')}
                      </td>

                      {/* Setup Time */}
                      <td className="py-3 px-3 font-mono text-zinc-500 text-[10px]">
                        {u.setup_time || u.created_at || 'Recently'}
                      </td>

                      {/* Package with Quick Edit */}
                      <td className="py-3 px-3">
                        <div className="flex items-center gap-1.5 text-xs text-white">
                          <span className="font-semibold">{u.package_name || u.package_id || 'Standard'}</span>
                          <button
                            onClick={() => {
                              setSelectedUser({ ...u });
                              setTargetPackage(u.package_id || 'standard');
                              setIsPkgModalOpen(true);
                            }}
                            className="p-1 text-zinc-500 hover:text-white transition rounded"
                            title="Change Package"
                          >
                            <Edit2 className="w-3 h-3" />
                          </button>
                        </div>
                      </td>

                      {/* Reseller */}
                      <td className="py-3 px-3">
                        {u.is_reseller ? (
                          <Badge className="bg-blue-500/10 text-blue-400 border-blue-500/30 text-[9px]">Reseller</Badge>
                        ) : (
                          <span className="text-zinc-600 font-mono">---</span>
                        )}
                      </td>

                      {/* Bandwidth Usage */}
                      <td className="py-3 px-3">
                        <div className="space-y-1">
                          <div className="flex items-center justify-between text-[10px] text-zinc-400">
                            <span>{u.bandwidth_used_mb || 0} MB</span>
                            <span className="text-zinc-500">{u.bandwidth_limit_mb === 0 ? 'Unlimited' : `${u.bandwidth_limit_mb} MB`}</span>
                          </div>
                          <div className="w-full bg-zinc-800 h-1.5 rounded-full overflow-hidden">
                            <div className="bg-cyan-500 h-full rounded-full" style={{ width: `${Math.min(100, (u.bandwidth_limit_mb ? (u.bandwidth_used_mb / u.bandwidth_limit_mb) * 100 : 5))}%` }} />
                          </div>
                        </div>
                      </td>

                      {/* Disk Usage */}
                      <td className="py-3 px-3">
                        <div className="space-y-1">
                          <div className="flex items-center justify-between text-[10px] text-zinc-400">
                            <span>{u.disk_used_mb || 0} MB</span>
                            <span className="text-zinc-500">{u.disk_quota_mb === 0 ? 'Unlimited' : `${u.disk_quota_mb} MB`}</span>
                          </div>
                          <div className="w-full bg-zinc-800 h-1.5 rounded-full overflow-hidden">
                            <div className="bg-emerald-500 h-full rounded-full" style={{ width: `${Math.min(100, (u.disk_quota_mb ? (u.disk_used_mb / u.disk_quota_mb) * 100 : 2))}%` }} />
                          </div>
                        </div>
                      </td>

                      {/* Actions (Switch, Pass, Edit, Susp, Delete) */}
                      <td className="py-3 px-3 text-right">
                        <div className="flex items-center justify-end gap-1.5">
                          {/* Broken on the system (e.g. Linux user missing): offer a repair */}
                          {u.issues?.length > 0 && (
                            <button
                              onClick={() => handleRepair(u)}
                              className="flex items-center gap-1 px-1.5 py-0.5 rounded text-[10px] font-bold uppercase tracking-wider bg-amber-500/15 text-amber-400 border border-amber-500/30 hover:bg-amber-500/25 transition"
                              title={`Needs repair: ${u.issues.join('; ')}`}
                            >
                              <AlertTriangle className="w-3 h-3" />Repair
                            </button>
                          )}
                          {/* Toggle Active Status */}
                          <button
                            onClick={() => handleToggleActive(u)}
                            className={`px-1.5 py-0.5 rounded text-[10px] font-bold tracking-wider uppercase transition ${u.status === 'active' ? 'bg-emerald-500/20 text-emerald-400 border border-emerald-500/30 hover:bg-emerald-500/30' : 'bg-rose-500/20 text-rose-400 border border-rose-500/30 hover:bg-rose-500/30'}`}
                            title={u.status === 'active' ? 'Active Account (Click to Suspend)' : 'Suspended Account (Click to Unsuspend)'}
                          >
                            {u.status === 'active' ? 'ON' : 'OFF'}
                          </button>

                          {/* Quick Password Reset */}
                          <button
                            onClick={() => {
                              setSelectedUser(u);
                              setNewPassword(generateRandomPassword());
                              setIsPassModalOpen(true);
                            }}
                            className="p-1.5 rounded-lg text-zinc-400 hover:text-white hover:bg-zinc-800 transition"
                            title="Reset Password"
                          >
                            <Key className="w-3.5 h-3.5" />
                          </button>

                          {/* Fix File Permissions */}
                          <button
                            onClick={() => handleFixPermissions(u)}
                            className="p-1.5 rounded-lg text-zinc-400 hover:text-cyan-400 hover:bg-zinc-800 transition"
                            title="Fix Permissions & Ownership"
                          >
                            <Wrench className="w-3.5 h-3.5" />
                          </button>

                          {/* Resource limits (package or per-account override) */}
                          <button
                            onClick={() => setLimitsUser({ ...u })}
                            className="p-1.5 rounded-lg text-zinc-400 hover:text-amber-400 hover:bg-zinc-800 transition"
                            title="Limits: disk, RAM, CPU, processes, counts"
                          >
                            <Gauge className="w-3.5 h-3.5" />
                          </button>

                          {/* Edit Full User Settings */}
                          <button
                            onClick={() => {
                              setSelectedUser({ ...u });
                              setIsPkgModalOpen(true);
                            }}
                            className="p-1.5 rounded-lg text-zinc-400 hover:text-indigo-400 hover:bg-zinc-800 transition"
                            title="Edit User Limits & Settings"
                          >
                            <Settings className="w-3.5 h-3.5" />
                          </button>

                          {/* Delete */}
                          <button
                            onClick={() => handleDeleteUser(u)}
                            className="p-1.5 rounded-lg text-zinc-400 hover:text-rose-400 hover:bg-zinc-800 transition"
                            title="Delete Account"
                          >
                            <Trash2 className="w-3.5 h-3.5" />
                          </button>
                        </div>
                      </td>
                    </tr>
                  );
                }))}
              </tbody>
            </table>
          </div>
        </Card>

      {/* 2. CREATE ACCOUNT MODAL */}
      <Dialog open={isCreateOpen} onOpenChange={setIsCreateOpen}>
        <DialogContent className="max-w-xl bg-zinc-900 border-zinc-800 text-white rounded-2xl p-6">
          <DialogHeader>
            <DialogTitle className="text-base font-bold text-white flex items-center gap-2">
              <UserPlus className="w-5 h-5 text-blue-400" />
              <span>Create a New Account</span>
            </DialogTitle>
          </DialogHeader>

          <form onSubmit={handleCreateUser} className="space-y-4 pt-2 text-xs">
            {/* Domain name */}
            <div className="space-y-1">
              <label className="font-bold text-zinc-300">Domain name:</label>
              <Input
                type="text"
                placeholder="example.com"
                value={formData.main_domain}
                onChange={(e) => handleDomainChange(e.target.value)}
                className="h-9 bg-zinc-950 border-zinc-800 rounded-xl text-xs text-white"
                required
              />
              <span className="text-[10px] text-zinc-500">Enter domain name without www or http://</span>
            </div>

            {/* Username */}
            <div className="space-y-1">
              <label className="font-bold text-zinc-300">Username:</label>
              <Input
                type="text"
                placeholder="username"
                value={formData.username}
                onChange={(e) => setFormData(prev => ({ ...prev, username: e.target.value.toLowerCase().replace(/[^a-z0-9]/g, '') }))}
                className="h-9 bg-zinc-950 border-zinc-800 rounded-xl text-xs text-white font-mono"
                required
              />
            </div>

            {/* Password with generator */}
            <div className="space-y-1">
              <div className="flex items-center justify-between">
                <label className="font-bold text-zinc-300">Password:</label>
                <button
                  type="button"
                  onClick={generateRandomPassword}
                  className="text-[11px] text-blue-400 hover:underline flex items-center gap-1 font-bold"
                >
                  <Sparkles className="w-3 h-3" />
                  <span>Generate Password</span>
                </button>
              </div>
              <Input
                type="text"
                value={formData.password}
                onChange={(e) => setFormData(prev => ({ ...prev, password: e.target.value }))}
                className="h-9 bg-zinc-950 border-zinc-800 rounded-xl text-xs text-white font-mono"
                required
              />
            </div>

            {/* Admin Email & Document Root */}
            <div className="grid grid-cols-2 gap-3">
              <div className="space-y-1">
                <label className="font-bold text-zinc-300">Admin Email:</label>
                <Input
                  type="email"
                  value={formData.email}
                  onChange={(e) => setFormData(prev => ({ ...prev, email: e.target.value }))}
                  className="h-9 bg-zinc-950 border-zinc-800 rounded-xl text-xs text-white"
                  required
                />
              </div>

              <div className="space-y-1">
                <label className="font-bold text-zinc-300">Document Root:</label>
                <Input
                  type="text"
                  value={formData.document_root}
                  onChange={(e) => setFormData(prev => ({ ...prev, document_root: e.target.value }))}
                  placeholder="/public_html"
                  className="h-9 bg-zinc-950 border-zinc-800 rounded-xl text-xs text-white font-mono"
                />
              </div>
            </div>

            {clusterInfo.on && (
              <div className="space-y-1">
                <label className="font-bold text-zinc-300">Server:</label>
                <select
                  value={formData.node}
                  onChange={(e) => setFormData(prev => ({ ...prev, node: e.target.value }))}
                  className="w-full h-9 bg-zinc-950 border border-zinc-800 rounded-xl text-xs text-white px-3 focus:outline-none"
                >
                  <option value="auto">Automatic{placement[0]?.score > 0 ? ` (now: ${placement[0].name})` : ''}</option>
                  {placement.map((c) => (
                    <option key={c.id} value={c.id} disabled={!(c.score > 0)}>
                      {c.name}{c.region ? ` · ${c.region}` : ''}{c.reason ? ` — ${c.reason}` : ''}
                    </option>
                  ))}
                  {haGroups.length > 0 && (
                    <optgroup label="High-availability groups">
                      {haGroups.map((g) => (
                        <option key={g.id} value={`group:${g.id}`}>
                          Group: {g.name} ({(g.members || []).length} servers{g.region ? ` · ${g.region}` : ''})
                        </option>
                      ))}
                    </optgroup>
                  )}
                </select>
                {formData.node.startsWith('group:') && (
                  <p className="text-[11px] text-amber-300/90">The account is served by every server of the group: its files are on the group's shared storage, its databases on the group's database, and its domain answers with the servers that pass the health check.</p>
                )}
                <p className="text-[11px] text-zinc-500">Automatic picks the server with the most free disk and memory and the least load, by weight (Servers page). An account on another server uses that server's own IP.</p>
              </div>
            )}

            {/* Server IPs & Package Dropdown */}
            <div className="grid grid-cols-2 gap-3">
              <div className="space-y-1">
                <label className="font-bold text-zinc-300">Server IPs:</label>
                <select
                  value={formData.server_ip}
                  onChange={(e) => setFormData(prev => ({ ...prev, server_ip: e.target.value }))}
                  className="w-full h-9 bg-zinc-950 border border-zinc-800 rounded-xl text-xs text-white px-3 focus:outline-none"
                >
                  {availableIpOptions.map((opt, idx) => (
                    <option key={idx} value={opt.value}>{opt.label}</option>
                  ))}
                </select>
                {ipv6Offer && (
                  <div className="flex items-center justify-between gap-3 pt-1 text-[11px] text-zinc-400">
                    <span>Dedicated IPv6 from {ipv6Offer.subnet}</span>
                    <Switch
                      checked={Boolean(formData.want_ipv6)}
                      onCheckedChange={(on) => setFormData(prev => ({ ...prev, want_ipv6: on }))}
                    />
                  </div>
                )}
              </div>

              <div className="space-y-1">
                <label className="font-bold text-zinc-300">Package:</label>
                <select
                  value={formData.package_id}
                  onChange={(e) => setFormData(prev => ({ ...prev, package_id: e.target.value }))}
                  className="w-full h-9 bg-zinc-950 border border-zinc-800 rounded-xl text-xs text-white px-3 focus:outline-none"
                >
                  {packages.map((p) => (
                    <option key={p.id} value={p.id}>
                      {p.name} ({p.disk_quota_mb === 0 ? 'Unlimited' : `${p.disk_quota_mb / 1024}GB`})
                    </option>
                  ))}
                </select>
              </div>
            </div>

            {/* Reseller & Language */}
            <div className="grid grid-cols-2 gap-3 pt-1">
              <div className="flex items-center justify-between gap-3 p-2 rounded-xl bg-zinc-950 border border-zinc-800">
                <label className="text-xs text-zinc-300">Reseller Privileges</label>
                <Switch
                  checked={formData.is_reseller}
                  onCheckedChange={(on) => setFormData(prev => ({ ...prev, is_reseller: on }))}
                />
              </div>

              <div className="space-y-1">
                <label className="font-bold text-zinc-300">Language:</label>
                <select
                  value={formData.language}
                  onChange={(e) => setFormData(prev => ({ ...prev, language: e.target.value }))}
                  className="w-full h-9 bg-zinc-950 border border-zinc-800 rounded-xl text-xs text-white px-3 focus:outline-none"
                >
                  <option value="en">English (en)</option>
                  <option value="ar">Arabic (العربية)</option>
                </select>
              </div>
            </div>

            <p className="pt-1 text-[11px] text-zinc-400">
              Disk, RAM, CPU, process and file limits come from the package. Override them per account afterwards with the <span className="font-semibold text-zinc-200">Limits</span> button.
            </p>

            {/* Additional Options */}
            <div className="space-y-2 pt-2 border-t border-zinc-800/60">
              <label className="font-bold text-zinc-300 block">Additional Options:</label>
              
              <div className="grid grid-cols-2 gap-2">
                <div className="flex items-center justify-between gap-3 cursor-pointer p-2 rounded-xl bg-zinc-950 border border-zinc-800">
                  <span className="text-zinc-300">Backup user account</span>
                  <Switch
                    checked={formData.backup_enabled}
                    onCheckedChange={(on) => setFormData(prev => ({ ...prev, backup_enabled: on }))}
                  />
                </div>

                <div className="flex items-center justify-between gap-3 cursor-pointer p-2 rounded-xl bg-zinc-950 border border-zinc-800">
                  <span className="text-zinc-300">Shell Access (SSH)</span>
                  <Switch
                    checked={formData.shell_access}
                    onCheckedChange={(on) => setFormData(prev => ({ ...prev, shell_access: on }))}
                  />
                </div>

                <div className="flex items-center justify-between gap-3 cursor-pointer p-2 rounded-xl bg-zinc-950 border border-zinc-800">
                  <span className="text-zinc-300">AutoSSL Certificate</span>
                  <Switch
                    checked={formData.autossl}
                    onCheckedChange={(on) => setFormData(prev => ({ ...prev, autossl: on }))}
                  />
                </div>

                <div className="flex items-center justify-between gap-3 cursor-pointer p-2 rounded-xl bg-zinc-950 border border-zinc-800">
                  <span className="text-zinc-300">Create MySQL Database</span>
                  <Switch
                    checked={formData.create_mysql}
                    onCheckedChange={(on) => setFormData(prev => ({ ...prev, create_mysql: on }))}
                  />
                </div>
              </div>
            </div>

            {(isProvisioning || provisionStatus === 'failed' || provisionTaskId) && (
              <div className={`mt-4 p-3 rounded-xl space-y-2 border ${
                provisionStatus === 'failed'
                  ? 'bg-red-950/30 border-red-800'
                  : 'bg-zinc-950 border-zinc-800'
              }`}>
                <div className={`flex justify-between text-xs ${
                  provisionStatus === 'failed' ? 'text-red-400' : 'text-zinc-400'
                }`}>
                  <span className="flex items-center gap-1.5">
                    {provisionStatus === 'failed' && <AlertTriangle className="w-3.5 h-3.5" />}
                    {provisionStatus === 'failed'
                      ? `Provisioning failed${provisionStep ? ` at ${provisionStep}` : ''}`
                      : `Provisioning${provisionStep ? `: ${provisionStep}` : '...'}`}
                  </span>
                  <span>{provisionProgress}%</span>
                </div>
                <div className="h-2 bg-zinc-800 rounded-full overflow-hidden">
                  <div
                    className={`h-full transition-all ${
                      provisionStatus === 'failed' ? 'bg-red-600' : 'bg-blue-600'
                    }`}
                    style={{ width: `${provisionProgress}%` }}
                  />
                </div>
                {provisionStatus === 'failed' && provisionError && (
                  <div className="text-[10px] font-mono text-red-300/90 bg-red-950/40 border border-red-900/50 rounded-lg p-2 max-h-24 overflow-y-auto whitespace-pre-wrap">
                    {provisionError.split('\n').slice(0, 6).join('\n')}
                  </div>
                )}
                <div className="max-h-28 overflow-y-auto text-[10px] font-mono text-zinc-500 space-y-0.5">
                  {(provisionLogs || []).slice(-8).map((line, i) => (
                    <div key={i} className={line.startsWith('Failed:') ? 'text-red-400' : ''}>{line}</div>
                  ))}
                </div>
                {provisionStatus === 'failed' && (
                  <button
                    type="button"
                    onClick={resetProvisionUI}
                    className="text-[10px] text-zinc-400 hover:text-white underline"
                  >
                    Dismiss
                  </button>
                )}
              </div>
            )}

            <DialogFooter className="pt-3 border-t border-zinc-800">
              <Button
                type="button"
                variant="ghost"
                onClick={() => setIsCreateOpen(false)}
                className="rounded-xl text-xs text-zinc-400 hover:text-white"
              >
                Close
              </Button>
              <Button
                type="submit"
                disabled={isProvisioning}
                className="rounded-xl bg-blue-600 hover:bg-blue-500 text-white font-bold text-xs shadow-md shadow-blue-600/20 px-6 disabled:opacity-50"
              >
                {isProvisioning ? 'Provisioning...' : provisionStatus === 'failed' ? 'Retry Create' : 'Create'}
              </Button>
            </DialogFooter>
          </form>
        </DialogContent>
      </Dialog>

      {/* Edit User Modal */}
      <Dialog open={isPkgModalOpen} onOpenChange={setIsPkgModalOpen}>
        <DialogContent className="bg-[#121215] border-zinc-800 text-white rounded-3xl max-w-xl p-6">
          <DialogHeader>
            <DialogTitle className="text-base font-bold flex items-center gap-2">
              <Settings className="w-4 h-4 text-purple-400" />
              <span>Edit Account Settings ({selectedUser?.username})</span>
            </DialogTitle>
          </DialogHeader>

          <form onSubmit={async (e) => {
            e.preventDefault();
            if (!selectedUser) return;
            try {
              const res = await fetch('/api/users/update', {
                method: 'POST',
                headers: { 'Content-Type': 'application/json' },
                body: JSON.stringify({
                  username: selectedUser.username,
                  email: selectedUser.email,
                  ip_address: selectedUser.ip_address,
                  package_id: selectedUser.package_id,
                  shell_access: selectedUser.shell_access,
                  autossl: selectedUser.autossl,
                  is_reseller: selectedUser.is_reseller,
                  backup_enabled: selectedUser.backup_enabled,
                }),
              });
              const json = await res.json();
              if (!res.ok) throw new Error(json.message);
              showToast(json.message || 'User account updated successfully');
              setIsPkgModalOpen(false);
              fetchUsers();
            } catch (err) {
              showToast(err.message, 'error');
            }
          }} className="space-y-4 py-2 text-xs">
            <div className="grid grid-cols-2 gap-3">
              <div>
                <label className="font-bold text-zinc-300 block mb-1">Hosting Package</label>
                <select
                  value={selectedUser?.package_id || ''}
                  onChange={(e) => setSelectedUser(prev => ({ ...prev, package_id: e.target.value }))}
                  className="w-full h-9 bg-zinc-950 border border-zinc-800 rounded-xl text-xs text-white px-3 focus:outline-none"
                >
                  {packages.map((p) => (
                    <option key={p.id} value={p.id}>
                      {p.name} ({p.disk_quota_mb === 0 ? '∞' : `${p.disk_quota_mb / 1024}GB`})
                    </option>
                  ))}
                </select>
              </div>

              <div>
                <label className="font-bold text-zinc-300 block mb-1">Account Email</label>
                <Input
                  type="email"
                  value={selectedUser?.email || ''}
                  onChange={(e) => setSelectedUser(prev => ({ ...prev, email: e.target.value }))}
                  className="bg-zinc-950 border-zinc-800 rounded-xl text-xs text-white h-9"
                />
              </div>
            </div>

            <div className="grid grid-cols-2 gap-3">
              <div>
                <label className="font-bold text-zinc-300 block mb-1">Assigned IP Address</label>
                <Input
                  type="text"
                  value={selectedUser?.ip_address || ''}
                  onChange={(e) => setSelectedUser(prev => ({ ...prev, ip_address: e.target.value }))}
                  placeholder="e.g. 167.233.222.45 (Shared)"
                  className="bg-zinc-950 border-zinc-800 rounded-xl text-xs font-mono text-white h-9"
                />
              </div>

              <div>
                <label className="font-bold text-zinc-300 block mb-1">Resource limits</label>
                <Button
                  type="button"
                  variant="outline"
                  className="h-9 w-full justify-start text-xs"
                  onClick={() => { setIsPkgModalOpen(false); setLimitsUser({ ...selectedUser }); }}
                >
                  <Gauge className="w-3.5 h-3.5" />Disk, RAM, CPU and counts…
                </Button>
              </div>
            </div>

            {/* Toggles */}
            <div className="grid grid-cols-2 gap-2 pt-2 border-t border-zinc-800">
              <div className="flex items-center justify-between gap-3 p-2 rounded-xl bg-zinc-950 border border-zinc-800">
                <span className="text-zinc-300 font-semibold">Shell Access (SSH)</span>
                <Switch
                  checked={selectedUser?.shell_access || false}
                  onCheckedChange={(on) => setSelectedUser(prev => ({ ...prev, shell_access: on }))}
                />
              </div>

              <div className="flex items-center justify-between gap-3 p-2 rounded-xl bg-zinc-950 border border-zinc-800">
                <span className="text-zinc-300 font-semibold">AutoSSL Enabled</span>
                <Switch
                  checked={selectedUser?.autossl || false}
                  onCheckedChange={(on) => setSelectedUser(prev => ({ ...prev, autossl: on }))}
                />
              </div>

              <div className="flex items-center justify-between gap-3 p-2 rounded-xl bg-zinc-950 border border-zinc-800">
                <span className="text-zinc-300 font-semibold">Reseller Privileges</span>
                <Switch
                  checked={selectedUser?.is_reseller || false}
                  onCheckedChange={(on) => setSelectedUser(prev => ({ ...prev, is_reseller: on }))}
                />
              </div>

              <div className="flex items-center justify-between gap-3 p-2 rounded-xl bg-zinc-950 border border-zinc-800">
                <span className="text-zinc-300 font-semibold">Backup User</span>
                <Switch
                  checked={selectedUser?.backup_enabled || false}
                  onCheckedChange={(on) => setSelectedUser(prev => ({ ...prev, backup_enabled: on }))}
                />
              </div>
            </div>

            <DialogFooter className="pt-2">
              <Button
                type="button"
                variant="ghost"
                onClick={() => setIsPkgModalOpen(false)}
                className="rounded-xl text-xs text-zinc-400 hover:text-white"
              >
                Cancel
              </Button>
              <Button
                type="submit"
                className="rounded-xl bg-purple-600 hover:bg-purple-500 text-white font-bold text-xs shadow-md shadow-purple-600/20"
              >
                Save Account Settings
              </Button>
            </DialogFooter>
          </form>
        </DialogContent>
      </Dialog>

      {/* Professional Universal Password Reset Modal */}
      <Dialog open={isPassModalOpen} onOpenChange={setIsPassModalOpen}>
        <DialogContent className="bg-[#121215] border-zinc-800 text-white rounded-3xl max-w-md p-6">
          <DialogHeader>
            <DialogTitle className="text-base font-bold flex items-center gap-2">
              <Key className="w-4 h-4 text-amber-400" />
              <span>Universal Password Reset ({selectedUser?.username})</span>
            </DialogTitle>
          </DialogHeader>

          <form onSubmit={handleResetPassword} className="space-y-4 py-2 text-xs">
            <div className="p-3 rounded-xl bg-amber-950/20 border border-amber-800/30 text-amber-300 space-y-1">
              <div className="font-bold flex items-center gap-1.5">
                <Zap className="w-3.5 h-3.5" />
                <span>Multi-Service Universal Sync</span>
              </div>
              <p className="text-[11px] text-amber-300/80 leading-relaxed">
                Changes password simultaneously for <strong>SSH / SFTP</strong>, <strong>MySQL database</strong>, <strong>Pure-FTPd</strong>, and the <strong>Client Web Panel</strong>.
              </p>
            </div>

            <div className="space-y-1.5">
              <div className="flex items-center justify-between">
                <label className="text-xs font-bold text-zinc-300">New Password</label>
                <button
                  type="button"
                  onClick={() => {
                    const chars = 'abcdefghjkmnpqrstuvwxyzABCDEFGHJKLMNPQRSTUVWXYZ23456789!@#$%&*';
                    let pass = '';
                    for (let i = 0; i < 16; i++) {
                      pass += chars.charAt(Math.floor(Math.random() * chars.length));
                    }
                    setNewPassword(pass);
                  }}
                  className="text-[11px] text-cyan-400 hover:text-cyan-300 font-semibold flex items-center gap-1"
                >
                  <Sparkles className="w-3 h-3" />
                  <span>Generate Strong</span>
                </button>
              </div>

              <div className="relative">
                <Input
                  type="text"
                  required
                  value={newPassword}
                  onChange={(e) => setNewPassword(e.target.value)}
                  placeholder="Enter or generate strong password"
                  className="bg-zinc-950 border-zinc-800 rounded-xl text-xs font-mono text-white pr-20"
                />
                {newPassword && (
                  <button
                    type="button"
                    onClick={() => {
                      navigator.clipboard.writeText(newPassword);
                      showToast('Password copied to clipboard!');
                    }}
                    className="absolute right-2.5 top-2 px-2 py-0.5 rounded bg-zinc-800 hover:bg-zinc-700 text-[10px] text-zinc-300"
                  >
                    Copy
                  </button>
                )}
              </div>

              {newPassword && (
                <div className="mt-2 space-y-1">
                  <div className="flex items-center justify-between text-[10px] text-zinc-400">
                    <span>Password Strength:</span>
                    <span className={newPassword.length >= 12 ? 'text-emerald-400 font-bold' : 'text-amber-400'}>
                      {newPassword.length >= 12 ? 'Strong (12+ chars)' : 'Moderate'}
                    </span>
                  </div>
                  <div className="w-full h-1 bg-zinc-900 rounded-full overflow-hidden">
                    <div 
                      className={`h-full transition-all ${newPassword.length >= 12 ? 'w-full bg-emerald-400' : 'w-1/2 bg-amber-400'}`} 
                    />
                  </div>
                </div>
              )}
            </div>

            <DialogFooter className="pt-2">
              <Button
                type="button"
                variant="ghost"
                onClick={() => setIsPassModalOpen(false)}
                className="rounded-xl text-xs text-zinc-400 hover:text-white"
              >
                Cancel
              </Button>
              <Button
                type="submit"
                className="rounded-xl bg-amber-600 hover:bg-amber-500 text-white font-bold text-xs shadow-md shadow-amber-600/20 px-5"
              >
                Reset All Passwords
              </Button>
            </DialogFooter>
          </form>
        </DialogContent>
      </Dialog>
      <AccountLimitsDialog
        user={limitsUser}
        open={!!limitsUser}
        onOpenChange={(o) => !o && setLimitsUser(null)}
        onSaved={() => fetchUsers()}
      />
    </div>
  );
}
