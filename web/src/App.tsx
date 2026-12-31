import { useCallback, useEffect, useRef, useState } from 'react';
import {
  Activity,
  Clock,
  FolderOpen,
  HardDrive,
  LayoutDashboard,
  LogOut,
  Menu,
  Moon,
  RefreshCw,
  Search,
  Settings as SettingsIcon,
  Sun,
  Trash2,
  Users,
  X,
} from 'lucide-react';
import {
  AccountView,
  ApiError,
  apiFetch,
  formatRate,
  Overview,
  Page,
  RestoreTask,
  Snapshot,
  ThemePref,
} from './api';
import logoSvg from './assets/logo.svg';
import { QuickCommandPalette } from './components/QuickCommandPalette';
import { RateSample } from './components/Sparkline';
import { ToastAction, ToastMessage, ToastStack } from './components/Toast';
import { AccountsPage } from './pages/AccountsPage';
import { BackupsPage } from './pages/BackupsPage';
import { DiagnosticsPage } from './pages/DiagnosticsPage';
import { DrivePage } from './pages/DrivePage';
import { LoginPage } from './pages/LoginPage';
import { OverviewPage } from './pages/OverviewPage';
import { RetentionPage } from './pages/RetentionPage';
import { SettingsPage } from './pages/SettingsPage';
import { TrashPage } from './pages/TrashPage';

const PAGE_TITLES: Record<Page, string> = {
  overview: '概览',
  accounts: '小米账号',
  drive: '文件空间',
  backups: '备份快照',
  trash: '回收站',
  retention: '自动清理',
  diagnostics: '运行诊断',
  settings: '系统设置',
};

function resolveTheme(pref: ThemePref): 'light' | 'dark' {
  if (pref === 'light' || pref === 'dark') return pref;
  if (typeof window !== 'undefined' && window.matchMedia?.('(prefers-color-scheme: dark)').matches) {
    return 'dark';
  }
  return 'light';
}

