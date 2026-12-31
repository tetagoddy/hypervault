import { useEffect, useRef, useState } from 'react';
import {
  Archive,
  CheckCircle2,
  Download,
  FolderOpen,
  Lock,
  Pin,
  PinOff,
  Search,
  ShieldCheck,
  Trash2,
  Unlock,
  X,
} from 'lucide-react';
import {
  apiFetch,
  DescriptorData,
  formatBytes,
  formatExactTime,
  formatRelativeTime,
  relSnapshotPath,
  Snapshot,
} from '../api';

export function SnapshotDrawer({
  snapshot,
  fuseAvailable,
  onClose,
  onVerify,
  onBrowse,
  onRestore,
  onTrash,
  onMetaUpdated,
  notify,
}: {
  snapshot: Snapshot | null;
  fuseAvailable: boolean;
  onClose: () => void;
  onVerify: (s: Snapshot, checkMd5: boolean) => void;
  onBrowse: (s: Snapshot) => void;
  onRestore: (s: Snapshot) => void;
  onTrash: (s: Snapshot) => void;
  onMetaUpdated: () => Promise<void>;
  notify: (k: 'ok' | 'err' | 'info', t: string) => void;
}) {
  const [desc, setDesc] = useState<DescriptorData | null>(null);
  const [loadingDesc, setLoadingDesc] = useState(false);
  const [appQuery, setAppQuery] = useState('');
  const [category, setCategory] = useState<'all' | 'app' | 'system' | 'media'>('all');
  const [showLimit, setShowLimit] = useState(80);
  const [pinned, setPinned] = useState(false);
  const [note, setNote] = useState('');
  const [savingMeta, setSavingMeta] = useState(false);

  const onCloseRef = useRef(onClose);
  onCloseRef.current = onClose;
  const snapshotId = snapshot?.id;

  useEffect(() => {
    if (!snapshotId || !snapshot) return;
    let active = true;
    setPinned(Boolean(snapshot.pinned));
    setNote(snapshot.note || '');
    setAppQuery('');
    setCategory('all');
    setShowLimit(80);
    setDesc(null);
    if (snapshot.hasDescriptor) {
      setLoadingDesc(true);
      void apiFetch<DescriptorData>(
        `/api/v1/backups/descriptor?accountId=${encodeURIComponent(snapshot.accountId)}&path=${encodeURIComponent(relSnapshotPath(snapshot))}`,
      )
        .then((d) => {
          if (active) setDesc(d);
        })
        .catch(() => {
          if (active) setDesc(null);
        })
        .finally(() => {
          if (active) setLoadingDesc(false);
        });
    } else {
      setLoadingDesc(false);
    }
    return () => {
      active = false;
    };
  }, [snapshotId]);

  useEffect(() => {
    if (!snapshotId || savingMeta || !snapshot) return;
    setPinned(Boolean(snapshot.pinned));
  }, [snapshotId, snapshot?.pinned, savingMeta]);

  useEffect(() => {
    if (!snapshotId) return;
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape') onCloseRef.current();
    };
    window.addEventListener('keydown', onKey);
    return () => window.removeEventListener('keydown', onKey);
  }, [snapshotId]);

  if (!snapshot) return null;

  const saveMeta = async (nextPinned: boolean, nextNote: string) => {
    setSavingMeta(true);
    try {
      await apiFetch('/api/v1/backups/meta', {
        method: 'PUT',
        body: JSON.stringify({ snapshotId: snapshot.id, pinned: nextPinned, note: nextNote }),
      });
      setPinned(nextPinned);
      await onMetaUpdated();
      notify('ok', nextPinned ? '已锁定快照，清理时将自动跳过' : '快照标记已更新');
    } catch (e: unknown) {
      notify('err', e instanceof Error ? e.message : '保存失败');
    } finally {
      setSavingMeta(false);
    }
  };

  const kindLabel = snapshot.kind === 'full' ? '整机备份' : '应用备份';
  const classifyItem = (it: DescriptorData['items'][number]): 'app' | 'system' | 'media' => {
    if (it.packageName === 'files_for_backup' || it.bakType === '5' || it.bakType === '6' || it.bakType === '7' || it.bakType === '8') {
      return 'media';
    }
    if (it.bakType === '1' || it.bakType === '0') {
      return 'system';
    }
    return 'app';
  };
  const catCounts = (desc?.items || []).reduce(
    (acc, it) => {
      acc.all++;
      acc[classifyItem(it)]++;
      return acc;
    },
    { all: 0, app: 0, system: 0, media: 0 },
  );
  const filteredItems = (desc?.items || []).filter((it) => {
    if (category !== 'all' && classifyItem(it) !== category) return false;
    if (!appQuery.trim()) return true;
    const q = appQuery.toLowerCase();
    return `${it.name} ${it.packageName || ''} ${it.fileName}`.toLowerCase().includes(q);
  });
  const snapRel = relSnapshotPath(snapshot);

  return (
    <div className="drawer-backdrop" onClick={onClose}>
      <div className="drawer-panel" onClick={(e) => e.stopPropagation()} role="dialog" aria-modal="true">
        <div className="drawer-head">
          <div>
            <div className="row" style={{ marginBottom: 4 }}>
              <span className="badge badge-neutral">{kindLabel}</span>
              {pinned && (
                <span className="badge badge-accent">
                  <Lock size={11} /> 已锁定保护
                </span>
              )}
              {snapshot.status === 'complete' ? (
                <span className="badge badge-ok">完整</span>
              ) : (
                <span className="badge badge-warn">未完成</span>
              )}
            </div>
            <h3 style={{ margin: 0, fontSize: 17, fontWeight: 700 }}>{snapshot.deviceName}</h3>
            <div className="mono stat-sub" style={{ marginTop: 2 }}>{snapshot.name}</div>
          </div>
          <button className="btn btn-ghost btn-icon" onClick={onClose} aria-label="关闭抽屉">
            <X size={16} />
          </button>
        </div>

        <div className="drawer-body">
          {/* Core metadata */}
          <div className="grid-2" style={{ gap: 10, marginBottom: 16 }}>
            <div className="card card-compact" style={{ background: 'var(--bg)' }}>
              <div className="stat-label">备份大小</div>
              <div className="num" style={{ fontSize: 17, fontWeight: 700, marginTop: 2 }}>{formatBytes(snapshot.totalBytes)}</div>
              <div className="stat-sub num">{snapshot.fileCount} 个文件</div>
            </div>
            <div className="card card-compact" style={{ background: 'var(--bg)' }}>
              <div className="stat-label">更新时间</div>
              <div style={{ fontSize: 14, fontWeight: 600, marginTop: 3 }} title={formatExactTime(snapshot.modTime)}>
                {formatRelativeTime(snapshot.modTime)}
              </div>
              <div className="stat-sub mono">{formatExactTime(snapshot.modTime)}</div>
            </div>
          </div>

          <div style={{ marginBottom: 16, fontSize: 12.5, color: 'var(--text-2)', display: 'grid', gap: 5 }}>
            <div>设备 ID：<span className="mono">{snapshot.deviceId}</span></div>
            {desc?.osVersion && <div>系统版本：<span className="mono">{desc.osVersion}</span></div>}
            <div>存储路径：<span className="mono" style={{ wordBreak: 'break-all' }}>{relSnapshotPath(snapshot)}</span></div>
          </div>

          {/* Pin & Note */}
          <div className="card card-compact" style={{ marginBottom: 16, background: 'var(--surface-2)' }}>
            <div className="row-between" style={{ marginBottom: 10 }}>
              <span style={{ fontSize: 13, fontWeight: 600 }}>保护与备注</span>
              <button
                className={`btn btn-sm ${pinned ? 'btn-primary' : ''}`}
                disabled={savingMeta}
                onClick={() => void saveMeta(!pinned, note)}
              >
                {pinned ? <PinOff size={13} /> : <Pin size={13} />}
                {pinned ? '取消锁定' : '锁定防误删'}
              </button>
            </div>
            <div className="row" style={{ flexWrap: 'nowrap' }}>
              <input
                className="input"
                value={note}
                maxLength={200}
                onChange={(e) => setNote(e.target.value)}
                placeholder="添加备注，例如：换机前备份、系统升级前..."
              />
              <button
                className="btn btn-sm"
                disabled={savingMeta}
                onClick={() => void saveMeta(pinned, note)}
              >
                保存
              </button>
            </div>
          </div>

          {/* Descriptor app breakdown */}
          <div>
            <div className="row-between" style={{ marginBottom: 8 }}>
              <span style={{ fontSize: 13, fontWeight: 600 }}>
                备份清单 {desc ? `(${desc.items.length})` : ''}
              </span>
              {desc && desc.items.length > 0 && (
                <div style={{ position: 'relative', width: 170 }}>
                  <Search size={13} style={{ position: 'absolute', left: 9, top: 9, color: 'var(--muted)' }} />
                  <input
                    className="input"
                    style={{ paddingLeft: 27, paddingTop: 5, paddingBottom: 5, fontSize: 12 }}
                    placeholder="搜索应用或文件名"
                    value={appQuery}
                    onChange={(e) => setAppQuery(e.target.value)}
                  />
                </div>
              )}
            </div>

            {loadingDesc ? (
              <div className="empty-state" style={{ padding: 20 }}>正在读取备份清单...</div>
            ) : !snapshot.hasDescriptor ? (
              <div className="stat-sub">未含清单的备份目录，可直接点击下方「浏览文件」查看内容。</div>
            ) : (
              <>
                {desc && desc.items.length > 0 && (
                  <div className="row" style={{ marginBottom: 8, gap: 6 }}>
                    {(
                      [
                        ['all', `全部 (${catCounts.all})`],
                        ['app', `应用 (${catCounts.app})`],
                        ['system', `系统 (${catCounts.system})`],
                        ['media', `媒体 (${catCounts.media})`],
                      ] as const
                    ).map(([k, lbl]) => (
                      <button
                        key={k}
                        className={`btn btn-sm ${category === k ? 'btn-primary' : ''}`}
                        style={{ borderRadius: 999, padding: '3px 10px', fontSize: 12 }}
                        onClick={() => {
                          setCategory(k);
                          setShowLimit(80);
                        }}
                      >
                        {lbl}
                      </button>
                    ))}
                  </div>
                )}
                {filteredItems.length === 0 ? (
                  <div className="stat-sub">未找到匹配的备份条目。</div>
                ) : (
                  <div style={{ border: '1px solid var(--border)', borderRadius: 14, overflow: 'hidden' }}>
                    {filteredItems.slice(0, showLimit).map((it, idx) => {
                      const chunks = (it.totalChunks || 0) >= 1 || (it.zipTotalChunks || 0) >= 1;
                      const exportHref = `/api/v1/backups/export-app?accountId=${encodeURIComponent(snapshot.accountId)}&path=${encodeURIComponent(snapRel)}&fileName=${encodeURIComponent(it.fileName)}`;
                      const mergeHref = `/api/v1/backups/merge-stream?accountId=${encodeURIComponent(snapshot.accountId)}&path=${encodeURIComponent(snapRel)}&baseName=${encodeURIComponent(it.fileName)}`;
                      return (
                        <div
                          key={`${it.fileName}-${idx}`}
                          className="row-between"
                          style={{
                            padding: '8px 11px',
                            borderBottom: idx === Math.min(filteredItems.length, showLimit) - 1 ? 0 : '1px solid var(--border)',
                            fontSize: 12.5,
                            gap: 8,
                          }}
                        >
                          <div style={{ minWidth: 0, flex: 1 }}>
                            <div className="row" style={{ gap: 6, flexWrap: 'nowrap' }}>
                              <span style={{ fontWeight: 500, overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>
                                {it.name || it.fileName}
                              </span>
                              {chunks && <span className="badge badge-neutral" style={{ fontSize: 10, padding: '1px 5px' }}>分片</span>}
                              {it.splitFile && <span className="badge badge-neutral" style={{ fontSize: 10, padding: '1px 5px' }}>含split</span>}
                            </div>
                            <div className="mono stat-sub" style={{ fontSize: 11 }}>{it.packageName || it.fileName}</div>
                          </div>
                          <div className="row" style={{ gap: 4, flexShrink: 0 }}>
                            {it.size > 0 && <span className="num stat-sub" style={{ marginRight: 4 }}>{formatBytes(it.size)}</span>}
                            {chunks && (
                              <a
                                className="btn btn-ghost btn-sm"
                                style={{ padding: '2px 7px', fontSize: 11 }}
                                href={mergeHref}
                                title="零落盘流式合并分片下载"
                                onClick={() => notify('info', `正在流式合并下载 ${it.name || it.fileName}...`)}
                              >
                                <Download size={11} /> 合并下载
                              </a>
                            )}
                            <a
                              className="btn btn-ghost btn-sm"
                              style={{ padding: '2px 7px', fontSize: 11 }}
                              href={exportHref}
                              title="导出该条目的全部备份文件 ZIP"
                              onClick={() => notify('info', `正在打包导出 ${it.name || it.fileName}...`)}
                            >
                              <Archive size={11} /> 导出 ZIP
                            </a>
                          </div>
                        </div>
                      );
                    })}
                    {filteredItems.length > showLimit && (
                      <button
                        type="button"
                        className="btn btn-ghost btn-sm"
                        style={{ width: '100%', borderRadius: 0, padding: '9px 11px', background: 'var(--bg-subtle)' }}
                        onClick={() => setShowLimit((n) => n + 80)}
                      >
                        显示更多（剩余 {filteredItems.length - showLimit} 项）
                      </button>
                    )}
                  </div>
                )}
              </>
            )}
          </div>
        </div>

        <div className="drawer-foot">
          <button className="btn btn-sm" onClick={() => onBrowse(snapshot)}>
            <FolderOpen size={13} /> 浏览文件
          </button>
          <button className="btn btn-sm" onClick={() => onVerify(snapshot, false)}>
            <CheckCircle2 size={13} /> 快速校验
          </button>
          <button className="btn btn-sm" onClick={() => onVerify(snapshot, true)}>
            <ShieldCheck size={13} /> 深度 MD5
          </button>
          <a
            className="btn btn-sm"
            href={`/api/v1/backups/zip?accountId=${encodeURIComponent(snapshot.accountId)}&path=${encodeURIComponent(relSnapshotPath(snapshot))}`}
            onClick={() => notify('info', '正在准备流式 ZIP 下载...')}
          >
            <Archive size={13} /> 下载 ZIP
          </a>
          {fuseAvailable && snapshot.kind !== 'album' && (
            <button className="btn btn-sm" onClick={() => onRestore(snapshot)}>
              <Unlock size={13} /> 跨设备还原
            </button>
          )}
          <button
            className="btn btn-danger btn-sm"
            disabled={pinned}
            title={pinned ? '快照已锁定，请先取消锁定' : '移入回收站'}
            onClick={() => onTrash(snapshot)}
          >
            <Trash2 size={13} /> 移入回收站
          </button>
        </div>
      </div>
    </div>
  );
}
