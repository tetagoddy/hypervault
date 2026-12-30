import { useCallback, useEffect, useState } from 'react';
import { RotateCcw, Trash2 } from 'lucide-react';
import { apiFetch, formatBytes, formatExactTime, formatRelativeTime, TrashItem } from '../api';
import { ConfirmModal } from '../components/ConfirmModal';

export function TrashPage({
  onRefreshCore,
  notify,
}: {
  onRefreshCore: () => Promise<void>;
  notify: (k: 'ok' | 'err' | 'info', t: string) => void;
}) {
  const [items, setItems] = useState<TrashItem[]>([]);
  const [loading, setLoading] = useState(true);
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

  const totalBytes = items.reduce((acc, it) => acc + it.sizeBytes, 0);

  return (
    <div className="hv-page">
      <div className="page-header">
        <div>
          <h1 className="page-title">回收站</h1>
          <p className="page-desc">
            {items.length > 0
              ? `当前共 ${items.length} 个已删除快照，占用 ${formatBytes(totalBytes)}。`
              : '删除的备份快照会先暂存在这里，确认无误后再彻底清理。'}
          </p>
        </div>
        <button className="btn btn-danger" disabled={items.length === 0} onClick={() => setConfirmEmpty(true)}>
          <Trash2 size={14} /> 清空回收站
        </button>
      </div>

      <div className="card">
        {loading ? (
          <div className="empty-state">加载中...</div>
        ) : items.length === 0 ? (
          <div className="empty-state">回收站为空。</div>
        ) : (
          <div className="table-wrap">
            <table>
              <thead>
                <tr>
                  <th>设备</th>
                  <th>快照</th>
                  <th>大小</th>
                  <th>删除时间</th>
                  <th style={{ textAlign: 'right' }}>操作</th>
                </tr>
              </thead>
              <tbody>
                {items.map((it) => (
                  <tr key={it.id}>
                    <td style={{ fontWeight: 600 }}>{it.deviceName}</td>
                    <td className="mono">{it.snapshotName}</td>
                    <td className="num">{formatBytes(it.sizeBytes)}</td>
                    <td className="stat-sub" title={formatExactTime(it.deletedAt)}>{formatRelativeTime(it.deletedAt)}</td>
                    <td style={{ textAlign: 'right' }}>
                      <div className="row" style={{ justifyContent: 'flex-end' }}>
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
                              await load();
                              await onRefreshCore();
                              notify('ok', `已还原 ${it.snapshotName}`);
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
                ))}
              </tbody>
            </table>
          </div>
        )}
      </div>

      <ConfirmModal
        open={confirmEmpty}
        title="清空回收站"
        message={`确认永久删除回收站中的全部 ${items.length} 个快照（共 ${formatBytes(totalBytes)}）？此操作无法撤销。`}
        confirmText="彻底清空"
        danger
        onCancel={() => setConfirmEmpty(false)}
        onConfirm={async () => {
          try {
            await apiFetch('/api/v1/trash/empty', { method: 'POST' });
            setConfirmEmpty(false);
            await load();
            await onRefreshCore();
            notify('ok', '回收站已清空');
          } catch (e: unknown) {
            notify('err', e instanceof Error ? e.message : '清空失败');
          }
        }}
      />

      <ConfirmModal
        open={Boolean(confirmDelete)}
        title="永久删除快照"
        message={confirmDelete ? `确认彻底删除「${confirmDelete.deviceName} / ${confirmDelete.snapshotName}」？此操作不可恢复。` : ''}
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
            await load();
            await onRefreshCore();
            notify('ok', '已永久删除');
          } catch (e: unknown) {
            notify('err', e instanceof Error ? e.message : '删除失败');
          }
        }}
      />
    </div>
  );
}