export function App() {
  const [themePref, setThemePref] = useState<ThemePref>(() => {
    const saved = localStorage.getItem('hv-theme');
    return saved === 'light' || saved === 'dark' || saved === 'system' ? saved : 'system';
  });
  const [resolvedTheme, setResolvedTheme] = useState<'light' | 'dark'>(() => resolveTheme(themePref));

  const [authState, setAuthState] = useState<{ checked: boolean; required: boolean; authed: boolean; error: string }>({
    checked: false,
    required: false,
    authed: false,
    error: '',
  });
  const refreshInFlightRef = useRef(false);
  const [page, setPage] = useState<Page>('overview');
  const [mobileMenuOpen, setMobileMenuOpen] = useState(false);
  const [paletteOpen, setPaletteOpen] = useState(false);
  const [refreshing, setRefreshing] = useState(false);

  const [overview, setOverview] = useState<Overview | null>(null);
  const [accounts, setAccounts] = useState<AccountView[]>([]);
  const [snapshots, setSnapshots] = useState<Snapshot[]>([]);
  const [restores, setRestores] = useState<RestoreTask[]>([]);
  const [rateHistory, setRateHistory] = useState<RateSample[]>([]);
  const [selectedSnapshot, setSelectedSnapshot] = useState<Snapshot | null>(null);
  const [backupAcctFilter, setBackupAcctFilter] = useState('');
  const [driveAccountId, setDriveAccountId] = useState('');
  const [autoQRId, setAutoQRId] = useState<string | null>(null);

  const [toasts, setToasts] = useState<ToastMessage[]>([]);
  const toastSeq = useRef(1);

  const notify = useCallback((kind: 'ok' | 'err' | 'info', text: string, action?: ToastAction) => {
    const id = toastSeq.current++;
    setToasts((prev) => [...prev.slice(-2), { id, kind, text, action }]);
    setTimeout(() => {
      setToasts((prev) => prev.filter((t) => t.id !== id));
    }, action ? 5800 : 3400);
  }, []);

  useEffect(() => {
    localStorage.setItem('hv-theme', themePref);
    const apply = () => {
      const next = resolveTheme(themePref);
      setResolvedTheme(next);
      document.documentElement.setAttribute('data-theme', next);
    };
    apply();
    if (themePref === 'system' && window.matchMedia) {
      const mq = window.matchMedia('(prefers-color-scheme: dark)');
      mq.addEventListener('change', apply);
      return () => mq.removeEventListener('change', apply);
    }
  }, [themePref]);

  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === 'k') {
        e.preventDefault();
        setPaletteOpen((v) => !v);
      }
    };
    window.addEventListener('keydown', onKey);
    return () => window.removeEventListener('keydown', onKey);
  }, []);

  const checkAuth = useCallback(async () => {
    try {
      const st = await apiFetch<{ authRequired: boolean; authenticated: boolean }>('/api/v1/auth/status');
      setAuthState({ checked: true, required: st.authRequired, authed: st.authenticated, error: '' });
    } catch (e: unknown) {
      const msg = e instanceof Error ? e.message : '无法连接到 HyperVault 服务';
      setAuthState({ checked: true, required: false, authed: false, error: msg });
    }
  }, []);

  const refreshCore = useCallback(async () => {
    if (refreshInFlightRef.current) return;
    refreshInFlightRef.current = true;
    try {
      const [ov, ac, bk, rs] = await Promise.all([
        apiFetch<Overview>('/api/v1/overview'),
        apiFetch<{ accounts: AccountView[] }>('/api/v1/accounts'),
        apiFetch<{ snapshots: Snapshot[] }>('/api/v1/backups'),
        apiFetch<{ tasks: RestoreTask[] }>('/api/v1/restore'),
      ]);
      setOverview(ov);
      setAccounts(ac.accounts || []);
      setSnapshots(bk.snapshots || []);
      setRestores(rs.tasks || []);
      setRateHistory((prev) => [...prev.slice(-59), { rx: ov.smbRxRate || 0, tx: ov.smbTxRate || 0 }]);
    } catch (e: unknown) {
      if (e instanceof ApiError && e.status === 401) {
        void checkAuth();
      }
      throw e;
    } finally {
      refreshInFlightRef.current = false;
    }
  }, [checkAuth]);

  useEffect(() => {
    void checkAuth();
  }, [checkAuth]);

  useEffect(() => {
    if (!authState.checked || !authState.authed) return;
    void refreshCore().catch(() => {});
    const timer = setInterval(() => {
      void refreshCore().catch(() => {});
    }, 3000);
    return () => clearInterval(timer);
  }, [authState.checked, authState.authed, refreshCore]);

  const navigate = (p: Page) => {
    if (p !== 'backups') {
      setBackupAcctFilter('');
    }
    if (p !== 'drive') {
      setDriveAccountId('');
    }
    setPage(p);
    setMobileMenuOpen(false);
  };

  const quickCreateAndQR = async () => {
    try {
      const acct = await apiFetch<AccountView>('/api/v1/accounts', {
        method: 'POST',
        body: JSON.stringify({}),
      });
      await apiFetch(`/api/v1/accounts/${acct.id}/qr/start`, { method: 'POST' });
      await refreshCore();
      setAutoQRId(acct.id);
      navigate('accounts');
    } catch (e: unknown) {
      notify('err', e instanceof Error ? e.message : '创建账号失败');
    }
  };

  if (!authState.checked) {
    return (
      <div className="login-wrap">
        <div className="stat-sub">正在连接 HyperVault...</div>
      </div>
    );
  }
  if (authState.error) {
    return (
      <div className="login-wrap">
        <div className="card login-card" style={{ textAlign: 'center' }}>
          <div style={{ fontSize: 16, fontWeight: 700, marginBottom: 8 }}>无法访问 HyperVault</div>
          <div className="stat-sub" style={{ marginBottom: 16 }}>{authState.error}</div>
          <button className="btn btn-primary" onClick={() => void checkAuth()}>
            重新连接
          </button>
        </div>
      </div>
    );
  }
  if (!authState.authed) {
    return (
      <LoginPage
        onSuccess={() => {
          void checkAuth();
        }}
      />
    );
  }

  const activeTransfer = (overview?.smbRxRate || 0) > 0 || (overview?.smbTxRate || 0) > 0;

  return (
    <div className="app-shell">
      <div className={`sidebar-backdrop ${mobileMenuOpen ? 'open' : ''}`} onClick={() => setMobileMenuOpen(false)} />

      <aside className={`sidebar ${mobileMenuOpen ? 'open' : ''}`}>
        <div className="brand">
          <img src={logoSvg} alt="HyperVault" className="brand-logo" />
          <div style={{ minWidth: 0 }}>
            <div className="brand-name">HyperVault</div>
            <div className="brand-sub">v{overview?.version || '0.4.0'}</div>
          </div>
          <button
            className="btn btn-ghost btn-icon mobile-menu-btn"
            style={{ marginLeft: 'auto' }}
            onClick={() => setMobileMenuOpen(false)}
            aria-label="关闭菜单"
          >
            <X size={16} />
          </button>
        </div>

        <nav className="nav-group">
          <button className={`nav-btn ${page === 'overview' ? 'active' : ''}`} onClick={() => navigate('overview')}>
            <LayoutDashboard size={16} /> 概览
          </button>
          <button className={`nav-btn ${page === 'accounts' ? 'active' : ''}`} onClick={() => navigate('accounts')}>
            <Users size={16} /> 小米账号
            {accounts.length > 0 && <span className="nav-badge">{accounts.length}</span>}
          </button>
          <button className={`nav-btn ${page === 'drive' ? 'active' : ''}`} onClick={() => navigate('drive')}>
            <FolderOpen size={16} /> 文件空间
          </button>
          <button className={`nav-btn ${page === 'backups' ? 'active' : ''}`} onClick={() => navigate('backups')}>
            <HardDrive size={16} /> 备份快照
            {snapshots.length > 0 && <span className="nav-badge">{snapshots.length}</span>}
          </button>
          <button className={`nav-btn ${page === 'trash' ? 'active' : ''}`} onClick={() => navigate('trash')}>
            <Trash2 size={16} /> 回收站
            {(overview?.trashCount || 0) > 0 && <span className="nav-badge">{overview?.trashCount}</span>}
          </button>
          <button className={`nav-btn ${page === 'retention' ? 'active' : ''}`} onClick={() => navigate('retention')}>
            <Clock size={16} /> 自动清理
          </button>
          <button className={`nav-btn ${page === 'diagnostics' ? 'active' : ''}`} onClick={() => navigate('diagnostics')}>
            <Activity size={16} /> 运行诊断
          </button>
          <button className={`nav-btn ${page === 'settings' ? 'active' : ''}`} onClick={() => navigate('settings')}>
            <SettingsIcon size={16} /> 系统设置
          </button>
        </nav>

        <div className="sidebar-foot">
          <div className="sidebar-meta">
            <span>在线设备</span>
            <span className="mono">{overview?.onlinePeers ?? 0}</span>
          </div>
          {authState.required && (
            <button
              className="btn btn-sm"
              style={{ width: '100%' }}
              onClick={async () => {
                await apiFetch('/api/v1/auth/logout', { method: 'POST' });
                await checkAuth();
              }}
            >
              <LogOut size={13} /> 退出登录
            </button>
          )}
        </div>
      </aside>

      <div className="workspace">
        <header className="topbar">
          <div className="topbar-left">
            <button className="btn btn-ghost btn-icon mobile-menu-btn" onClick={() => setMobileMenuOpen(true)} aria-label="打开菜单">
              <Menu size={17} />
            </button>
            <button
              className="topbar-search-btn"
              onClick={() => setPaletteOpen(true)}
              title="快速跳转或搜索（Ctrl + K）"
              aria-label="打开快捷指令"
            >
              <Search size={13} />
              <span>跳转 · {PAGE_TITLES[page]}</span>
              <kbd className="kbd-chip">Ctrl K</kbd>
            </button>
          </div>

          <div className="topbar-right">
            <button
              className={`live-pill ${activeTransfer ? 'active' : ''}`}
              onClick={() => navigate('diagnostics')}
              title="查看运行状态与实时日志"
            >
              <span className={`dot ${activeTransfer ? 'pulse' : 'ok-pulse'}`} />
              {activeTransfer
                ? `传输中 · 收 ${formatRate(overview?.smbRxRate || 0)}`
                : overview?.onlinePeers
                  ? `${overview.onlinePeers} 台手机在线`
                  : '待机中'}
            </button>

            <button
              className="btn btn-ghost btn-icon"
              onClick={async () => {
                setRefreshing(true);
                try {
                  await refreshCore();
                  notify('ok', '状态已刷新');
                } catch {
                  notify('err', '刷新失败');
                } finally {
                  setTimeout(() => setRefreshing(false), 350);
                }
              }}
              title="立即刷新状态"
              aria-label="刷新"
            >
              <RefreshCw size={15} className={refreshing ? 'hv-spin' : ''} />
            </button>

            <button
              className="btn btn-ghost btn-icon"
              onClick={() => setThemePref(resolvedTheme === 'dark' ? 'light' : 'dark')}
              title={resolvedTheme === 'dark' ? '切换浅色模式' : '切换深色模式'}
              aria-label="切换主题"
            >
              {resolvedTheme === 'dark' ? <Sun size={15} /> : <Moon size={15} />}
            </button>
          </div>
        </header>

        <main className="main-content">
          {page === 'overview' && (
            <OverviewPage
              overview={overview}
              accounts={accounts}
              snapshots={snapshots}
              rateHistory={rateHistory}
              onNavigate={navigate}
              onFilterBackupsByAccount={(aid) => {
                setBackupAcctFilter(aid);
                setPage('backups');
                setMobileMenuOpen(false);
              }}
              onOpenDrive={(aid) => {
                setDriveAccountId(aid);
                setPage('drive');
                setMobileMenuOpen(false);
              }}
              onSelectSnapshot={(s) => {
                setSelectedSnapshot(s);
                navigate('backups');
              }}
              onQuickCreateAndQR={() => void quickCreateAndQR()}
              notify={notify}
            />
          )}
          {page === 'accounts' && (
            <AccountsPage
              accounts={accounts}
              accountStorage={overview?.accountStorage || []}
              autoQRId={autoQRId}
              onClearAutoQR={() => setAutoQRId(null)}
              onViewBackups={(aid) => {
                setBackupAcctFilter(aid);
                setPage('backups');
                setMobileMenuOpen(false);
              }}
              onOpenDrive={(aid) => {
                setDriveAccountId(aid);
                setPage('drive');
                setMobileMenuOpen(false);
              }}
              onRefresh={refreshCore}
              notify={notify}
            />
          )}
          {page === 'drive' && <DrivePage initialAccountId={driveAccountId} onRefreshCore={refreshCore} onNavigate={navigate} notify={notify} />}
          {page === 'backups' && (
            <BackupsPage
              accounts={accounts}
              snapshots={snapshots}
              restores={restores}
              overview={overview}
              initialAccountFilter={backupAcctFilter}
              selectedSnapshot={selectedSnapshot}
              onSelectSnapshot={setSelectedSnapshot}
              onRefresh={refreshCore}
              notify={notify}
            />
          )}
          {page === 'trash' && <TrashPage onRefreshCore={refreshCore} notify={notify} />}
          {page === 'retention' && <RetentionPage onRefreshCore={refreshCore} notify={notify} />}
          {page === 'diagnostics' && <DiagnosticsPage accounts={accounts} onNavigate={navigate} notify={notify} />}
          {page === 'settings' && (
            <SettingsPage
              themePref={themePref}
              setThemePref={setThemePref}
              onRefreshCore={refreshCore}
              onAuthChanged={checkAuth}
              notify={notify}
            />
          )}
        </main>
      </div>

      <QuickCommandPalette
        open={paletteOpen}
        onClose={() => setPaletteOpen(false)}
        onNavigate={navigate}
        onToggleTheme={() => setThemePref(resolvedTheme === 'dark' ? 'light' : 'dark')}
      />
      <ToastStack items={toasts} onDismiss={(id) => setToasts((prev) => prev.filter((t) => t.id !== id))} />
    </div>
  );
}

export default App;
