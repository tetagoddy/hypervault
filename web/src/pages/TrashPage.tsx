import { useCallback, useEffect, useMemo, useState } from 'react';
import { File as FileIcon, Folder, HardDrive, RotateCcw, Search, Trash2 } from 'lucide-react';
import { apiFetch, formatBytes, formatExactTime, formatRelativeTime, TrashItem } from '../api';
import { ConfirmModal } from '../components/ConfirmModal';
import { SegmentedControl } from '../components/SegmentedControl';

function sourceLabel(it: TrashItem): string {
  if (it.source === 'phone') return '手机删除';
  if (it.source === 'retention') return '自动清理';
  if (it.kind === 'drive') return '网页删除';
  return '备份快照';
}

export function TrashPage({
  onRefreshCore,
  notify,
}: {
  onRefreshCore: () => Promise<void>;
  notify: (k: 'ok' | 'err' | 'info', t: string) => void;
}) {
  const [items, setItems] = useState<TrashItem[]>([]);
  const [loading, setLoading] = useState(true);
  const [filterKind, setFilterKind] = useState<'all' | 'drive' | 'snapshot'>('all');
  const [search, setSearch] = useState('');
  const [busyId, setBusyId] = useState<string | null>(null);
  const [confirmEmpty, setConfirmEmpty] = useState(false);
  const [confirmDelete, setConfirmDelete] = useState<TrashItem | null>(null);

  const load = useCallback(async () => {
    setLoading(true);
    try {
      const res = await apiFetch<{ items: TrashItem[] }>('/api/v1/trash');
      setItems(res.items || []);
    } catch (e: unknown) {
      notify('err', e instanceof Error ? e.message : '加载回收站失败');
    } finally {
      setLoading(false);
    }
  }, [notify]);

  useEffect(() => {
    void load();
  }, [load]);

  const driveCount = useMemo(() => items.filter((it) => it.kind === 'drive').length, [items]);
  const snapCount = useMemo(() => items.filter((it) => it.kind !== 'drive').length, [items]);
  const filtered = useMemo(() => {
    const q = search.trim().toLowerCase();
    return items.filter((it) => {
      if (filterKind === 'drive' && it.kind !== 'drive') return false;
      if (filterKind === 'snapshot' && it.kind === 'drive') return false;
      if (q && !`${it.snapshotName} ${it.deviceName} ${it.originalRelPath || ''}`.toLowerCase().includes(q)) return false;
      return true;
    });
  }, [items, filterKind, search]);

  const totalBytes = items.reduce((acc, it) => acc + it.sizeBytes, 0);

  return (
    <div className="hv-page">
      <div className="page-header">
        <div>
          <h1 className="page-title">回收站</h1>
          <p className="page-desc">
            {items.length > 0
              ? `统一暂存手机文件管理、网页文件空间与备份快照删除项（共 ${items.length} 项 · ${formatBytes(totalBytes)}）。`
              : '手机「文件管理」、网页「文件空间」或备份快照删除后的内容都会先暂存在这里。'}
          </p>
        </div>
        <button className="btn btn-danger" disabled={items.length === 0} onClick={() => setConfirmEmpty(true)}>
          <Trash2 size={14} /> 清空回收站
        </button>
      </div>

      {items.length > 0 && (
        <div className="card card-compact" style={{ marginBottom: 14 }}>
          <div className="row-between" style={{ gap: 10 }}>
            <SegmentedControl
              value={filterKind}
              options={[
                { value: 'all', label: `全部 (${items.length})` },
                { value: 'drive', label: `文件空间 (${driveCount})` },
                { value: 'snapshot', label: `备份快照 (${snapCount})` },
              ]}
              onChange={setFilterKind}
            />
            <div style={{ position: 'relative', width: 210 }}>
              <Search size={13} style={{ position: 'absolute', left: 10, top: 9, color: 'var(--muted)' }} />
              <input
                className="input"
                style={{ paddingLeft: 30, paddingTop: 6, paddingBottom: 6, fontSize: 12.5 }}
                placeholder="搜索名称或原路径..."
                value={search}
                onChange={(e) => setSearch(e.target.value)}
              />
            </div>
          </div>
        </div>
      )}

      <div className="card">
        {loading ? (
          <div className="empty-state">加载中...</div>
        ) : filtered.length === 0 ? (
          <div className="empty-box">
            <span className="empty-icon"><Trash2 size={24} /></span>
            <div style={{ fontSize: 14, fontWeight: 600 }}>
              {items.length === 0 ? '回收站为空' : '没有匹配的回收站项目'}
            </div>
            <div className="stat-sub">
              {items.length === 0
                ? '误删的文件、文件夹或快照会在这里安全保留，可随时一键还原。'
                : '试试切换上方分类标签或清空搜索关键词。'}
            </div>
          </div>
        ) : (
          <div className="table-wrap">
            <table>
              <thead>
                <tr>
                  <th>名称与原路径</th>
                  <th>来源</th>
                  <th>大小</th>
                  <th>删除时间</th>
                  <th style={{ textAlign: 'right' }}>操作</th>
                </tr>
              </thead>
              <tbody>
                {filtered.map((it) => {
                  const isDrive = it.kind === 'drive';
                  return (
                    <tr key={it.id}>
                      <td>
                        <div className="row" style={{ gap: 10, flexWrap: 'nowrap' }}>
                          <span
                            className="file-icon-badge"
                            style={{
                              background: isDrive ? (it.isDir ? 'var(--accent-soft)' : 'var(--bg-subtle)') : 'var(--mi-orange-soft)',
                              color: isDrive ? (it.isDir ? 'var(--accent-text)' : 'var(--text-2)') : 'var(--mi-orange)',
                            }}
                          >
                            {isDrive ? (it.isDir ? <Folder size={15} /> : <FileIcon size={15} />) : <HardDrive size={15} />}
                          </span>
                          <div style={{ minWidth: 0 }}>
                            <div style={{ fontWeight: 600, overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>
                              {it.snapshotName}
                            </div>
                            <div className="stat-sub mono" style={{ fontSize: 11.5, overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>
                              {it.originalRelPath || it.deviceName}
                            </div>
                          </div>
                        </div>
                      </td>
                      <td>
                        <span className={`badge ${it.source === 'phone' ? 'badge-ok' : isDrive ? 'badge-accent' : 'badge-neutral'}`}>
                          {sourceLabel(it)}
                        </span>
                      </td>
                      <td className="num">{formatBytes(it.sizeBytes)}</td>
                      <td className="stat-sub" title={formatExactTime(it.deletedAt)}>{formatRelativeTime(it.deletedAt)}</td>
                      <td style={{ textAlign: 'right' }}>
                        <div className="row" style={{ justifyContent: 'flex-end', flexWrap: 'nowrap' }}>
                          <button
                            className="btn btn-sm"
                            disabled={busyId === it.id}
                            onClick={async () => {
                              setBusyId(it.id);
                              try {
                                await apiFetch('/api/v1/trash/restore', {
                                  method: 'POST',
                                  body: JSON.stringify({ accountId: it.accountId, trashId: it.id }),
                                });
                                await Promise.all([load(), onRefreshCore()]);
                                notify('ok', `已还原「${it.snapshotName}」`);
                              } catch (e: unknown) {
                                notify('err', e instanceof Error ? e.message : '还原失败');
                              } finally {
                                setBusyId(null);
                              }
                            }}
                          >
                            <RotateCcw size={13} /> 还原
                          </button>
                          <button className="btn btn-danger btn-sm" disabled={busyId === it.id} onClick={() => setConfirmDelete(it)}>
                            彻底删除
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

      <ConfirmModal
        open={confirmEmpty}
        title="清空回收站"
        message={`确认永久删除回收站中的全部 ${items.length} 个项目（共 ${formatBytes(totalBytes)}）？此操作无法撤销。`}
        confirmText="彻底清空"
        danger
        onCancel={() => setConfirmEmpty(false)}
        onConfirm={async () => {
          try {
            await apiFetch('/api/v1/trash/empty', { method: 'POST' });
            setConfirmEmpty(false);
            await Promise.all([load(), onRefreshCore()]);
            notify('ok', '回收站已清空');
          } catch (e: unknown) {
            notify('err', e instanceof Error ? e.message : '清空失败');
          }
        }}
      />

      <ConfirmModal
        open={Boolean(confirmDelete)}
        title="永久删除"
        message={confirmDelete ? `确认彻底删除「${confirmDelete.snapshotName}」？此操作不可恢复。` : ''}
        confirmText="彻底删除"
        danger
        onCancel={() => setConfirmDelete(null)}
        onConfirm={async () => {
          if (!confirmDelete) return;
          try {
            await apiFetch(
              `/api/v1/trash/item?accountId=${encodeURIComponent(confirmDelete.accountId)}&trashId=${encodeURIComponent(confirmDelete.id)}`,
              { method: 'DELETE' },
            );
            setConfirmDelete(null);
            await Promise.all([load(), onRefreshCore()]);
            notify('ok', '已永久删除');
          } catch (e: unknown) {
            notify('err', e instanceof Error ? e.message : '删除失败');
          }
        }}
      />
    </div>
  );
}
