import React, { useCallback, useEffect, useRef, useState } from 'react';
import {
  Activity,
  Archive,
  CheckCircle2,
  Clock,
  Download,
  FolderOpen,
  HardDrive,
  LayoutDashboard,
  Lock,
  LogOut,
  Moon,
  Pause,
  Play,
  Plus,
  QrCode,
  RefreshCw,
  RotateCcw,
  Settings as SettingsIcon,
  ShieldCheck,
  Smartphone,
  Sun,
  Trash2,
  Users,
  X,
} from 'lucide-react';
import { QRCodeSVG } from 'qrcode.react';
import logoSvg from './assets/logo.svg';
import {
  AccountView,
  apiFetch,
  FileEntry,
  formatBytes,
  formatRate,
  LogEntry,
  Overview,
  relSnapshotPath,
  RetentionPolicy,
  Snapshot,
  TrashItem,
  VerifyReport,
} from './api';

type Page = 'overview' | 'accounts' | 'backups' | 'trash' | 'retention' | 'diagnostics' | 'settings';

export function App() {
  const [theme, setTheme] = useState<'dark' | 'light'>(() => {
    const saved = localStorage.getItem('hv-theme');
    if (saved === 'light' || saved === 'dark') return saved;
    return window.matchMedia?.('(prefers-color-scheme: light)').matches ? 'light' : 'dark';
  });
  const [page, setPage] = useState<Page>('overview');
  const [authState, setAuthState] = useState<{ checked: boolean; required: boolean; authed: boolean; user: string }>({
    checked: false,
    required: false,
    authed: false,
    user: '',
  });
  const [overview, setOverview] = useState<Overview | null>(null);
  const [accounts, setAccounts] = useState<AccountView[]>([]);
  const [snapshots, setSnapshots] = useState<Snapshot[]>([]);
  const [toast, setToast] = useState<{ kind: 'ok' | 'err'; text: string } | null>(null);

  useEffect(() => {
    document.documentElement.setAttribute('data-theme', theme);
    localStorage.setItem('hv-theme', theme);
  }, [theme]);

  const notify = useCallback((kind: 'ok' | 'err', text: string) => {
    setToast({ kind, text });
    window.setTimeout(() => setToast(null), 3500);
  }, []);

  const checkAuth = useCallback(async () => {
    try {
      const st = await apiFetch<{ authRequired: boolean; authenticated: boolean; user: string }>('/api/v1/auth/status');
      setAuthState({ checked: true, required: st.authRequired, authed: st.authenticated, user: st.user });
    } catch {
      setAuthState({ checked: true, required: false, authed: true, user: '' });
    }
  }, []);

  const refreshCore = useCallback(async () => {
    if (!authState.authed) return;
    try {
      const [ov, ac, bk] = await Promise.all([
        apiFetch<Overview>('/api/v1/overview'),
        apiFetch<{ accounts: AccountView[] }>('/api/v1/accounts'),
        apiFetch<{ snapshots: Snapshot[] }>('/api/v1/backups'),
      ]);
      setOverview(ov);
      setAccounts(ac.accounts || []);
      setSnapshots(bk.snapshots || []);
    } catch (e: unknown) {
      if (e instanceof Error && e.message === 'UNAUTHORIZED') {
        setAuthState((prev) => ({ ...prev, authed: false }));
      }
    }
  }, [authState.authed]);

  useEffect(() => {
    void checkAuth();
  }, [checkAuth]);

  useEffect(() => {
    if (!authState.authed) return;
    void refreshCore();
    const timer = window.setInterval(() => void refreshCore(), 3000);
    return () => window.clearInterval(timer);
  }, [authState.authed, refreshCore]);

  if (!authState.checked) {
    return <div className="login-page">正在加载 HyperVault...</div>;
  }

  if (authState.required && !authState.authed) {
    return <LoginPage onSuccess={() => void checkAuth()} />;
  }

  const navItems: { id: Page; label: string; icon: React.ReactNode }[] = [
    { id: 'overview', label: '总览仪表盘', icon: <LayoutDashboard size={17} /> },
    { id: 'accounts', label: '小米账号', icon: <Users size={17} /> },
    { id: 'backups', label: '整机与相册备份', icon: <Archive size={17} /> },
    { id: 'trash', label: '回收站', icon: <Trash2 size={17} /> },
    { id: 'retention', label: '保留策略', icon: <Clock size={17} /> },
    { id: 'diagnostics', label: '实时诊断日志', icon: <Activity size={17} /> },
    { id: 'settings', label: '系统设置', icon: <SettingsIcon size={17} /> },
  ];

  return (
    <div className="app-shell">
      <aside className="sidebar">
        <div className="brand">
          <img src={logoSvg} alt="HyperVault" />
          <div>
            <div className="brand-name">HyperVault</div>
            <div className="brand-sub">v{overview?.version || '0.1.0'} · 洁净室开源版</div>
          </div>
        </div>
        <nav className="nav">
          {navItems.map((it) => (
            <button
              key={it.id}
              className={`nav-btn ${page === it.id ? 'active' : ''}`}
              onClick={() => setPage(it.id)}
            >
              {it.icon}
              <span>{it.label}</span>
            </button>
          ))}
        </nav>
        <div className="sidebar-footer">
          <button
            className="btn btn-sm"
            title="切换深/浅主题"
            onClick={() => setTheme((t) => (t === 'dark' ? 'light' : 'dark'))}
          >
            {theme === 'dark' ? <Sun size={14} /> : <Moon size={14} />}
            <span>{theme === 'dark' ? '浅色' : '深色'}</span>
          </button>
          {authState.required && (
            <button
              className="btn btn-sm"
              onClick={async () => {
                await apiFetch('/api/v1/auth/logout', { method: 'POST' });
                setAuthState((prev) => ({ ...prev, authed: false }));
              }}
            >
              <LogOut size={14} />
              <span>退出</span>
            </button>
          )}
        </div>
      </aside>

      <main className="main">
        {toast && (
          <div className={`alert ${toast.kind === 'err' ? 'alert-danger' : 'alert-warning'}`} style={{ position: 'sticky', top: 10, zIndex: 50 }}>
            {toast.text}
          </div>
        )}

        {page === 'overview' && (
          <OverviewPage
            overview={overview}
            accounts={accounts}
            snapshots={snapshots}
            onGoAccounts={() => setPage('accounts')}
            onGoBackups={() => setPage('backups')}
          />
        )}
        {page === 'accounts' && (
          <AccountsPage accounts={accounts} onRefresh={refreshCore} notify={notify} />
        )}
        {page === 'backups' && (
          <BackupsPage
            accounts={accounts}
            snapshots={snapshots}
            fuseAvailable={Boolean(overview?.fuseAvailable)}
            fuseReason={overview?.fuseReason || ''}
            onRefresh={refreshCore}
            notify={notify}
          />
        )}
        {page === 'trash' && <TrashPage onRefreshCore={refreshCore} notify={notify} />}
        {page === 'retention' && <RetentionPage onRefreshCore={refreshCore} notify={notify} />}
        {page === 'diagnostics' && <DiagnosticsPage accounts={accounts} />}
        {page === 'settings' && <SettingsPage theme={theme} setTheme={setTheme} notify={notify} />}
      </main>
    </div>
  );
}

