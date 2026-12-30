import { AlertTriangle, ArrowRight, HardDrive, Lock, Smartphone } from 'lucide-react';
import {
  AccountView,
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

const SEG_COLORS = ['#0F766E', '#2563EB', '#D97706', '#7C3AED', '#DB2777'];

export function OverviewPage({
  overview,
  accounts,
  snapshots,
  rateHistory,
  onNavigate,
  onSelectSnapshot,
  notify,
}: {
  overview: Overview | null;
  accounts: AccountView[];
  snapshots: Snapshot[];
  rateHistory: RateSample[];
  onNavigate: (p: Page) => void;
  onSelectSnapshot: (s: Snapshot) => void;
  notify: (k: 'ok' | 'err' | 'info', t: string) => void;
}) {
  const peers = accounts.flatMap((a) => a.peers.map((p) => ({ ...p, accountLabel: a.label })));
  const recent = overview?.recentSnapshots && overview.recentSnapshots.length > 0 ? overview.recentSnapshots : snapshots.slice(0, 5);
  const diskTotal = overview?.diskTotalBytes || 0;
  const diskFree = overview?.diskFreeBytes || 0;
  const diskUsed = Math.max(0, diskTotal - diskFree);
  const diskPct = diskTotal > 0 ? Math.round((diskUsed / diskTotal) * 100) : 0;

  const hasAccount = accounts.length > 0;
  const hasAuth = accounts.some((a) => a.authenticated);
  const hasSnaps = snapshots.length > 0;

  return (
    <div>
      <div className="page-header">
        <div>
          <h1 className="page-title">概览</h1>
          <p className="page-desc">
            {overview?.displayName || 'HyperVault NAS'} · <span className="mono">{overview?.hostIp || '—'}</span>
          </p>
        </div>
        <div className="row">
          <button className="btn" onClick={() => onNavigate('diagnostics')}>
            运行自检
          </button>
          <button className="btn btn-primary" onClick={() => onNavigate('accounts')}>
            管理小米账号
          </button>
        </div>
      </div>

      {overview?.lowSpaceAlert && (
        <div className="banner banner-warn">
          <div className="row">
            <AlertTriangle size={16} />
            <span>
              备份存储空间剩余仅 <strong className="num">{formatBytes(overview.diskFreeBytes)}</strong>，已低于设定的{' '}
              <strong className="num">{overview.lowSpaceWarnGb} GB</strong> 提醒阈值。
            </span>
          </div>
          <button className="btn btn-sm" onClick={() => onNavigate('retention')}>
            配置清理规则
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

      {/* KPI Row */}
      <div className="grid-4" style={{ marginBottom: 16 }}>
        <div className="card">
          <div className="stat-label">在线手机</div>
          <div className="stat-value">{overview?.onlinePeers ?? 0}</div>
          <div className="stat-sub">已绑定 {accounts.filter((a) => a.authenticated).length} / {accounts.length} 个账号</div>
        </div>
        <div className="card">
          <div className="stat-label">备份快照</div>
          <div className="stat-value">{overview?.snapshotCount ?? 0}</div>
          <div className="stat-sub">回收站 {overview?.trashCount ?? 0} 份 ({formatBytes(overview?.trashBytes ?? 0)})</div>
        </div>
        <div className="card">
          <div className="stat-label">已用备份空间</div>
          <div className="stat-value">{formatBytes(overview?.backupBytes ?? 0)}</div>
          <div className="stat-sub">卷可用 {formatBytes(diskFree)}</div>
        </div>
        <div className="card">
          <div className="stat-label">当前传输速率</div>
          <div className="stat-value">{formatRate(overview?.smbRxRate ?? 0)}</div>
          <div className="stat-sub num">下行还原 {formatRate(overview?.smbTxRate ?? 0)}</div>
        </div>
      </div>

      {/* Sparkline + Storage Distribution */}
      <div className="grid-2" style={{ marginBottom: 16 }}>
        <div className="card">
          <h3 className="card-title">实时传输趋势（最近 60 秒）</h3>
          <Sparkline samples={rateHistory} />
        </div>

        <div className="card">
          <div className="row-between" style={{ marginBottom: 4 }}>
            <h3 className="card-title" style={{ margin: 0 }}>
              <HardDrive size={15} /> 存储空间分布
            </h3>
            <span className="stat-sub num">{diskTotal > 0 ? `磁盘已用 ${diskPct}%` : '等待卷统计'}</span>
          </div>

          <div className="storage-track" title={`总容量 ${formatBytes(diskTotal)}`}>
            {(overview?.accountStorage || []).map((as, idx) => {
              const pct = diskTotal > 0 ? Math.max(as.bytes > 0 ? 1.5 : 0, (as.bytes / diskTotal) * 100) : 0;
              return (
                <div
                  key={as.accountId}
                  className="storage-seg"
                  style={{ width: `${pct}%`, background: SEG_COLORS[idx % SEG_COLORS.length] }}
                  title={`${as.label}: ${formatBytes(as.bytes)}`}
                />
              );
            })}
            {overview && overview.trashBytes && overview.trashBytes > 0 && diskTotal > 0 ? (
              <div
                className="storage-seg"
                style={{ width: `${Math.max(1, (overview.trashBytes / diskTotal) * 100)}%`, background: 'var(--warn)' }}
                title={`回收站: ${formatBytes(overview.trashBytes)}`}
              />
            ) : null}
          </div>

          <div style={{ display: 'grid', gap: 6 }}>
            {(overview?.accountStorage || []).length === 0 ? (
              <div className="stat-sub">暂无账号存储数据。</div>
            ) : (
              (overview?.accountStorage || []).map((as, idx) => (
                <div key={as.accountId} className="row-between" style={{ fontSize: 12.5 }}>
                  <span className="row" style={{ gap: 7 }}>
                    <span className="dot" style={{ background: SEG_COLORS[idx % SEG_COLORS.length] }} />
                    <span>{as.label}</span>
                    <span className="stat-sub num">({as.snapshotCount} 份)</span>
                  </span>
                  <span className="num" style={{ fontWeight: 600 }}>{formatBytes(as.bytes)}</span>
                </div>
              ))
            )}
          </div>
        </div>
      </div>

      <ConnectGuide
        hasAccount={hasAccount}
        hasAuthenticated={hasAuth}
        hasSnapshots={hasSnaps}
        hostIp={overview?.hostIp || '127.0.0.1'}
        kcpPortBase={overview?.kcpPortBase || 49521}
        onNavigate={onNavigate}
        notify={notify}
      />

      {/* Online Devices + Recent Snapshots */}
      <div className="grid-2">
        <div className="card">
          <div className="row-between" style={{ marginBottom: 12 }}>
            <h3 className="card-title" style={{ margin: 0 }}>
              <Smartphone size={15} /> 在线设备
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
                    padding: '10px 12px',
                    borderRadius: 8,
                    border: '1px solid var(--border)',
                    background: 'var(--surface-2)',
                  }}
                >
                  <div className="row-between">
                    <div className="row">
                      <span className={`dot ${p.authenticated ? 'ok' : 'warn'}`} />
                      <strong style={{ fontSize: 13.5 }}>{p.marketName || p.name || p.model || '小米手机'}</strong>
                      <span className="badge badge-neutral">{p.accountLabel}</span>
                    </div>
                    <span className="mono stat-sub">{p.ip}</span>
                  </div>
                  <div className="row-between stat-sub" style={{ marginTop: 4, fontSize: 12 }}>
                    <span>
                      ID <span className="mono">{p.deviceId}</span>
                      {p.osVersion ? ` · ${p.osVersion}` : ''}
                    </span>
                    <span>{p.authenticated ? '已认证会话' : '待认证'}</span>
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
