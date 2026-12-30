import { useEffect, useMemo, useState } from 'react';
import { Archive, CheckCircle2, FolderOpen, Lock, Search, Square, Trash2, Unlock } from 'lucide-react';
import {
  AccountView,
  apiFetch,
  formatBytes,
  formatExactTime,
  formatRelativeTime,
  Overview,
  relSnapshotPath,
  RestoreTask,
  Snapshot,
  VerifyReport,
} from '../api';
import { ConfirmModal } from '../components/ConfirmModal';
import { FileBrowserModal } from '../components/FileBrowserModal';
import { RestoreModal } from '../components/RestoreModal';
import { SegmentedControl } from '../components/SegmentedControl';
import { SnapshotDrawer } from '../components/SnapshotDrawer';
import { VerifyModal } from '../components/VerifyModal';

export function BackupsPage({
  accounts,
  snapshots,
  restores,
  overview,
  initialAccountFilter,
  selectedSnapshot,
  onSelectSnapshot,
  onRefresh,
  notify,
}: {
  accounts: AccountView[];
  snapshots: Snapshot[];
  restores: RestoreTask[];
  overview: Overview | null;
  initialAccountFilter: string;
  selectedSnapshot: Snapshot | null;
  onSelectSnapshot: (s: Snapshot | null) => void;
  onRefresh: () => Promise<void>;
  notify: (k: 'ok' | 'err' | 'info', t: string) => void;
}) {
  const [filterAcct, setFilterAcct] = useState(initialAccountFilter);
  const [filterKind, setFilterKind] = useState<'all' | 'full' | 'app' | 'album'>('all');
  const [query, setQuery] = useState('');
  const [sortBy, setSortBy] = useState<'time' | 'size' | 'pinned'>('time');

  const [verifyTarget, setVerifyTarget] = useState<Snapshot | null>(null);
  const [verifyMd5, setVerifyMd5] = useState(false);
  const [verifyLoading, setVerifyLoading] = useState(false);
  const [verifyReport, setVerifyReport] = useState<VerifyReport | null>(null);

  const [browseCtx, setBrowseCtx] = useState<{ accountId: string; rootRel: string; title: string } | null>(null);
  const [restoreTarget, setRestoreTarget] = useState<Snapshot | null>(null);
  const [trashTarget, setTrashTarget] = useState<Snapshot | null>(null);

  useEffect(() => {
    setFilterAcct(initialAccountFilter);
  }, [initialAccountFilter]);

  const fuseAvailable = overview?.fuseAvailable ?? false;

  const filtered = useMemo(() => {
    const q = query.trim().toLowerCase();
    const list = snapshots.filter((s) => {
      if (filterAcct && s.accountId !== filterAcct) return false;
      if (filterKind !== 'all' && s.kind !== filterKind) return false;
      if (q && !`${s.deviceName} ${s.deviceId} ${s.name} ${s.note || ''}`.toLowerCase().includes(q)) return false;
      return true;
    });
    list.sort((a, b) => {
      if (sortBy === 'pinned' && Boolean(a.pinned) !== Boolean(b.pinned)) {
        return a.pinned ? -1 : 1;
      }
      if (sortBy === 'size') {
        return b.totalBytes - a.totalBytes;
      }
      return b.modTime.localeCompare(a.modTime);
    });
    return list;
  }, [snapshots, filterAcct, filterKind, query, sortBy]);

  const activeDrawerSnap = selectedSnapshot
    ? snapshots.find((s) => s.id === selectedSnapshot.id) || selectedSnapshot
    : null;

  const runVerify = async (s: Snapshot, md5: boolean) => {
    setVerifyTarget(s);
    setVerifyMd5(md5);
    setVerifyLoading(true);
    setVerifyReport(null);
    try {
      const rep = await apiFetch<VerifyReport>('/api/v1/backups/verify', {
        method: 'POST',
        body: JSON.stringify({ accountId: s.accountId, path: relSnapshotPath(s), checkMd5: md5 }),
      });
      setVerifyReport(rep);
    } catch (e: unknown) {
      notify('err', e instanceof Error ? e.message : '校验失败');
    } finally {
      setVerifyLoading(false);
    }
  };

  const stopRestore = async (task: RestoreTask) => {
    try {
      await apiFetch(`/api/v1/restore/${encodeURIComponent(task.taskId)}?accountId=${encodeURIComponent(task.accountId)}`, {
        method: 'DELETE',
      });
      await onRefresh();
      notify('ok', `已停止跨设备还原视图：${task.snapshotName}`);
    } catch (e: unknown) {
      notify('err', e instanceof Error ? e.message : '停止失败');
    }
  };

  return (
    <div className="hv-page">
      <div className="page-header">
        <div>
          <h1 className="page-title">备份快照</h1>
          <p className="page-desc">
            {fuseAvailable
              ? '点击任意快照可查看应用清单、锁定防误删、浏览文件或挂载跨设备还原。'
              : '点击任意快照可查看应用清单、锁定防误删、在线预览与下载 ZIP。'}
          </p>
        </div>
      </div>

      {/* Active FUSE Restores */}
      {restores.length > 0 && (
        <div className="card" style={{ marginBottom: 16 }}>
          <div className="row-between" style={{ marginBottom: 10 }}>
            <h3 className="card-title" style={{ margin: 0 }}>
              <Unlock size={15} style={{ color: 'var(--accent-text)' }} /> 正在运行的跨设备还原视图 ({restores.length})
            </h3>
          </div>
          <div style={{ display: 'grid', gap: 8 }}>
            {restores.map((t) => (
              <div
                key={t.taskId}
                className="row-between"
                style={{
                  padding: '10px 14px',
                  borderRadius: 14,
                  background: 'var(--bg-subtle)',
                  fontSize: 13,
                }}
              >
                <div>
                  <strong>{t.snapshotName}</strong>
                  <span className="stat-sub" style={{ marginLeft: 10 }}>
                    源设备 <span className="mono">{t.sourceDeviceId}</span> → 目标新机 <span className="mono">{t.targetDeviceId}</span>
                  </span>
                </div>
                <button className="btn btn-danger btn-sm" onClick={() => void stopRestore(t)}>
                  <Square size={12} /> 停止挂载
                </button>
              </div>
            ))}
          </div>
        </div>
      )}

      {/* Filter Toolbar */}
      <div className="card card-compact" style={{ marginBottom: 14 }}>
        <div className="row-between">
          <div className="row">
            <div style={{ position: 'relative', width: 220 }}>
              <Search size={13} style={{ position: 'absolute', left: 12, top: 11, color: 'var(--muted)' }} />
              <input
                className="input"
                style={{ paddingLeft: 32, paddingTop: 7, paddingBottom: 7, fontSize: 12.5 }}
                placeholder="搜索设备、快照名或备注..."
                value={query}
                onChange={(e) => setQuery(e.target.value)}
              />
            </div>

            <SegmentedControl
              value={filterKind}
              options={[
                { value: 'all', label: '全部' },
                { value: 'full', label: '整机' },
                { value: 'app', label: '应用' },
                { value: 'album', label: '相册' },
              ]}
              onChange={setFilterKind}
            />
          </div>

          <div className="row">
            {accounts.length > 0 && (
              <select className="select" style={{ width: 150, padding: '7px 12px', fontSize: 12.5 }} value={filterAcct} onChange={(e) => setFilterAcct(e.target.value)}>
                <option value="">全部账号</option>
                {accounts.map((a) => (
                  <option key={a.id} value={a.id}>{a.label}</option>
                ))}
              </select>
            )}
            <select className="select" style={{ width: 130, padding: '7px 12px', fontSize: 12.5 }} value={sortBy} onChange={(e) => setSortBy(e.target.value as 'time' | 'size' | 'pinned')}>
              <option value="time">按时间最新</option>
              <option value="size">按体积最大</option>
              <option value="pinned">已锁定优先</option>
            </select>
          </div>
        </div>
      </div>

      <div className="card">
        {filtered.length === 0 ? (
          <div className="empty-state">
            {snapshots.length === 0
              ? '还没有备份快照，用小米手机在「智能存储」发起一次备份后会自动出现在这里。'
              : '没有符合筛选条件的快照，可尝试清空搜索框或切换分类。'}
          </div>
        ) : (
          <div className="table-wrap">
            <table>
              <thead>
                <tr>
                  <th>设备与快照</th>
                  <th>类型</th>
                  <th>大小</th>
                  <th>更新时间</th>
                  <th>状态</th>
                  <th style={{ textAlign: 'right' }}>操作</th>
                </tr>
              </thead>
              <tbody>
                {filtered.map((s) => (
                  <tr key={s.id} className="clickable" onClick={() => onSelectSnapshot(s)}>
                    <td>
                      <div className="row" style={{ gap: 6 }}>
                        <span style={{ fontWeight: 600 }}>{s.deviceName}</span>
                        {s.pinned && (
                          <span className="badge badge-accent" title="已锁定防误删">
                            <Lock size={10} /> 已锁定
                          </span>
                        )}
                      </div>
                      <div className="mono stat-sub" style={{ fontSize: 11.5 }}>{s.name}</div>
                      {s.note && (
                        <div className="stat-sub" style={{ fontSize: 12, color: 'var(--text-2)', marginTop: 2 }}>{s.note}</div>
                      )}
                    </td>
                    <td>
                      <span className="badge badge-neutral">
                        {s.kind === 'full' ? '整机' : s.kind === 'app' ? '应用' : '相册'}
                      </span>
                    </td>
                    <td className="num">
                      <div>{formatBytes(s.totalBytes)}</div>
                      <div className="stat-sub">{s.fileCount} 项</div>
                    </td>
                    <td className="stat-sub" title={formatExactTime(s.modTime)}>{formatRelativeTime(s.modTime)}</td>
                    <td>
                      {s.status === 'complete' ? (
                        <span className="badge badge-ok">完整</span>
                      ) : s.status === 'descriptor_only' ? (
                        <span className="badge badge-warn">待结束标记</span>
                      ) : (
                        <span className="badge badge-neutral">进行中</span>
                      )}
                    </td>
                    <td style={{ textAlign: 'right' }} onClick={(e) => e.stopPropagation()}>
                      <div className="row" style={{ justifyContent: 'flex-end', flexWrap: 'nowrap' }}>
                        <button
                          className="btn btn-sm"
                          onClick={() => setBrowseCtx({ accountId: s.accountId, rootRel: relSnapshotPath(s), title: `${s.deviceName} / ${s.name}` })}
                        >
                          <FolderOpen size={12} /> 浏览
                        </button>
                        <button className="btn btn-sm" onClick={() => void runVerify(s, false)}>
                          <CheckCircle2 size={12} /> 校验
                        </button>
                        <a
                          className="btn btn-sm"
                          href={`/api/v1/backups/zip?accountId=${encodeURIComponent(s.accountId)}&path=${encodeURIComponent(relSnapshotPath(s))}`}
                          onClick={() => notify('info', '正在准备流式 ZIP 下载...')}
                        >
                          <Archive size={12} /> ZIP
                        </a>
                        <button
                          className="btn btn-danger btn-sm"
                          disabled={Boolean(s.pinned)}
                          title={s.pinned ? '已锁定，请先在详情中取消锁定' : '移入回收站'}
                          onClick={() => setTrashTarget(s)}
                        >
                          <Trash2 size={12} />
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

      <SnapshotDrawer
        snapshot={activeDrawerSnap}
        fuseAvailable={fuseAvailable}
        onClose={() => onSelectSnapshot(null)}
        onVerify={(s, md5) => void runVerify(s, md5)}
        onBrowse={(s) => setBrowseCtx({ accountId: s.accountId, rootRel: relSnapshotPath(s), title: `${s.deviceName} / ${s.name}` })}
        onRestore={(s) => setRestoreTarget(s)}
        onTrash={(s) => setTrashTarget(s)}
        onMetaUpdated={onRefresh}
        notify={notify}
      />

      <VerifyModal
        open={Boolean(verifyTarget)}
        title={verifyTarget ? `${verifyTarget.deviceName} / ${verifyTarget.name}` : ''}
        report={verifyReport}
        loading={verifyLoading}
        checkMd5={verifyMd5}
        onToggleMode={(md5) => {
          if (verifyTarget) void runVerify(verifyTarget, md5);
        }}
        onClose={() => setVerifyTarget(null)}
      />

      <FileBrowserModal context={browseCtx} onClose={() => setBrowseCtx(null)} />

      <RestoreModal
        snapshot={restoreTarget}
        accounts={accounts}
        snapshots={snapshots}
        onSuccess={onRefresh}
        onClose={() => setRestoreTarget(null)}
        notify={notify}
      />

      <ConfirmModal
        open={Boolean(trashTarget)}
        title="移入回收站"
        message={trashTarget ? `确认将「${trashTarget.deviceName} / ${trashTarget.name}」移入回收站？稍后仍可从回收站还原。` : ''}
        confirmText="移入回收站"
        danger
        onCancel={() => setTrashTarget(null)}
        onConfirm={async () => {
          if (!trashTarget) return;
          try {
            await apiFetch('/api/v1/backups/trash', {
              method: 'POST',
              body: JSON.stringify({
                accountId: trashTarget.accountId,
                path: relSnapshotPath(trashTarget),
                deviceName: trashTarget.deviceName,
                snapshotName: trashTarget.name,
              }),
            });
            if (selectedSnapshot?.id === trashTarget.id) {
              onSelectSnapshot(null);
            }
            setTrashTarget(null);
            await onRefresh();
            notify('ok', '已移入回收站');
          } catch (e: unknown) {
            notify('err', e instanceof Error ? e.message : '操作失败');
          }
        }}
      />
    </div>
  );
}