function LoginPage({ onSuccess }: { onSuccess: () => void }) {
  const [username, setUsername] = useState('admin');
  const [password, setPassword] = useState('');
  const [err, setErr] = useState('');
  const [loading, setLoading] = useState(false);

  const submit = async (e: React.FormEvent) => {
    e.preventDefault();
    setLoading(true);
    setErr('');
    try {
      await apiFetch('/api/v1/auth/login', {
        method: 'POST',
        body: JSON.stringify({ username, password }),
      });
      onSuccess();
    } catch (ex: unknown) {
      setErr(ex instanceof Error ? ex.message : '登录失败');
    } finally {
      setLoading(false);
    }
  };

  return (
    <div className="login-page">
      <form className="card login-card" onSubmit={submit}>
        <div className="brand" style={{ border: 'none', padding: '0 0 12px', marginBottom: 8 }}>
          <img src={logoSvg} alt="HyperVault" />
          <div>
            <div className="brand-name">HyperVault</div>
            <div className="brand-sub">请先登录以管理备份服务</div>
          </div>
        </div>
        {err && <div className="alert alert-danger">{err}</div>}
        <div className="field">
          <label>用户名</label>
          <input className="input" value={username} onChange={(e) => setUsername(e.target.value)} autoFocus />
        </div>
        <div className="field">
          <label>密码</label>
          <input className="input" type="password" value={password} onChange={(e) => setPassword(e.target.value)} />
        </div>
        <button className="btn btn-primary" style={{ width: '100%', justifyContent: 'center' }} disabled={loading}>
          <Lock size={15} />
          <span>{loading ? '正在验证...' : '登录'}</span>
        </button>
      </form>
    </div>
  );
}

