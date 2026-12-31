import { Activity, AlertTriangle, ArrowRight, Copy, FolderOpen, HardDrive, Laptop, Lock, Smartphone, Trash2 } from 'lucide-react';
import {
  AccountView,
  copyToClipboard,
  formatBytes,
  formatExactTime,
  formatRate,
  formatRelativeTime,
  Overview,
  Page,
  Snapshot,
} from '../api';
import { ConnectGuide } from '../components/ConnectGuide';
import { RateSample, Sparkline } from '../components/Sparkline';
import { StorageRing } from '../components/StorageRing';

const SEG_COLORS = ['#0D84FF', '#FF6900', '#16B768', '#8B5CF6', '#EC4899'];

export function OverviewPage({
  overview,
  accounts,
  snapshots,
  rateHistory,
  onNavigate,
  onFilterBackupsByAccount,
  onOpenDrive,
  onSelectSnapshot,
  onQuickCreateAndQR,
  notify,
}: {
  overview: Overview | null;
  accounts: AccountView[];
  snapshots: Snapshot[];
  rateHistory: RateSample[];
  onNavigate: (p: Page) => void;
  onFilterBackupsByAccount: (accountId: string) => void;
  onOpenDrive?: (accountId: string) => void;
  onSelectSnapshot: (s: Snapshot) => void;
  onQuickCreateAndQR: () => void;
  notify: (k: 'ok' | 'err' | 'info', t: string) => void;
}) {
  const peers = accounts.flatMap((a) => a.peers.map((p) => ({ ...p, accountId: a.id, accountLabel: a.label })));
  const recent = overview?.recentSnapshots && overview.recentSnapshots.length > 0 ? overview.recentSnapshots : snapshots.slice(0, 5);
  const diskTotal = overview?.diskTotalBytes || 0;
  const diskFree = overview?.diskFreeBytes || 0;

  const hasAccount = accounts.length > 0;
  const hasAuth = accounts.some((a) => a.authenticated);
  const hasSnaps = snapshots.length > 0;

  const onCardKey = (p: Page) => (e: React.KeyboardEvent) => {
    if (e.key === 'Enter' || e.key === ' ') {
      e.preventDefault();
      onNavigate(p);
    }
  };

  return (
    <div className="hv-page">
      <div className="page-header">
        <div>
          <h1 className="page-title">概览</h1>
          <p className="page-desc">
            {overview?.displayName || 'HyperVault NAS'} · <span className="mono">{overview?.hostIp || '—'}</span>
          </p>
        </div>
        <div className="row">
          <button className="btn" onClick={() => onNavigate('drive')}>
            <FolderOpen size={14} /> 文件空间
          </button>
          <button className="btn" onClick={() => onNavigate('diagnostics')}>
            系统自检
          </button>
          <button className="btn btn-primary" onClick={() => onNavigate('accounts')}>
            小米账号
          </button>
        </div>
      </div>

      {overview?.lowSpaceAlert && (
        <div className="banner banner-warn">
          <div className="row">
            <AlertTriangle size={16} />
            <span>
              存储卷剩余空间仅 <strong className="num">{formatBytes(overview.diskFreeBytes)}</strong>，已低于设定的{' '}
              <strong className="num">{overview.lowSpaceWarnGb} GB</strong> 提醒阈值。
            </span>
          </div>
          <button className="btn btn-sm" onClick={() => onNavigate('retention')}>
            前往清理
          </button>
        </div>
      )}

      {(overview?.stalledSnapshots || []).length > 0 && (
        <div className="banner banner-warn">
          <div className="row" style={{ gap: 8 }}>
            <AlertTriangle size={16} />
            <span>
              检测到 <strong>{overview!.stalledSnapshots!.length}</strong> 个进行中备份超过{' '}
              <strong className="num">{overview!.stalledSnapshots![0].ageMinutes}</strong> 分钟无写入流量（如{' '}
              <span className="mono">{overview!.stalledSnapshots![0].name}</span>），可能是手机端互联服务卡死。
            </span>
          </div>
          <button
            className="btn btn-sm"
            onClick={async () => {
              const cmd = 'adb shell am force-stop com.milink.service';
              const ok = await copyToClipboard(cmd);
              notify(ok ? 'ok' : 'err', ok ? '已复制恢复命令' : '复制失败');
            }}
          >
            <Copy size={12} /> 复制恢复命令
          </button>
        </div>
      )}

      {overview && overview.activeRestores > 0 && (
        <div className="banner banner-accent">
          <span>
            当前有 <strong className="num">{overview.activeRestores}</strong> 个只读跨设备还原视图正在运行。
          </span>
          <button className="btn btn-sm" onClick={() => onNavigate('backups')}>
            查看还原任务 <ArrowRight size={13} />
          </button>
        </div>
      )}

      {/* Interactive HyperOS KPI Tiles */}
      <div className="grid-4 hv-stagger" style={{ marginBottom: 16 }}>
        <div className="card hv-card-clickable" onClick={() => onNavigate('accounts')} onKeyDown={onCardKey('accounts')} role="button" tabIndex={0}>
          <div className="stat-label">
            <span>在线手机</span>
            <span className="kpi-icon" style={{ background: 'var(--ok-soft)', color: 'var(--ok)' }}>
              <Smartphone size={15} />
            </span>
          </div>
          <div className="stat-value">{overview?.onlinePeers ?? 0}</div>
          <div className="stat-sub">已绑定 {accounts.filter((a) => a.authenticated).length} / {accounts.length} 个账号</div>
        </div>

        <div className="card hv-card-clickable" onClick={() => onNavigate('backups')} onKeyDown={onCardKey('backups')} role="button" tabIndex={0}>
          <div className="stat-label">
            <span>备份快照</span>
            <span className="kpi-icon" style={{ background: 'var(--accent-soft)', color: 'var(--accent-text)' }}>
              <HardDrive size={15} />
            </span>
          </div>
          <div className="stat-value">{overview?.snapshotCount ?? 0}</div>
          <div className="stat-sub">点击浏览、校验与下载</div>
        </div>

        <div className="card hv-card-clickable" onClick={() => onNavigate('trash')} onKeyDown={onCardKey('trash')} role="button" tabIndex={0}>
          <div className="stat-label">
            <span>回收站</span>
            <span className="kpi-icon" style={{ background: 'var(--mi-orange-soft)', color: 'var(--mi-orange)' }}>
              <Trash2 size={15} />
            </span>
          </div>
          <div className="stat-value">{overview?.trashCount ?? 0}</div>
          <div className="stat-sub">暂存占用 {formatBytes(overview?.trashBytes ?? 0)}</div>
        </div>

        <div className="card hv-card-clickable" onClick={() => onNavigate('diagnostics')} onKeyDown={onCardKey('diagnostics')} role="button" tabIndex={0}>
          <div className="stat-label">
            <span>当前传输</span>
            <span className="kpi-icon" style={{ background: 'rgba(139, 92, 246, 0.13)', color: '#8b5cf6' }}>
              <Activity size={15} />
            </span>
          </div>
          <div className="stat-value">{formatRate(overview?.smbRxRate ?? 0)}</div>
          <div className="stat-sub num">下行还原 {formatRate(overview?.smbTxRate ?? 0)}</div>
        </div>
      </div>

      {/* Sparkline + HyperOS Storage Ring */}
      <div className="grid-2 hv-stagger" style={{ marginBottom: 16 }}>
        <div className="card">
          <h3 className="card-title">实时传输趋势（最近 3 分钟）</h3>
          <Sparkline samples={rateHistory} />
        </div>

        <div className="card">
          <div className="row-between" style={{ marginBottom: 12 }}>
            <h3 className="card-title" style={{ margin: 0 }}>
              <HardDrive size={15} style={{ color: 'var(--accent-text)' }} /> 存储空间
            </h3>
            <span className="stat-sub num">总容量 {diskTotal > 0 ? formatBytes(diskTotal) : '—'}</span>
          </div>

          <StorageRing totalBytes={diskTotal} freeBytes={diskFree} backupBytes={overview?.backupBytes ?? 0} />

          {(overview?.accountStorage || []).length > 0 && (
            <div className="row" style={{ marginTop: 14, gap: 8 }}>
              {(overview?.accountStorage || []).map((as, idx) => (
                <button
                  key={as.accountId}
                  className="btn btn-sm"
                  style={{ borderRadius: 999 }}
                  onClick={() => onFilterBackupsByAccount(as.accountId)}
                  title="查看该账号的备份快照"
                >
                  <span className="dot" style={{ background: SEG_COLORS[idx % SEG_COLORS.length] }} />
                  <span>{as.label}</span>
                  <span className="num" style={{ opacity: 0.7 }}>{formatBytes(as.bytes)}</span>
                </button>
              ))}
            </div>
          )}
        </div>
      </div>

      <ConnectGuide
        hasAccount={hasAccount}
        hasAuthenticated={hasAuth}
        hasSnapshots={hasSnaps}
        hostIp={overview?.hostIp || '127.0.0.1'}
        kcpPortBase={overview?.kcpPortBase || 49521}
        onNavigate={onNavigate}
        onQuickCreateAndQR={onQuickCreateAndQR}
        notify={notify}
      />

      {/* Online Devices + Recent Snapshots */}
      <div className="grid-2 hv-stagger">
        <div className="card">
          <div className="row-between" style={{ marginBottom: 12 }}>
            <h3 className="card-title" style={{ margin: 0 }}>
              <Smartphone size={15} style={{ color: 'var(--accent-text)' }} /> 在线设备
            </h3>
            <span className="stat-sub num">{peers.length} 台</span>
          </div>
          {peers.length === 0 ? (
            <div className="empty-state" style={{ padding: '24px 12px' }}>
              暂无已连接的手机，在手机打开智能存储并靠近同一局域网后会自动出现。
            </div>
          ) : (
            <div style={{ display: 'grid', gap: 8 }}>
              {peers.map((p) => (
                <div
                  key={`${p.accountLabel}-${p.deviceId}`}
                  style={{
                    padding: '11px 14px',
                    borderRadius: 16,
                    background: 'var(--surface-2)',
                  }}
                >
                  <div className="row-between">
                    <div className="row">
                      <span className={`dot ${p.authenticated ? 'ok-pulse' : 'warn'}`} />
                      <strong style={{ fontSize: 13.5 }}>
                        {p.marketName || p.name || p.model || (p.deviceType === 21 ? '小米电脑' : '小米手机')}
                      </strong>
                      {p.deviceType === 21 && (
                        <span className="badge badge-neutral" style={{ gap: 4 }}>
                          <Laptop size={11} /> 电脑
                        </span>
                      )}
                      <span className="badge badge-neutral">{p.accountLabel}</span>
                    </div>
                    <span className="mono stat-sub">{p.ip}</span>
                  </div>
                  <div className="row-between stat-sub" style={{ marginTop: 6, fontSize: 12 }}>
                    <span>
                      ID <span className="mono">{p.deviceId}</span>
                      {p.osVersion ? ` · ${p.osVersion}` : ''}
                    </span>
                    <div className="row" style={{ gap: 8 }}>
                      <span>{p.authenticated ? '已认证会话' : '待认证'}</span>
                      {p.deviceType !== 21 && onOpenDrive && (
                        <button
                          className="btn btn-ghost btn-sm"
                          style={{ padding: '2px 8px', fontSize: 11.5 }}
                          onClick={() => onOpenDrive(p.accountId)}
                        >
                          <FolderOpen size={11} /> 文件空间
                        </button>
                      )}
                    </div>
                  </div>
                </div>
              ))}
            </div>
          )}
        </div>

        <div className="card">
          <div className="row-between" style={{ marginBottom: 12 }}>
            <h3 className="card-title" style={{ margin: 0 }}>最近备份</h3>
            <button className="btn btn-ghost btn-sm" onClick={() => onNavigate('backups')}>
              全部快照 <ArrowRight size={13} />
            </button>
          </div>
          {recent.length === 0 ? (
            <div className="empty-state" style={{ padding: '24px 12px' }}>
              还没有收到备份快照。
            </div>
          ) : (
            <div className="table-wrap">
              <table>
                <thead>
                  <tr>
                    <th>设备与快照</th>
                    <th>大小</th>
                    <th>时间</th>
                    <th>状态</th>
                  </tr>
                </thead>
                <tbody>
                  {recent.map((s) => (
                    <tr key={s.id} className="clickable" onClick={() => onSelectSnapshot(s)}>
                      <td>
                        <div className="row" style={{ gap: 6 }}>
                          <span style={{ fontWeight: 500 }}>{s.deviceName}</span>
                          {s.pinned && <Lock size={12} style={{ color: 'var(--accent-text)' }} />}
                        </div>
                        <div className="mono stat-sub" style={{ fontSize: 11.5 }}>{s.name}</div>
                      </td>
                      <td className="num">{formatBytes(s.totalBytes)}</td>
                      <td className="stat-sub" title={formatExactTime(s.modTime)}>{formatRelativeTime(s.modTime)}</td>
                      <td>
                        {s.status === 'complete' ? (
                          <span className="badge badge-ok">完整</span>
                        ) : (
                          <span className="badge badge-warn">进行中</span>
                        )}
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )}
        </div>
      </div>
    </div>
  );
}
