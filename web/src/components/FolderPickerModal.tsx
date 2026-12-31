import { useCallback, useEffect, useState } from 'react';
import { Check, ChevronRight, Folder, FolderPlus, HardDrive, Home, Shield, X } from 'lucide-react';
import { apiFetch } from '../api';

interface StorageBrowseEntry {
  name: string;
  relPath: string;
  isSystemBackup?: boolean;
  usedByAccountId?: string;
  usedByAccountLabel?: string;
}

interface StorageBrowseResponse {
  storageRoot: string;
  currentPath: string;
  rootUsedBy?: string;
  entries: StorageBrowseEntry[];
}

export function FolderPickerModal({
  open,
  currentAccountId,
  initialValue,
  onSelect,
  onClose,
  notify,
}: {
  open: boolean;
  currentAccountId?: string;
  initialValue?: string;
  onSelect: (storageDirName: string) => void;
  onClose: () => void;
  notify: (k: 'ok' | 'err' | 'info', t: string) => void;
}) {
  const [curPath, setCurPath] = useState('');
  const [storageRoot, setStorageRoot] = useState('/storage');
  const [rootUsedBy, setRootUsedBy] = useState('');
  const [entries, setEntries] = useState<StorageBrowseEntry[]>([]);
  const [loading, setLoading] = useState(false);
  const [newFolderName, setNewFolderName] = useState('');
  const [creating, setCreating] = useState(false);
  const [showNew, setShowNew] = useState(false);

  const load = useCallback(async (path: string) => {
    setLoading(true);
    try {
      const res = await apiFetch<StorageBrowseResponse>(
        `/api/v1/storage/browse?path=${encodeURIComponent(path)}`,
      );
      setStorageRoot(res.storageRoot || '/storage');
      setCurPath(res.currentPath || '');
      setRootUsedBy(res.rootUsedBy || '');
      setEntries(res.entries || []);
    } catch (e: unknown) {
      if (path !== '') {
        void load('');
        return;
      }
      notify('err', e instanceof Error ? e.message : '读取存储目录失败');
    } finally {
      setLoading(false);
    }
  }, [notify]);

  useEffect(() => {
    if (!open) return;
    setShowNew(false);
    setNewFolderName('');
    const start = initialValue && initialValue !== '.' ? initialValue : '';
    void load(start);
  }, [open, initialValue, load]);

  useEffect(() => {
    if (!open) return;
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape') onClose();
    };
    window.addEventListener('keydown', onKey);
    return () => window.removeEventListener('keydown', onKey);
  }, [open, onClose]);

  if (!open) return null;

  const breadcrumbs = curPath.split('/').filter(Boolean);
  const currentValue = curPath === '' ? '.' : curPath;
  const currentDisplay =
    curPath === ''
      ? `${storageRoot}（根目录）`
      : `${storageRoot}/${curPath}`;
  const isRootBlocked = curPath === '' && Boolean(rootUsedBy) && initialValue !== '.';

  const createFolder = async () => {
    const name = newFolderName.trim();
    if (!name) return;
    setCreating(true);
    try {
      await apiFetch('/api/v1/storage/mkdir', {
        method: 'POST',
        body: JSON.stringify({ path: curPath, name }),
      });
      setNewFolderName('');
      setShowNew(false);
      await load(curPath);
      notify('ok', `已新建文件夹：${name}`);
    } catch (e: unknown) {
      notify('err', e instanceof Error ? e.message : '新建文件夹失败');
    } finally {
      setCreating(false);
    }
  };

  return (
    <div className="modal-backdrop" style={{ zIndex: 70 }} onClick={onClose}>
      <div className="modal" style={{ maxWidth: 520 }} onClick={(e) => e.stopPropagation()} role="dialog" aria-modal="true">
        <div className="row-between" style={{ marginBottom: 12 }}>
          <div className="row" style={{ gap: 8 }}>
            <HardDrive size={17} style={{ color: 'var(--accent-text)' }} />
            <h3 style={{ margin: 0, fontSize: 17, fontWeight: 700 }}>选择存储文件夹</h3>
          </div>
          <button className="btn btn-ghost btn-icon" onClick={onClose} aria-label="关闭">
            <X size={15} />
          </button>
        </div>

        <div className="row-between" style={{ marginBottom: 10, gap: 8 }}>
          <div className="row" style={{ gap: 3, fontSize: 12.5, minWidth: 0 }}>
            <button
              type="button"
              className="btn btn-ghost btn-sm"
              style={{ padding: '4px 8px' }}
              onClick={() => void load('')}
            >
              <Home size={13} /> 根目录
            </button>
            {breadcrumbs.map((seg, idx) => {
              const target = breadcrumbs.slice(0, idx + 1).join('/');
              return (
                <span key={target} className="row" style={{ gap: 3 }}>
                  <ChevronRight size={12} style={{ color: 'var(--muted)' }} />
                  <button
                    type="button"
                    className="btn btn-ghost btn-sm"
                    style={{ padding: '4px 8px' }}
                    onClick={() => void load(target)}
                  >
                    {seg}
                  </button>
                </span>
              );
            })}
          </div>
          <button type="button" className="btn btn-sm" onClick={() => setShowNew((v) => !v)}>
            <FolderPlus size={13} /> 新建
          </button>
        </div>

        {showNew && (
          <div className="row" style={{ marginBottom: 10, flexWrap: 'nowrap' }}>
            <input
              autoFocus
              className="input"
              placeholder="输入新文件夹名称..."
              value={newFolderName}
              onChange={(e) => setNewFolderName(e.target.value)}
              onKeyDown={(e) => {
                if (e.key === 'Enter') void createFolder();
              }}
            />
            <button type="button" className="btn btn-primary btn-sm" disabled={creating || !newFolderName.trim()} onClick={() => void createFolder()}>
              {creating ? '创建中...' : '创建'}
            </button>
          </div>
        )}

        <div className="picker-list">
          {loading ? (
            <div className="empty-state" style={{ padding: 28 }}>正在读取目录...</div>
          ) : entries.length === 0 ? (
            <div className="empty-state" style={{ padding: 28 }}>此目录暂无子文件夹，可直接选择当前目录或新建子文件夹。</div>
          ) : (
            entries.map((entry) => {
              const usedByOther = Boolean(entry.usedByAccountId) && entry.usedByAccountId !== currentAccountId;
              const disabled = Boolean(entry.isSystemBackup) || usedByOther;
              return (
                <button
                  key={entry.relPath}
                  type="button"
                  className="picker-item"
                  disabled={entry.isSystemBackup}
                  onClick={() => {
                    if (!entry.isSystemBackup) void load(entry.relPath);
                  }}
                >
                  <div className="row" style={{ gap: 9, minWidth: 0 }}>
                    {entry.isSystemBackup ? (
                      <Shield size={15} style={{ color: 'var(--warn)', flexShrink: 0 }} />
                    ) : (
                      <Folder size={15} style={{ color: 'var(--accent-text)', flexShrink: 0 }} />
                    )}
                    <span style={{ fontWeight: 500, overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>
                      {entry.name}
                    </span>
                    {entry.isSystemBackup && <span className="badge badge-warn">系统备份保留</span>}
                    {entry.usedByAccountLabel && (
                      <span className={`badge ${usedByOther ? 'badge-neutral' : 'badge-ok'}`}>
                        {usedByOther ? `已被「${entry.usedByAccountLabel}」使用` : '当前账号'}
                      </span>
                    )}
                  </div>
                  {!disabled && <ChevronRight size={14} style={{ color: 'var(--muted)', flexShrink: 0 }} />}
                </button>
              );
            })
          )}
        </div>

        <div
          style={{
            marginTop: 12,
            padding: '10px 13px',
            borderRadius: 14,
            background: 'var(--bg-subtle)',
            fontSize: 12,
            color: 'var(--text-2)',
          }}
        >
          <div>当前选择：<span className="mono" style={{ color: 'var(--text)' }}>{currentDisplay}</span></div>
          {isRootBlocked && (
            <div style={{ color: 'var(--warn)', marginTop: 4 }}>
              根目录已被「{rootUsedBy}」使用，请进入或新建一个专属子文件夹。
            </div>
          )}
        </div>

        <div className="row" style={{ justifyContent: 'flex-end', marginTop: 14 }}>
          <button type="button" className="btn" onClick={onClose}>取消</button>
          <button
            type="button"
            className="btn btn-primary"
            disabled={isRootBlocked}
            onClick={() => {
              onSelect(currentValue);
              onClose();
            }}
          >
            <Check size={14} /> 选择此文件夹
          </button>
        </div>
      </div>
    </div>
  );
}