function OverviewPage({
  overview,
  accounts,
  snapshots,
  onGoAccounts,
  onGoBackups,
}: {
  overview: Overview | null;
  accounts: AccountView[];
  snapshots: Snapshot[];
  onGoAccounts: () => void;
  onGoBackups: () => void;
}) {
  const used = overview ? Math.max(0, overview.diskTotalBytes - overview.diskFreeBytes) : 0;
  const pct = overview && overview.diskTotalBytes > 0 ? Math.min(100, (used / overview.diskTotalBytes) * 100) : 0;

  return (
    <div>
      <div className="page-header">
        <div>
          <h1 className="page-title">总览仪表盘</h1>
          <p className="page-desc">
            宿主机 {overview?.hostIp || '-'} · KCP 起始端口 {overview?.kcpPortBase || 49521}/udp · 隔离 SMB 起始端口 {overview?.smbPortBase || 1446}/tcp
          </p>
        </div>
        <div className="row">
          <button className="btn" onClick={onGoBackups}><Archive size={15} />浏览备份</button>
          <button className="btn btn-primary" onClick={onGoAccounts}><Plus size={15} />管理小米账号</button>
        </div>
      </div>

      {overview && !overview.fuseAvailable && (
        <div className="alert alert-warning">
          当前容器未挂载 /dev/fuse：{overview.fuseReason || '跨设备只读还原已优雅降级，不影响普通整机备份、浏览与校验。'}
        </div>
      )}

      <div className="grid-4">
        <div className="card">
          <div className="stat-label"><Users size={14} />小米账号槽位</div>
          <div className="stat-value">{overview?.accountCount ?? 0}</div>
          <div className="stat-sub">独立 DID、证书与 SMB 隔离</div>
        </div>
        <div className="card">
          <div className="stat-label"><Smartphone size={14} />在线澎湃设备</div>
          <div className="stat-value">{overview?.onlinePeers ?? 0}</div>
          <div className="stat-sub">HyperOS 3.0.305+ / OS4.0</div>
        </div>
        <div className="card">
          <div className="stat-label"><Archive size={14} />备份快照总数</div>
          <div className="stat-value">{overview?.snapshotCount ?? 0}</div>
          <div className="stat-sub">占用 {formatBytes(overview?.backupBytes ?? 0)}</div>
        </div>
        <div className="card">
          <div className="stat-label"><Activity size={14} />实时 SMB 吞吐</div>
          <div className="stat-value">{formatRate(overview?.smbRxRate ?? 0)}</div>
          <div className="stat-sub">下行 {formatRate(overview?.smbTxRate ?? 0)}</div>
        </div>
      </div>

      <div className="grid-2">
        <div className="card">
          <h3 className="card-title"><HardDrive size={16} />存储与跨设备还原</h3>
          <div className="row" style={{ justifyContent: 'space-between' }}>
            <span>备份卷已用 {formatBytes(used)} / {formatBytes(overview?.diskTotalBytes ?? 0)}</span>
            <span className="mono">{pct.toFixed(1)}%</span>
          </div>
          <div className="progress-track">
            <div className="progress-fill" style={{ width: `${pct}%` }} />
          </div>
          <div className="row" style={{ marginTop: 12, justifyContent: 'space-between' }}>
            <span className="stat-sub">可用空间：{formatBytes(overview?.diskFreeBytes ?? 0)}</span>
            <span className={`badge ${overview?.fuseAvailable ? 'badge-success' : 'badge-warning'}`}>
              <ShieldCheck size={12} />
              {overview?.fuseAvailable ? `FUSE 就绪 (活动还原 ${overview.activeRestores})` : 'FUSE 降级模式'}
            </span>
          </div>
        </div>

        <div className="card">
          <h3 className="card-title"><Smartphone size={16} />最近账号与设备</h3>
          {accounts.length === 0 ? (
            <div className="empty-state" style={{ padding: '18px 8px' }}>
              尚未添加小米账号。点击右上角「管理小米账号」创建一个隔离槽位并扫码绑定。
            </div>
          ) : (
            <div className="table-wrap">
              <table>
                <thead><tr><th>账号</th><th>端口</th><th>状态</th><th>在线手机</th></tr></thead>
                <tbody>
                  {accounts.slice(0, 5).map((a) => (
                    <tr key={a.id}>
                      <td>{a.label}<div className="stat-sub mono">{a.didShort || a.id}</div></td>
                      <td className="mono">KCP:{a.kcpPort} / SMB:{a.smbPort}</td>
                      <td>
                        <span className={`badge ${a.authenticated ? 'badge-success' : 'badge-warning'}`}>
                          {a.paused ? '已暂停' : a.authenticated ? '已连接' : '待扫码'}
                        </span>
                      </td>
                      <td>{a.peers.length > 0 ? a.peers.map((p) => p.marketName || p.name).join(', ') : '-'}</td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )}
        </div>
      </div>

      {snapshots.length > 0 && (
        <div className="card" style={{ marginTop: 14 }}>
          <h3 className="card-title"><Clock size={16} />最新备份快照</h3>
          <div className="table-wrap">
            <table>
              <thead><tr><th>设备</th><th>类型</th><th>快照名</th><th>状态</th><th>大小</th><th>文件数</th></tr></thead>
              <tbody>
                {snapshots.slice(0, 6).map((sn) => (
                  <tr key={sn.id}>
                    <td>{sn.deviceName}</td>
                    <td>{sn.kind === 'full' ? '整机备份' : sn.kind === 'app' ? '应用备份' : '相册'}</td>
                    <td className="mono">{sn.name}</td>
                    <td><StatusBadge status={sn.status} /></td>
                    <td>{formatBytes(sn.totalBytes)}</td>
                    <td>{sn.fileCount}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </div>
      )}
    </div>
  );
}

function StatusBadge({ status }: { status: string }) {
  if (status === 'complete' || status === 'passed') return <span className="badge badge-success">已完成</span>;
  if (status === 'descriptor_only' || status === 'warning') return <span className="badge badge-warning">仅描述文件</span>;
  if (status === 'failed') return <span className="badge badge-danger">校验失败</span>;
  return <span className="badge badge-info">备份中</span>;
}

function AccountsPage({
  accounts,
  onRefresh,
  notify,
}: {
  accounts: AccountView[];
  onRefresh: () => Promise<void>;
  notify: (kind: 'ok' | 'err', text: string) => void;
}) {
  const [newLabel, setNewLabel] = useState('');
  const [newDisplay, setNewDisplay] = useState('');
  const [qrAccountId, setQrAccountId] = useState<string | null>(null);
  const [editTarget, setEditTarget] = useState<AccountView | null>(null);
  const [targetIpsText, setTargetIpsText] = useState('');

  const qrAccount = accounts.find((a) => a.id === qrAccountId) || null;

  useEffect(() => {
    if (qrAccount && qrAccount.qr.state === 'confirmed') {
      notify('ok', `账号「${qrAccount.label}」扫码绑定成功，正在签发证书并启动广播`);
      setQrAccountId(null);
    }
  }, [qrAccount, notify]);

  const createAcct = async () => {
    try {
      await apiFetch('/api/v1/accounts', {
        method: 'POST',
        body: JSON.stringify({ label: newLabel, displayName: newDisplay }),
      });
      setNewLabel('');
      setNewDisplay('');
      await onRefresh();
      notify('ok', '已创建新的小米账号隔离槽位');
    } catch (e: unknown) {
      notify('err', e instanceof Error ? e.message : '创建失败');
    }
  };

  return (
    <div>
      <div className="page-header">
        <div>
          <h1 className="page-title">小米账号与多实例隔离</h1>
          <p className="page-desc">每个账号独立持有 DID、ECDSA P-256 证书、/run/hypervault 私有 smbd 实例及备份目录。</p>
        </div>
      </div>

      <div className="card" style={{ marginBottom: 16 }}>
        <h3 className="card-title"><Plus size={16} />新增小米账号槽位</h3>
        <div className="row">
          <input className="input" style={{ maxWidth: 220 }} placeholder="账号备注（如：主号）" value={newLabel} onChange={(e) => setNewLabel(e.target.value)} />
          <input className="input" style={{ maxWidth: 240 }} placeholder="手机端显示名称（可选）" value={newDisplay} onChange={(e) => setNewDisplay(e.target.value)} />
          <button className="btn btn-primary" onClick={createAcct}><Plus size={15} />创建槽位</button>
        </div>
      </div>

      {accounts.length === 0 ? (
        <div className="card empty-state">还没有小米账号槽位，请在上方创建一个。</div>
      ) : (
        <div className="grid-2">
          {accounts.map((a) => (
            <div className="card" key={a.id}>
              <div className="row" style={{ justifyContent: 'space-between', marginBottom: 10 }}>
                <div>
                  <strong style={{ fontSize: 16, color: 'var(--text-bright)' }}>{a.label}</strong>
                  <div className="stat-sub mono">{a.id} · 显示名: {a.displayName}</div>
                </div>
                <span className={`badge ${a.authenticated ? 'badge-success' : 'badge-warning'}`}>
                  {a.paused ? '已暂停' : a.authenticated ? `已登录 ${a.userIdMasked || ''}` : '待扫码登录'}
                </span>
              </div>
              <div className="mono stat-sub" style={{ marginBottom: 10 }}>
                DID: {a.didShort || '生成中'} · 证书: {a.hasCerts ? 'Cert2/Cert3 已签发' : '未签发'}<br />
                端口: KCP {a.kcpPort}/udp · 隔离 SMB {a.smbPort}/tcp<br />
                流量: 上传 {formatBytes(a.smbRxBytes)} ({formatRate(a.smbRxRate)}) · 下载 {formatBytes(a.smbTxBytes)}
              </div>
              <div className="row" style={{ marginTop: 10 }}>
                <button
                  className="btn btn-primary btn-sm"
                  onClick={async () => {
                    try {
                      await apiFetch(`/api/v1/accounts/${a.id}/qr/start`, { method: 'POST' });
                      setQrAccountId(a.id);
                      await onRefresh();
                    } catch (e: unknown) {
                      notify('err', e instanceof Error ? e.message : '启动扫码失败');
                    }
                  }}
                >
                  <QrCode size={14} />{a.authenticated ? '重新扫码' : '扫码登录'}
                </button>
                <button
                  className="btn btn-sm"
                  onClick={() => {
                    setEditTarget(a);
                    setTargetIpsText((a.directedTargets || []).join('\n'));
                  }}
                >
                  定向发现 IP ({a.directedTargets?.length || 0})
                </button>
                <button
                  className="btn btn-sm"
                  onClick={async () => {
                    await apiFetch(`/api/v1/accounts/${a.id}`, {
                      method: 'PATCH',
                      body: JSON.stringify({ paused: !a.paused }),
                    });
                    await onRefresh();
                  }}
                >
                  {a.paused ? <Play size={14} /> : <Pause size={14} />}
                  {a.paused ? '恢复' : '暂停'}
                </button>
                <button
                  className="btn btn-danger btn-sm"
                  onClick={async () => {
                    if (!window.confirm(`确认移除账号槽位「${a.label}」？（将保留磁盘上的历史备份文件）`)) return;
                    await apiFetch(`/api/v1/accounts/${a.id}?deleteData=false`, { method: 'DELETE' });
                    await onRefresh();
                    notify('ok', '账号槽位已移除');
                  }}
                >
                  <Trash2 size={14} />删除
                </button>
              </div>
            </div>
          ))}
        </div>
      )}

      {qrAccount && (
        <div className="modal-backdrop">
          <div className="modal" style={{ maxWidth: 420, textAlign: 'center' }}>
            <div className="row" style={{ justifyContent: 'space-between', marginBottom: 14 }}>
              <h3 className="card-title" style={{ margin: 0 }}>小米账号扫码登录 · {qrAccount.label}</h3>
              <button className="btn btn-sm" onClick={() => setQrAccountId(null)}><X size={14} /></button>
            </div>
            {qrAccount.qr.error ? (
              <div className="alert alert-danger">{qrAccount.qr.error}</div>
            ) : qrAccount.qr.loginUrl ? (
              <div className="qr-box" style={{ margin: '8px auto 14px' }}>
                <QRCodeSVG value={qrAccount.qr.loginUrl} size={200} />
              </div>
            ) : qrAccount.qr.qrUrl ? (
              <div className="qr-box" style={{ margin: '8px auto 14px' }}>
                <img src={qrAccount.qr.qrUrl} alt="小米登录二维码" width={200} height={200} />
              </div>
            ) : (
              <div className="empty-state">正在向 Xiaomi Passport 请求二维码...</div>
            )}
            <div className="stat-sub">
              状态：{qrAccount.qr.state === 'scanned' ? '已扫码，请在手机上确认授权' : qrAccount.qr.state === 'waiting' ? '请使用米家 App 或小米手机扫码授权' : qrAccount.qr.state}
            </div>
            <div className="row" style={{ justifyContent: 'center', marginTop: 16 }}>
              <button
                className="btn"
                onClick={async () => {
                  await apiFetch(`/api/v1/accounts/${qrAccount.id}/qr/cancel`, { method: 'POST' });
                  setQrAccountId(null);
                }}
              >
                取消
              </button>
            </div>
          </div>
        </div>
      )}

      {editTarget && (
        <div className="modal-backdrop">
          <div className="modal" style={{ maxWidth: 480 }}>
            <div className="row" style={{ justifyContent: 'space-between', marginBottom: 12 }}>
              <h3 className="card-title" style={{ margin: 0 }}>定向单播发现 IP · {editTarget.label}</h3>
              <button className="btn btn-sm" onClick={() => setEditTarget(null)}><X size={14} /></button>
            </div>
            <p className="stat-sub">跨 VLAN 或路由器阻断 mDNS 组播时，填入手机 IPv4 地址（每行一个，最多 32 个）：</p>
            <textarea
              className="textarea mono"
              rows={5}
              value={targetIpsText}
              onChange={(e) => setTargetIpsText(e.target.value)}
              placeholder={'192.168.8.184\n192.168.8.185'}
            />
            <div className="row" style={{ justifyContent: 'flex-end', marginTop: 12 }}>
              <button className="btn" onClick={() => setEditTarget(null)}>取消</button>
              <button
                className="btn btn-primary"
                onClick={async () => {
                  const targets = targetIpsText.split(/[\s,;]+/).filter(Boolean);
                  await apiFetch(`/api/v1/accounts/${editTarget.id}`, {
                    method: 'PATCH',
                    body: JSON.stringify({ directedTargets: targets }),
                  });
                  setEditTarget(null);
                  await onRefresh();
                  notify('ok', '已更新定向发现 IP');
                }}
              >
                保存
              </button>
            </div>
          </div>
        </div>
      )}
    </div>
  );
}

function BackupsPage({
  accounts,
  snapshots,
  fuseAvailable,
  fuseReason,
  onRefresh,
  notify,
}: {
  accounts: AccountView[];
  snapshots: Snapshot[];
  fuseAvailable: boolean;
  fuseReason: string;
  onRefresh: () => Promise<void>;
  notify: (kind: 'ok' | 'err', text: string) => void;
}) {
  const [filterAcct, setFilterAcct] = useState('');
  const [verifyReport, setVerifyReport] = useState<VerifyReport | null>(null);
  const [browseCtx, setBrowseCtx] = useState<{ accountId: string; rootRel: string; currentRel: string; title: string } | null>(null);
  const [files, setFiles] = useState<FileEntry[]>([]);
  const [restoreTarget, setRestoreTarget] = useState<Snapshot | null>(null);
  const [targetDevId, setTargetDevId] = useState('');

  const filtered = snapshots.filter((s) => !filterAcct || s.accountId === filterAcct);

  const openBrowser = async (accountId: string, rootRel: string, currentRel: string, title: string) => {
    try {
      const data = await apiFetch<{ entries: FileEntry[] }>(
        `/api/v1/backups/files?accountId=${encodeURIComponent(accountId)}&path=${encodeURIComponent(currentRel)}`
      );
      setBrowseCtx({ accountId, rootRel, currentRel, title });
      setFiles(data.entries || []);
    } catch (e: unknown) {
      notify('err', e instanceof Error ? e.message : '读取目录失败');
    }
  };

  return (
    <div>
      <div className="page-header">
        <div>
          <h1 className="page-title">整机与相册备份</h1>
          <p className="page-desc">原生支持 descript.xml/end 解析、.000/.001 分片直验（无需合并占用双倍空间）与流式 ZIP 下载。</p>
        </div>
        <div className="row">
          <select className="select" style={{ width: 200 }} value={filterAcct} onChange={(e) => setFilterAcct(e.target.value)}>
            <option value="">全部小米账号</option>
            {accounts.map((a) => <option key={a.id} value={a.id}>{a.label}</option>)}
          </select>
          <button className="btn" onClick={() => void onRefresh()}><RefreshCw size={14} />刷新</button>
        </div>
      </div>

      <div className="card">
        {filtered.length === 0 ? (
          <div className="empty-state">暂无备份快照。手机连接「智能存储」完成备份后将自动显示在此处。</div>
        ) : (
          <div className="table-wrap">
            <table>
              <thead>
                <tr><th>设备</th><th>类型</th><th>快照</th><th>状态</th><th>大小 / 文件</th><th>操作</th></tr>
              </thead>
              <tbody>
                {filtered.map((sn) => {
                  const rel = relSnapshotPath(sn);
                  return (
                    <tr key={sn.id}>
                      <td>{sn.deviceName}<div className="stat-sub mono">{sn.deviceId}</div></td>
                      <td>{sn.kind === 'full' ? '整机' : sn.kind === 'app' ? '应用' : '相册'}</td>
                      <td className="mono">{sn.name}</td>
                      <td>
                        <StatusBadge status={sn.status} />
                        <div className="stat-sub">{sn.hasDescriptor ? 'XML ✓ ' : ''}{sn.hasEndMarker ? 'END ✓' : ''}</div>
                      </td>
                      <td>{formatBytes(sn.totalBytes)}<div className="stat-sub">{sn.fileCount} 文件</div></td>
                      <td>
                        <div className="row">
                          <button
                            className="btn btn-sm"
                            onClick={async () => {
                              try {
                                const rep = await apiFetch<VerifyReport>('/api/v1/backups/verify', {
                                  method: 'POST',
                                  body: JSON.stringify({ accountId: sn.accountId, path: rel, checkMd5: false }),
                                });
                                setVerifyReport(rep);
                              } catch (e: unknown) {
                                notify('err', e instanceof Error ? e.message : '校验失败');
                              }
                            }}
                          >
                            <CheckCircle2 size={13} />分片校验
                          </button>
                          <button className="btn btn-sm" onClick={() => void openBrowser(sn.accountId, rel, rel, `${sn.deviceName} / ${sn.name}`)}>
                            <FolderOpen size={13} />浏览
                          </button>
                          <a
                            className="btn btn-sm"
                            href={`/api/v1/backups/zip?accountId=${encodeURIComponent(sn.accountId)}&path=${encodeURIComponent(rel)}`}
                          >
                            <Download size={13} />ZIP
                          </a>
                          <button
                            className="btn btn-sm"
                            disabled={!fuseAvailable}
                            title={fuseAvailable ? '挂载只读跨设备还原视图' : fuseReason}
                            onClick={() => {
                              setRestoreTarget(sn);
                              setTargetDevId('');
                            }}
                          >
                            <RotateCcw size={13} />跨设备还原
                          </button>
                          <button
                            className="btn btn-danger btn-sm"
                            onClick={async () => {
                              if (!window.confirm(`将快照「${sn.name}」移入回收站？`)) return;
                              try {
                                await apiFetch('/api/v1/backups/trash', {
                                  method: 'POST',
                                  body: JSON.stringify({
                                    accountId: sn.accountId,
                                    path: rel,
                                    deviceName: sn.deviceName,
                                    snapshotName: sn.name,
                                  }),
                                });
                                await onRefresh();
                                notify('ok', '已移入回收站');
                              } catch (e: unknown) {
                                notify('err', e instanceof Error ? e.message : '移动失败');
                              }
                            }}
                          >
                            <Trash2 size={13} />
                          </button>
                        </div>
                      </td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          </div>
        )}
      </div>

      {verifyReport && (
        <div className="modal-backdrop">
          <div className="modal">
            <div className="row" style={{ justifyContent: 'space-between', marginBottom: 12 }}>
              <h3 className="card-title" style={{ margin: 0 }}>原生分片校验报告 · {verifyReport.passedItems}/{verifyReport.totalItems} 通过</h3>
              <button className="btn btn-sm" onClick={() => setVerifyReport(null)}><X size={14} /></button>
            </div>
            <div className="table-wrap">
              <table>
                <thead><tr><th>应用 / 文件</th><th>模式</th><th>分片数</th><th>大小</th><th>结果</th></tr></thead>
                <tbody>
                  {verifyReport.items.map((it) => (
                    <tr key={it.fileName}>
                      <td>{it.displayName}<div className="stat-sub mono">{it.fileName}</div></td>
                      <td>{it.mode === 'chunked' ? '分片 (.000+)' : it.mode === 'single' ? '单文件' : '缺失'}</td>
                      <td>{it.chunkCount}</td>
                      <td>{formatBytes(it.actualBytes)}</td>
                      <td>
                        <span className={`badge ${it.ok ? 'badge-success' : 'badge-danger'}`}>
                          {it.ok ? '通过' : it.error || '失败'}
                        </span>
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          </div>
        </div>
      )}

      {browseCtx && (
        <div className="modal-backdrop">
          <div className="modal">
            <div className="row" style={{ justifyContent: 'space-between', marginBottom: 10 }}>
              <h3 className="card-title" style={{ margin: 0 }}><FolderOpen size={16} />{browseCtx.title}</h3>
              <button className="btn btn-sm" onClick={() => setBrowseCtx(null)}><X size={14} /></button>
            </div>
            <div className="row" style={{ justifyContent: 'space-between', marginBottom: 10 }}>
              <span className="mono stat-sub">{browseCtx.currentRel}</span>
              {browseCtx.currentRel !== browseCtx.rootRel && (
                <button
                  className="btn btn-sm"
                  onClick={() => {
                    const parent = browseCtx.currentRel.split('/').slice(0, -1).join('/');
                    void openBrowser(browseCtx.accountId, browseCtx.rootRel, parent || browseCtx.rootRel, browseCtx.title);
                  }}
                >
                  返回上级
                </button>
              )}
            </div>
            <div className="table-wrap">
              <table>
                <thead><tr><th>名称</th><th>大小</th><th>修改时间</th><th>下载</th></tr></thead>
                <tbody>
                  {files.map((f) => (
                    <tr key={f.relPath}>
                      <td>
                        {f.isDir ? (
                          <button className="btn btn-sm" onClick={() => void openBrowser(browseCtx.accountId, browseCtx.rootRel, f.relPath, browseCtx.title)}>
                            📁 {f.name}
                          </button>
                        ) : (
                          <span className="mono">{f.name}</span>
                        )}
                      </td>
                      <td>{f.isDir ? '-' : formatBytes(f.size)}</td>
                      <td className="stat-sub">{f.modTime.slice(0, 19).replace('T', ' ')}</td>
                      <td>
                        {f.isDir ? (
                          <a className="btn btn-sm" href={`/api/v1/backups/zip?accountId=${encodeURIComponent(browseCtx.accountId)}&path=${encodeURIComponent(f.relPath)}`}>ZIP</a>
                        ) : (
                          <a className="btn btn-sm" href={`/api/v1/backups/download?accountId=${encodeURIComponent(browseCtx.accountId)}&path=${encodeURIComponent(f.relPath)}`}>下载</a>
                        )}
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          </div>
        </div>
      )}

      {restoreTarget && (
        <div className="modal-backdrop">
          <div className="modal" style={{ maxWidth: 460 }}>
            <div className="row" style={{ justifyContent: 'space-between', marginBottom: 12 }}>
              <h3 className="card-title" style={{ margin: 0 }}>挂载只读跨设备还原</h3>
              <button className="btn btn-sm" onClick={() => setRestoreTarget(null)}><X size={14} /></button>
            </div>
            <p className="stat-sub">源快照：{restoreTarget.deviceName} / {restoreTarget.name}</p>
            <div className="field">
              <label>目标新手机 Device ID（12 位十六进制）</label>
              <input className="input mono" value={targetDevId} onChange={(e) => setTargetDevId(e.target.value)} placeholder="如 54efc73974a2" />
            </div>
            <div className="row" style={{ justifyContent: 'flex-end' }}>
              <button className="btn" onClick={() => setRestoreTarget(null)}>取消</button>
              <button
                className="btn btn-primary"
                onClick={async () => {
                  try {
                    await apiFetch('/api/v1/restore', {
                      method: 'POST',
                      body: JSON.stringify({
                        accountId: restoreTarget.accountId,
                        sourcePath: relSnapshotPath(restoreTarget),
                        sourceDeviceId: restoreTarget.deviceId,
                        targetDeviceId: targetDevId.trim(),
                        snapshotName: restoreTarget.name,
                      }),
                    });
                    setRestoreTarget(null);
                    notify('ok', '只读 FUSE 跨设备还原视图已就绪');
                  } catch (e: unknown) {
                    notify('err', e instanceof Error ? e.message : '挂载失败');
                  }
                }}
              >
                挂载还原视图
              </button>
            </div>
          </div>
        </div>
      )}
    </div>
  );
}

function TrashPage({ onRefreshCore, notify }: { onRefreshCore: () => Promise<void>; notify: (k: 'ok' | 'err', t: string) => void }) {
  const [items, setItems] = useState<TrashItem[]>([]);
  const load = useCallback(async () => {
    const res = await apiFetch<{ items: TrashItem[] }>('/api/v1/trash');
    setItems(res.items || []);
  }, []);
  useEffect(() => {
    void load();
  }, [load]);

  return (
    <div>
      <div className="page-header">
        <div>
          <h1 className="page-title">回收站</h1>
          <p className="page-desc">已软删除的备份快照可一键还原或彻底清除。</p>
        </div>
        <button
          className="btn btn-danger"
          disabled={items.length === 0}
          onClick={async () => {
            if (!window.confirm('确认彻底清空回收站？此操作不可逆。')) return;
            await apiFetch('/api/v1/trash/empty', { method: 'POST' });
            await load();
            await onRefreshCore();
            notify('ok', '回收站已清空');
          }}
        >
          <Trash2 size={14} />清空回收站
        </button>
      </div>
      <div className="card">
        {items.length === 0 ? (
          <div className="empty-state">回收站为空。</div>
        ) : (
          <div className="table-wrap">
            <table>
              <thead><tr><th>设备</th><th>快照</th><th>大小</th><th>删除时间</th><th>操作</th></tr></thead>
              <tbody>
                {items.map((it) => (
                  <tr key={it.id}>
                    <td>{it.deviceName}</td>
                    <td className="mono">{it.snapshotName}</td>
                    <td>{formatBytes(it.sizeBytes)}</td>
                    <td className="stat-sub">{it.deletedAt.slice(0, 19).replace('T', ' ')}</td>
                    <td>
                      <div className="row">
                        <button
                          className="btn btn-sm"
                          onClick={async () => {
                            await apiFetch('/api/v1/trash/restore', {
                              method: 'POST',
                              body: JSON.stringify({ accountId: it.accountId, trashId: it.id }),
                            });
                            await load();
                            await onRefreshCore();
                            notify('ok', '快照已还原');
                          }}
                        >
                          <RotateCcw size={13} />还原
                        </button>
                        <button
                          className="btn btn-danger btn-sm"
                          onClick={async () => {
                            if (!window.confirm('永久删除该快照？')) return;
                            await apiFetch(`/api/v1/trash/item?accountId=${encodeURIComponent(it.accountId)}&trashId=${encodeURIComponent(it.id)}`, { method: 'DELETE' });
                            await load();
                          }}
                        >
                          彻底删除
                        </button>
                      </div>
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
      </div>
    </div>
  );
}

function RetentionPage({ onRefreshCore, notify }: { onRefreshCore: () => Promise<void>; notify: (k: 'ok' | 'err', t: string) => void }) {
  const [policy, setPolicy] = useState<RetentionPolicy>({
    enabled: false,
    scheduleTime: '03:30',
    keepCount: 7,
    maxAgeDays: 0,
    moveToTrash: true,
  });
  const [preview, setPreview] = useState<{ freedBytes: number; candidates: { deviceName: string; snapshotName: string; sizeBytes: number; reason: string }[] } | null>(null);

  useEffect(() => {
    void apiFetch<{ policy: RetentionPolicy }>('/api/v1/retention').then((d) => setPolicy(d.policy));
  }, []);

  return (
    <div>
      <div className="page-header">
        <div>
          <h1 className="page-title">定时保留清理策略</h1>
          <p className="page-desc">永远跳过「备份中」及「正在跨设备还原」的快照，建议开启移入回收站缓冲。</p>
        </div>
      </div>
      <div className="card" style={{ maxWidth: 640 }}>
        <div className="field row">
          <input type="checkbox" id="ret-en" checked={policy.enabled} onChange={(e) => setPolicy({ ...policy, enabled: e.target.checked })} />
          <label htmlFor="ret-en" style={{ margin: 0 }}>启用每日定时清理</label>
        </div>
        <div className="grid-2">
          <div className="field">
            <label>执行时间 (HH:MM)</label>
            <input className="input mono" value={policy.scheduleTime} onChange={(e) => setPolicy({ ...policy, scheduleTime: e.target.value })} />
          </div>
          <div className="field">
            <label>每台设备保留最新份数 (0=不限)</label>
            <input className="input" type="number" min={0} value={policy.keepCount} onChange={(e) => setPolicy({ ...policy, keepCount: Number(e.target.value) })} />
          </div>
          <div className="field">
            <label>最大保留天数 (0=不限)</label>
            <input className="input" type="number" min={0} value={policy.maxAgeDays} onChange={(e) => setPolicy({ ...policy, maxAgeDays: Number(e.target.value) })} />
          </div>
        </div>
        <div className="field row">
          <input type="checkbox" id="ret-trash" checked={policy.moveToTrash} onChange={(e) => setPolicy({ ...policy, moveToTrash: e.target.checked })} />
          <label htmlFor="ret-trash" style={{ margin: 0 }}>优先移入回收站而非直接永久删除</label>
        </div>
        <div className="row" style={{ marginTop: 14 }}>
          <button
            className="btn btn-primary"
            onClick={async () => {
              await apiFetch('/api/v1/retention', { method: 'PUT', body: JSON.stringify(policy) });
              notify('ok', '保留策略已保存');
            }}
          >
            保存策略
          </button>
          <button
            className="btn"
            onClick={async () => {
              const res = await apiFetch<typeof preview>('/api/v1/retention/run', { method: 'POST', body: JSON.stringify({ dryRun: true }) });
              setPreview(res);
            }}
          >
            预览待清理项
          </button>
          <button
            className="btn btn-danger"
            onClick={async () => {
              if (!window.confirm('确认立即执行保留清理？')) return;
              const res = await apiFetch<typeof preview>('/api/v1/retention/run', { method: 'POST', body: JSON.stringify({ dryRun: false }) });
              setPreview(res);
              await onRefreshCore();
              notify('ok', '保留清理已执行');
            }}
          >
            立即执行
          </button>
        </div>
        {preview && (
          <div style={{ marginTop: 16 }}>
            <div className="stat-sub">匹配 {preview.candidates.length} 个快照，预计释放 {formatBytes(preview.freedBytes)}</div>
            {preview.candidates.map((c, idx) => (
              <div key={idx} className="mono stat-sub">· {c.deviceName} / {c.snapshotName} ({formatBytes(c.sizeBytes)}) [{c.reason}]</div>
            ))}
          </div>
        )}
      </div>
    </div>
  );
}

function DiagnosticsPage({ accounts }: { accounts: AccountView[] }) {
  const [logs, setLogs] = useState<LogEntry[]>([]);
  const [level, setLevel] = useState('all');
  const [acct, setAcct] = useState('');
  const [search, setSearch] = useState('');
  const [paused, setPaused] = useState(false);
  const pausedRef = useRef(paused);
  const boxRef = useRef<HTMLDivElement>(null);
  pausedRef.current = paused;

  useEffect(() => {
    const es = new EventSource('/api/v1/diagnostics/stream', { withCredentials: true });
    es.onmessage = (evt) => {
      if (pausedRef.current) return;
      try {
        const entry: LogEntry = JSON.parse(evt.data);
        setLogs((prev) => {
          const next = [...prev, entry];
          return next.length > 500 ? next.slice(next.length - 500) : next;
        });
      } catch {
        // ignore keepalive / malformed chunk
      }
    };
    return () => es.close();
  }, []);

  useEffect(() => {
    if (!paused && boxRef.current) {
      boxRef.current.scrollTop = boxRef.current.scrollHeight;
    }
  }, [logs, paused]);

  const filtered = logs.filter((l) => {
    if (level !== 'all' && l.level !== level) return false;
    if (acct && l.accountId !== acct) return false;
    if (search && !`${l.source} ${l.message} ${JSON.stringify(l.data || {})}`.toLowerCase().includes(search.toLowerCase())) return false;
    return true;
  });

  return (
    <div>
      <div className="page-header">
        <div>
          <h1 className="page-title">实时 SSE 诊断日志</h1>
          <p className="page-desc">实时推送协议引擎、mDNS 发现、AccountPair 认证、SMB 隔离与 FUSE 事件（敏感凭据自动脱敏）。</p>
        </div>
        <div className="row">
          <button className="btn btn-sm" onClick={() => setPaused((p) => !p)}>
            {paused ? <Play size={14} /> : <Pause size={14} />}{paused ? '继续' : '暂停'}
          </button>
          <button className="btn btn-sm" onClick={() => setLogs([])}>清屏</button>
          <a className="btn btn-primary btn-sm" href="/api/v1/diagnostics/export"><Download size={14} />导出 JSONL</a>
        </div>
      </div>
      <div className="row" style={{ marginBottom: 12 }}>
        <select className="select" style={{ width: 130 }} value={level} onChange={(e) => setLevel(e.target.value)}>
          <option value="all">全部级别</option>
          <option value="info">INFO</option>
          <option value="warn">WARN</option>
          <option value="error">ERROR</option>
        </select>
        <select className="select" style={{ width: 180 }} value={acct} onChange={(e) => setAcct(e.target.value)}>
          <option value="">全部账号</option>
          {accounts.map((a) => <option key={a.id} value={a.id}>{a.label}</option>)}
        </select>
        <input className="input" style={{ maxWidth: 260 }} placeholder="搜索关键词..." value={search} onChange={(e) => setSearch(e.target.value)} />
      </div>
      <div className="log-console" ref={boxRef}>
        {filtered.map((l) => (
          <div key={`${l.seq}-${l.ts}`} className={`log-line log-${l.level}`}>
            [{l.ts.slice(11, 19)}] [{l.level.toUpperCase()}] [{l.source}{l.accountId ? `:${l.accountId}` : ''}] {l.message}{' '}
            {l.data ? JSON.stringify(l.data) : ''}
          </div>
        ))}
        {filtered.length === 0 && <div style={{ opacity: 0.6 }}>等待事件流推送...</div>}
      </div>
    </div>
  );
}

function SettingsPage({
  theme,
  setTheme,
  notify,
}: {
  theme: 'dark' | 'light';
  setTheme: (t: 'dark' | 'light') => void;
  notify: (k: 'ok' | 'err', t: string) => void;
}) {
  const [displayName, setDisplayName] = useState('HyperVault NAS');
  const [cidrs, setCidrs] = useState('');
  const [webUser, setWebUser] = useState('admin');
  const [password, setPassword] = useState('');
  const [authReq, setAuthReq] = useState(false);
  const [paths, setPaths] = useState<{ dataDir: string; backupDir: string; runDir: string }>({
    dataDir: '/data',
    backupDir: '/backups',
    runDir: '/run/hypervault',
  });

  useEffect(() => {
    void apiFetch<{
      displayName: string;
      allowCidrs: string[];
      webUser: string;
      authRequired: boolean;
      dataDir: string;
      backupDir: string;
      runDir: string;
    }>('/api/v1/settings').then((s) => {
      setDisplayName(s.displayName);
      setCidrs((s.allowCidrs || []).join('\n'));
      setWebUser(s.webUser || 'admin');
      setAuthReq(s.authRequired);
      setPaths({ dataDir: s.dataDir, backupDir: s.backupDir, runDir: s.runDir });
    });
  }, []);

  return (
    <div>
      <div className="page-header">
        <div>
          <h1 className="page-title">系统设置</h1>
          <p className="page-desc">配置广播名称、内网 CIDR 白名单、Web 登录鉴权与界面主题。</p>
        </div>
      </div>

      <div className="grid-2">
        <div className="card">
          <h3 className="card-title"><SettingsIcon size={16} />基本与访问控制</h3>
          <div className="field">
            <label>默认 NAS 广播名称</label>
            <input className="input" value={displayName} onChange={(e) => setDisplayName(e.target.value)} />
          </div>
          <div className="field">
            <label>允许访问 Web UI 的内网 CIDR（每行一个）</label>
            <textarea className="textarea mono" rows={4} value={cidrs} onChange={(e) => setCidrs(e.target.value)} />
          </div>
          <div className="field">
            <label>界面主题</label>
            <div className="row">
              <button className={`btn btn-sm ${theme === 'dark' ? 'btn-primary' : ''}`} onClick={() => setTheme('dark')}><Moon size={13} />深色主题</button>
              <button className={`btn btn-sm ${theme === 'light' ? 'btn-primary' : ''}`} onClick={() => setTheme('light')}><Sun size={13} />浅色主题</button>
            </div>
          </div>
          <button
            className="btn btn-primary"
            onClick={async () => {
              await apiFetch('/api/v1/settings', {
                method: 'PUT',
                body: JSON.stringify({ displayName, allowCidrs: cidrs.split(/\s+/).filter(Boolean) }),
              });
              notify('ok', '系统设置已保存');
            }}
          >
            保存设置
          </button>
        </div>

        <div className="card">
          <h3 className="card-title"><Lock size={16} />内置登录鉴权 & 目录隔离</h3>
          <div className="field row">
            <input type="checkbox" id="auth-req" checked={authReq} onChange={(e) => setAuthReq(e.target.checked)} />
            <label htmlFor="auth-req" style={{ margin: 0 }}>启用 Web 登录密码保护</label>
          </div>
          <div className="field">
            <label>管理员用户名</label>
            <input className="input" value={webUser} onChange={(e) => setWebUser(e.target.value)} />
          </div>
          <div className="field">
            <label>新密码（至少 6 位）</label>
            <input className="input" type="password" value={password} onChange={(e) => setPassword(e.target.value)} placeholder="留空表示关闭时无需填写" />
          </div>
          <button
            className="btn btn-primary"
            onClick={async () => {
              try {
                await apiFetch('/api/v1/settings/password', {
                  method: 'POST',
                  body: JSON.stringify({ username: webUser, password, authRequired: authReq }),
                });
                setPassword('');
                notify('ok', authReq ? '已启用登录鉴权' : '已关闭登录鉴权');
              } catch (e: unknown) {
                notify('err', e instanceof Error ? e.message : '更新失败');
              }
            }}
          >
            更新鉴权配置
          </button>
          <div className="stat-sub mono" style={{ marginTop: 18 }}>
            DATA_DIR: {paths.dataDir}<br />
            BACKUP_DIR: {paths.backupDir}<br />
            RUN_DIR (ACL-免疫): {paths.runDir}
          </div>
        </div>
      </div>
    </div>
  );
}
