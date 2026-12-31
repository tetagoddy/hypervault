import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import {
  Archive,
  ChevronLeft,
  ChevronRight,
  Copy,
  Download,
  Edit3,
  Eye,
  File as FileIcon,
  FileArchive,
  FileCode2,
  FileText,
  Film,
  Folder,
  FolderOpen,
  FolderPlus,
  HardDrive,
  Home,
  Image as ImageIcon,
  Music,
  RefreshCw,
  Search,
  Shield,
  Trash2,
  Upload,
  X,
} from 'lucide-react';
import {
  ApiError,
  apiFetch,
  copyToClipboard,
  DriveRoot,
  FileEntry,
  formatBytes,
  formatExactTime,
  formatRelativeTime,
  Page,
} from '../api';
import { ConfirmModal } from '../components/ConfirmModal';
import { ToastAction } from '../components/Toast';

const IMAGE_EXTS = new Set(['.jpg', '.jpeg', '.png', '.webp', '.gif']);
const VIDEO_EXTS = new Set(['.mp4', '.mov', '.mkv', '.avi', '.webm', '.flv', '.hevc']);
const AUDIO_EXTS = new Set(['.mp3', '.flac', '.wav', '.m4a', '.aac', '.ogg', '.opus']);
const ARCHIVE_EXTS = new Set(['.zip', '.rar', '.7z', '.tar', '.gz', '.bz2', '.xz']);
const CODE_EXTS = new Set(['.json', '.xml', '.yaml', '.yml', '.sh', '.py', '.go', '.ts', '.tsx', '.js', '.jsx', '.css', '.html', '.ini', '.cfg']);
const TEXT_EXTS = new Set([
  '.xml', '.txt', '.json', '.log', '.md', '.ini', '.cfg', '.csv',
  '.yaml', '.yml', '.sh', '.py', '.go', '.ts', '.js', '.css', '.html',
]);

function getExt(name: string): string {
  const idx = name.lastIndexOf('.');
  return idx >= 0 ? name.slice(idx).toLowerCase() : '';
}

function canPreview(entry: FileEntry): 'image' | 'text' | 'pdf' | null {
  if (entry.isDir) return null;
  const ext = getExt(entry.name);
  if (IMAGE_EXTS.has(ext)) return 'image';
  if (TEXT_EXTS.has(ext)) return 'text';
  if (ext === '.pdf') return 'pdf';
  return null;
}

function EntryIcon({ entry }: { entry: FileEntry }) {
  if (entry.isDir) {
    return (
      <span className="file-icon-badge" style={{ background: 'var(--accent-soft)', color: 'var(--accent-text)' }}>
        <Folder size={15} />
      </span>
    );
  }
  const ext = getExt(entry.name);
  if (IMAGE_EXTS.has(ext)) {
    return (
      <span className="file-icon-badge" style={{ background: 'var(--ok-soft)', color: 'var(--ok)' }}>
        <ImageIcon size={15} />
      </span>
    );
  }
  if (VIDEO_EXTS.has(ext)) {
    return (
      <span className="file-icon-badge" style={{ background: 'rgba(139, 92, 246, 0.13)', color: '#8b5cf6' }}>
        <Film size={15} />
      </span>
    );
  }
  if (AUDIO_EXTS.has(ext)) {
    return (
      <span className="file-icon-badge" style={{ background: 'rgba(236, 72, 153, 0.13)', color: '#ec4899' }}>
        <Music size={15} />
      </span>
    );
  }
  if (ARCHIVE_EXTS.has(ext)) {
    return (
      <span className="file-icon-badge" style={{ background: 'var(--warn-soft)', color: 'var(--warn)' }}>
        <FileArchive size={15} />
      </span>
    );
  }
  if (CODE_EXTS.has(ext)) {
    return (
      <span className="file-icon-badge" style={{ background: 'var(--accent-soft)', color: 'var(--accent-text)' }}>
        <FileCode2 size={15} />
      </span>
    );
  }
  if (ext === '.pdf' || ext === '.txt' || ext === '.md' || ext === '.log' || ext === '.csv') {
    return (
      <span className="file-icon-badge" style={{ background: 'var(--mi-orange-soft)', color: 'var(--mi-orange)' }}>
        <FileText size={15} />
      </span>
    );
  }
  return (
    <span className="file-icon-badge" style={{ background: 'var(--bg-subtle)', color: 'var(--muted)' }}>
      <FileIcon size={15} />
    </span>
  );
}

export function DrivePage({
  initialAccountId,
  onRefreshCore,
  onNavigate,
  notify,
}: {
  initialAccountId?: string;
  onRefreshCore?: () => Promise<void>;
  onNavigate?: (p: Page) => void;
  notify: (k: 'ok' | 'err' | 'info', t: string, action?: ToastAction) => void;
}) {
  const [roots, setRoots] = useState<DriveRoot[]>([]);
  const [sharedAvailable, setSharedAvailable] = useState(false);
  const [rootId, setRootId] = useState('');
  const [curPath, setCurPath] = useState('');
  const [entries, setEntries] = useState<FileEntry[]>([]);
  const [hasSystemBackups, setHasSystemBackups] = useState(false);
  const [loading, setLoading] = useState(false);
  const [search, setSearch] = useState('');
  const [sortBy, setSortBy] = useState<'name' | 'size' | 'time'>('name');
  const [sortAsc, setSortAsc] = useState(true);
  const [selected, setSelected] = useState<Set<string>>(new Set());
  const [dragging, setDragging] = useState(false);
  const [uploadState, setUploadState] = useState<{ active: boolean; percent: number; label: string }>({
    active: false,
    percent: 0,
    label: '',
  });

  const [mkdirOpen, setMkdirOpen] = useState(false);
  const [mkdirName, setMkdirName] = useState('');
  const [renameTarget, setRenameTarget] = useState<FileEntry | null>(null);
  const [renameValue, setRenameValue] = useState('');
  const [deleteTarget, setDeleteTarget] = useState<FileEntry | null>(null);
  const [batchDeleteOpen, setBatchDeleteOpen] = useState(false);
  const [previewTarget, setPreviewTarget] = useState<{ entry: FileEntry; kind: 'image' | 'text' | 'pdf'; text?: string; truncated?: boolean } | null>(null);

  const fileInputRef = useRef<HTMLInputElement | null>(null);
  const dragDepthRef = useRef(0);

  const loadRoots = useCallback(async () => {
    try {
      const res = await apiFetch<{ roots: DriveRoot[]; sharedAvailable: boolean }>('/api/v1/drive/roots');
      const list = res.roots || [];
      setRoots(list);
      setSharedAvailable(Boolean(res.sharedAvailable));
      setRootId((prev) => {
        if (initialAccountId) {
          const devMatch = list.find((r) => r.accountId === initialAccountId && r.kind === 'device');
          if (devMatch) return devMatch.id;
          const anyMatch = list.find((r) => r.accountId === initialAccountId);
          if (anyMatch) return anyMatch.id;
        }
        if (prev && list.some((r) => r.id === prev)) return prev;
        return list[0]?.id || '';
      });
    } catch (e: unknown) {
      notify('err', e instanceof Error ? e.message : '加载存储空间失败');
    }
  }, [initialAccountId, notify]);

  const loadList = useCallback(async (rid: string, path: string) => {
    if (!rid) {
      setEntries([]);
      setSelected(new Set());
      return;
    }
    setLoading(true);
    try {
      const res = await apiFetch<{ entries: FileEntry[]; hasSystemBackups?: boolean }>(
        `/api/v1/drive/list?rootId=${encodeURIComponent(rid)}&path=${encodeURIComponent(path)}`,
      );
      setEntries(res.entries || []);
      setHasSystemBackups(Boolean(res.hasSystemBackups));
      setSelected(new Set());
    } catch (e: unknown) {
      if (e instanceof ApiError && e.status === 404 && path !== '') {
        setCurPath('');
        notify('info', '该目录已不存在（可能已在手机端删除），已返回根目录');
        return;
      }
      notify('err', e instanceof Error ? e.message : '读取目录失败');
    } finally {
      setLoading(false);
    }
  }, [notify]);

  useEffect(() => {
    void loadRoots();
  }, [loadRoots]);

  useEffect(() => {
    if (rootId) {
      void loadList(rootId, curPath);
    }
  }, [rootId, curPath, loadList]);

  const activeRoot = roots.find((r) => r.id === rootId) || null;
  const canTrash = Boolean(activeRoot && activeRoot.kind !== 'shared');
  const breadcrumbs = useMemo(() => curPath.split('/').filter(Boolean), [curPath]);

  const filteredEntries = useMemo(() => {
    const q = search.trim().toLowerCase();
    const list = q ? entries.filter((e) => e.name.toLowerCase().includes(q)) : [...entries];
    list.sort((a, b) => {
      if (a.isDir !== b.isDir) return a.isDir ? -1 : 1;
      let cmp = 0;
      if (sortBy === 'size') cmp = a.size - b.size;
      else if (sortBy === 'time') cmp = a.modTime.localeCompare(b.modTime);
      else cmp = a.name.toLowerCase().localeCompare(b.name.toLowerCase());
      return sortAsc ? cmp : -cmp;
    });
    return list;
  }, [entries, search, sortBy, sortAsc]);

  const imageEntries = useMemo(
    () => filteredEntries.filter((e) => !e.isDir && IMAGE_EXTS.has(getExt(e.name))),
    [filteredEntries],
  );
  const currentImgIdx =
    previewTarget?.kind === 'image'
      ? imageEntries.findIndex((e) => e.relPath === previewTarget.entry.relPath)
      : -1;

  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape') {
        setMkdirOpen(false);
        setRenameTarget(null);
        setPreviewTarget(null);
      } else if (previewTarget?.kind === 'image' && imageEntries.length > 1) {
        if (e.key === 'ArrowLeft') {
          const prev = imageEntries[(currentImgIdx - 1 + imageEntries.length) % imageEntries.length];
          setPreviewTarget({ entry: prev, kind: 'image' });
        } else if (e.key === 'ArrowRight') {
          const next = imageEntries[(currentImgIdx + 1) % imageEntries.length];
          setPreviewTarget({ entry: next, kind: 'image' });
        }
      }
    };
    window.addEventListener('keydown', onKey);
    return () => window.removeEventListener('keydown', onKey);
  }, [previewTarget, imageEntries, currentImgIdx]);

  const uploadFiles = (fileList: FileList | File[]) => {
    const files = Array.from(fileList);
    if (!files.length || !rootId) return;
    const form = new FormData();
    files.forEach((f) => form.append('files', f));
    const url = `/api/v1/drive/upload?rootId=${encodeURIComponent(rootId)}&path=${encodeURIComponent(curPath)}`;

    setUploadState({
      active: true,
      percent: 0,
      label: files.length === 1 ? files[0].name : `${files.length} 个文件`,
    });

    const xhr = new XMLHttpRequest();
    xhr.open('POST', url, true);
    xhr.withCredentials = true;
    xhr.upload.onprogress = (ev) => {
      if (ev.lengthComputable) {
        setUploadState((prev) => ({ ...prev, percent: Math.round((ev.loaded / ev.total) * 100) }));
      }
    };
    xhr.onload = () => {
      setUploadState({ active: false, percent: 0, label: '' });
      if (xhr.status >= 200 && xhr.status < 300) {
        notify('ok', `已上传 ${files.length} 个文件`);
        void Promise.all([loadRoots(), loadList(rootId, curPath)]);
      } else {
        let msg = `上传失败 (${xhr.status})`;
        try {
          const parsed = JSON.parse(xhr.responseText);
          if (parsed?.error) msg = parsed.error;
        } catch {
          // ignore
        }
        notify('err', msg);
      }
    };
    xhr.onerror = () => {
      setUploadState({ active: false, percent: 0, label: '' });
      notify('err', '网络中断，上传失败');
    };
    xhr.send(form);
  };

  const openPreview = async (entry: FileEntry) => {
    const kind = canPreview(entry);
    if (!kind) return;
    if (kind === 'image' && entry.size > 25 * 1024 * 1024) {
      notify('err', '图片超过 25 MB 预览限制，请直接下载查看');
      return;
    }
    if (kind === 'pdf' && entry.size > 50 * 1024 * 1024) {
      notify('err', 'PDF 超过 50 MB 预览限制，请直接下载查看');
      return;
    }
    if (kind === 'text') {
      try {
        const res = await fetch(
          `/api/v1/drive/preview?rootId=${encodeURIComponent(rootId)}&path=${encodeURIComponent(entry.relPath)}`,
          { credentials: 'same-origin' },
        );
        if (!res.ok) {
          let msg = '无法预览该文件';
          try {
            const j = await res.json();
            if (j?.error) msg = j.error;
          } catch {
            // ignore non-json body
          }
          notify('err', msg);
          return;
        }
        const truncated = res.headers.get('X-Preview-Truncated') === 'true';
        const text = await res.text();
        setPreviewTarget({ entry, kind, text, truncated });
      } catch {
        notify('err', '预览加载失败');
      }
      return;
    }
    setPreviewTarget({ entry, kind });
  };

  const [initBusy, setInitBusy] = useState(false);

  const initCommonFolders = async () => {
    if (!rootId) return;
    const defaults = ['文档', '照片', '视频', '传输'];
    setInitBusy(true);
    let created = 0;
    try {
      for (const name of defaults) {
        try {
          await apiFetch('/api/v1/drive/mkdir', {
            method: 'POST',
            body: JSON.stringify({ rootId, path: '', name }),
          });
          created++;
        } catch {
          // ignore if already exists
        }
      }
      await loadList(rootId, curPath);
      notify('ok', created > 0 ? `已创建 ${created} 个常用文件夹，手机端下拉刷新即可看到` : '常用文件夹已存在');
    } finally {
      setInitBusy(false);
    }
  };

  const handleMkdir = async () => {
    const name = mkdirName.trim();
    if (!name || !rootId) return;
    try {
      await apiFetch('/api/v1/drive/mkdir', {
        method: 'POST',
        body: JSON.stringify({ rootId, path: curPath, name }),
      });
      setMkdirOpen(false);
      setMkdirName('');
      await loadList(rootId, curPath);
      notify('ok', `已新建文件夹：${name}`);
    } catch (e: unknown) {
      notify('err', e instanceof Error ? e.message : '新建文件夹失败');
    }
  };

  const handleRename = async () => {
    const newName = renameValue.trim();
    if (!renameTarget || !newName || !rootId) return;
    try {
      await apiFetch('/api/v1/drive/rename', {
        method: 'POST',
        body: JSON.stringify({ rootId, path: renameTarget.relPath, newName }),
      });
      setRenameTarget(null);
      await loadList(rootId, curPath);
      notify('ok', '已重命名');
    } catch (e: unknown) {
      notify('err', e instanceof Error ? e.message : '重命名失败');
    }
  };

  const handleDelete = async (permanent: boolean) => {
    if (!deleteTarget || !rootId) return;
    const targetName = deleteTarget.name;
    try {
      const res = await apiFetch<{ ok: boolean; trashed?: boolean; trashId?: string; accountId?: string }>(
        `/api/v1/drive/item?rootId=${encodeURIComponent(rootId)}&path=${encodeURIComponent(deleteTarget.relPath)}&permanent=${permanent ? 'true' : 'false'}`,
        { method: 'DELETE' },
      );
      setDeleteTarget(null);
      await Promise.all([loadRoots(), loadList(rootId, curPath), onRefreshCore?.()]);
      if (res.trashed && res.trashId && res.accountId) {
        const trashId = res.trashId;
        const accountId = res.accountId;
        notify('ok', `已将「${targetName}」移入回收站`, {
          label: '撤销',
          onClick: async () => {
            try {
              await apiFetch('/api/v1/trash/restore', {
                method: 'POST',
                body: JSON.stringify({ accountId, trashId }),
              });
              await Promise.all([loadRoots(), loadList(rootId, curPath), onRefreshCore?.()]);
              notify('ok', `已还原「${targetName}」`);
            } catch (e: unknown) {
              notify('err', e instanceof Error ? e.message : '撤销失败');
            }
          },
        });
      } else {
        notify('ok', `已永久删除「${targetName}」`);
      }
    } catch (e: unknown) {
      notify('err', e instanceof Error ? e.message : '删除失败');
    }
  };

  const handleBatchDelete = async (permanent: boolean) => {
    const paths = Array.from(selected);
    if (!paths.length || !rootId) return;
    try {
      const res = await apiFetch<{
        ok: boolean;
        deleted: number;
        trashed?: boolean;
        trashedItems?: { trashId: string; accountId: string; name: string }[];
        errors?: string[];
      }>('/api/v1/drive/batch-delete', {
        method: 'POST',
        body: JSON.stringify({ rootId, paths, permanent }),
      });
      setBatchDeleteOpen(false);
      await Promise.all([loadRoots(), loadList(rootId, curPath), onRefreshCore?.()]);
      if (res.errors?.length) {
        notify('err', `已处理 ${res.deleted} 项，失败 ${res.errors.length} 项：${res.errors[0]}`);
      } else if (res.trashed && res.trashedItems?.length) {
        const refs = res.trashedItems;
        notify('ok', `已将 ${res.deleted} 项移入回收站`, {
          label: '撤销',
          onClick: async () => {
            for (const ref of refs) {
              await apiFetch('/api/v1/trash/restore', {
                method: 'POST',
                body: JSON.stringify({ accountId: ref.accountId, trashId: ref.trashId }),
              }).catch(() => {});
            }
            await Promise.all([loadRoots(), loadList(rootId, curPath), onRefreshCore?.()]);
            notify('ok', `已还原 ${refs.length} 项`);
          },
        });
      } else {
        notify('ok', `已永久删除 ${res.deleted} 项`);
      }
    } catch (e: unknown) {
      notify('err', e instanceof Error ? e.message : '批量删除失败');
    }
  };

  const toggleSelectAll = () => {
    if (selected.size === filteredEntries.length && filteredEntries.length > 0) {
      setSelected(new Set());
    } else {
      setSelected(new Set(filteredEntries.map((e) => e.relPath)));
    }
  };

  const toggleSelect = (relPath: string) => {
    setSelected((prev) => {
      const next = new Set(prev);
      if (next.has(relPath)) next.delete(relPath);
      else next.add(relPath);
      return next;
    });
  };

  const usedPct =
    activeRoot && activeRoot.totalBytes > 0
      ? Math.min(100, Math.round(((activeRoot.totalBytes - activeRoot.freeBytes) / activeRoot.totalBytes) * 100))
      : 0;

  return (
    <div
      className="hv-page"
      onDragEnter={(e) => {
        e.preventDefault();
        if (rootId) {
          dragDepthRef.current++;
          setDragging(true);
        }
      }}
      onDragOver={(e) => {
        e.preventDefault();
      }}
      onDragLeave={(e) => {
        e.preventDefault();
        dragDepthRef.current = Math.max(0, dragDepthRef.current - 1);
        if (dragDepthRef.current === 0) setDragging(false);
      }}
      onDrop={(e) => {
        e.preventDefault();
        dragDepthRef.current = 0;
        setDragging(false);
        if (e.dataTransfer.files?.length) uploadFiles(e.dataTransfer.files);
      }}
    >
      <div className="page-header">
        <div>
          <h1 className="page-title">文件空间</h1>
          <p className="page-desc">与手机「文件管理 · 智能存储」实时双向互通，删除默认进入回收站。</p>
        </div>
        <div className="row">
          <button className="btn" onClick={() => setMkdirOpen(true)} disabled={!rootId}>
            <FolderPlus size={15} /> 新建文件夹
          </button>
          <button className="btn btn-primary" onClick={() => fileInputRef.current?.click()} disabled={!rootId || uploadState.active}>
            <Upload size={15} /> 上传文件
          </button>
          <input
            ref={fileInputRef}
            type="file"
            multiple
            style={{ display: 'none' }}
            onChange={(e) => {
              if (e.target.files?.length) uploadFiles(e.target.files);
              e.target.value = '';
            }}
          />
        </div>
      </div>

      {roots.length === 0 ? (
        <div className="card empty-box">
          <span className="empty-icon"><FolderOpen size={24} /></span>
          <div style={{ fontSize: 15, fontWeight: 600 }}>还没有可用的文件空间</div>
          <div className="stat-sub">请先前往「小米账号」添加账号槽位，或在 Docker 中挂载 <span className="mono">/share</span>。</div>
          {onNavigate && (
            <button className="btn btn-primary btn-sm" style={{ marginTop: 6 }} onClick={() => onNavigate('accounts')}>
              前往小米账号
            </button>
          )}
        </div>
      ) : (
        <>
          {roots.length > 1 && (
            <div className="row" style={{ marginBottom: 12, gap: 8 }}>
              {roots.map((r) => (
                <button
                  key={r.id}
                  className={`btn btn-sm ${r.id === rootId ? 'btn-primary' : ''}`}
                  style={{ borderRadius: 999 }}
                  onClick={() => {
                    setRootId(r.id);
                    setCurPath('');
                    setSearch('');
                  }}
                >
                  <HardDrive size={13} />
                  <span>{r.name}</span>
                  {r.totalBytes > 0 && <span className="num" style={{ opacity: 0.8 }}>剩余 {formatBytes(r.freeBytes)}</span>}
                </button>
              ))}
            </div>
          )}

          {activeRoot && (
            <div className="card card-compact" style={{ marginBottom: 12 }}>
              <div className="row-between" style={{ gap: 12 }}>
                <div style={{ minWidth: 0, display: 'grid', gap: 4, flex: 1 }}>
                  <div className="row" style={{ gap: 8, fontSize: 12.5 }}>
                    {activeRoot.phoneSynced ? (
                      <span className="badge badge-ok">手机文件管理实时互通</span>
                    ) : (
                      <span className="badge badge-neutral">
                        {activeRoot.kind === 'shared' ? '宿主机共享卷' : '账号独立 Files/'}
                      </span>
                    )}
                    <span className="mono" style={{ color: 'var(--text-2)', wordBreak: 'break-all' }}>{activeRoot.smbHint}</span>
                  </div>
                  <div className="stat-sub" style={{ fontSize: 11.5 }}>
                    {activeRoot.nasPath && (
                      <>
                        存储路径 <span className="mono">{activeRoot.nasPath}</span>
                      </>
                    )}
                    {activeRoot.totalBytes > 0 && (
                      <>
                        {' · 剩余 '}
                        <strong className="num" style={{ color: 'var(--text-2)' }}>{formatBytes(activeRoot.freeBytes)}</strong>
                        {' / '}
                        <span className="num">{formatBytes(activeRoot.totalBytes)}</span>
                      </>
                    )}
                    {!sharedAvailable && ' · 可选挂载 /share 共享更多 NAS 目录'}
                  </div>
                  {activeRoot.totalBytes > 0 && (
                    <div className="storage-bar" style={{ maxWidth: 320 }}>
                      <div className="storage-bar-fill" style={{ width: `${usedPct}%` }} />
                    </div>
                  )}
                </div>
                <div className="row" style={{ gap: 6, flexShrink: 0 }}>
                  {hasSystemBackups && onNavigate && (
                    <button className="btn btn-sm" onClick={() => onNavigate('backups')}>
                      <Shield size={12} style={{ color: 'var(--accent-text)' }} /> 系统备份 backups/
                    </button>
                  )}
                  <button
                    className="btn btn-ghost btn-sm"
                    onClick={async () => {
                      const ok = await copyToClipboard(activeRoot.smbHint);
                      notify(ok ? 'ok' : 'err', ok ? '已复制 SMB 路径' : '复制失败');
                    }}
                  >
                    <Copy size={12} /> 复制 SMB
                  </button>
                </div>
              </div>
            </div>
          )}

          {uploadState.active && (
            <div className="card card-compact" style={{ marginBottom: 12 }}>
              <div className="row-between" style={{ marginBottom: 6, fontSize: 13 }}>
                <span>正在上传：{uploadState.label}</span>
                <span className="num">{uploadState.percent}%</span>
              </div>
              <div style={{ height: 6, borderRadius: 999, background: 'var(--bg-subtle)', overflow: 'hidden' }}>
                <div
                  style={{
                    height: '100%',
                    width: `${uploadState.percent}%`,
                    background: 'var(--accent)',
                    transition: 'width 120ms linear',
                  }}
                />
              </div>
            </div>
          )}

          <div
            className="card"
            style={dragging ? { outline: '2px dashed var(--accent)', outlineOffset: 2 } : undefined}
          >
            <div className="row-between" style={{ marginBottom: 12, gap: 10 }}>
              <div className="row" style={{ gap: 4, fontSize: 13 }}>
                <button className="btn btn-ghost btn-sm" style={{ padding: '4px 8px' }} onClick={() => setCurPath('')}>
                  <Home size={13} /> 根目录
                </button>
                {breadcrumbs.map((seg, idx) => {
                  const targetPath = breadcrumbs.slice(0, idx + 1).join('/');
                  return (
                    <span key={targetPath} className="row" style={{ gap: 4 }}>
                      <ChevronRight size={13} style={{ color: 'var(--muted)' }} />
                      <button className="btn btn-ghost btn-sm" style={{ padding: '4px 8px' }} onClick={() => setCurPath(targetPath)}>
                        {seg}
                      </button>
                    </span>
                  );
                })}
              </div>

              <div className="row" style={{ gap: 8 }}>
                <div style={{ position: 'relative', width: 185 }}>
                  <Search size={13} style={{ position: 'absolute', left: 10, top: 9, color: 'var(--muted)' }} />
                  <input
                    className="input"
                    style={{ paddingLeft: 29, paddingTop: 5, paddingBottom: 5, fontSize: 12.5 }}
                    placeholder="筛选当前目录..."
                    value={search}
                    onChange={(e) => setSearch(e.target.value)}
                  />
                </div>
                <select
                  className="select"
                  style={{ width: 108, padding: '5px 10px', fontSize: 12.5 }}
                  value={sortBy}
                  onChange={(e) => setSortBy(e.target.value as 'name' | 'size' | 'time')}
                >
                  <option value="name">按名称</option>
                  <option value="time">按时间</option>
                  <option value="size">按大小</option>
                </select>
                <button
                  className="btn btn-ghost btn-sm"
                  style={{ padding: '5px 8px' }}
                  title={sortAsc ? '当前升序' : '当前降序'}
                  onClick={() => setSortAsc((v) => !v)}
                >
                  {sortAsc ? '↑' : '↓'}
                </button>
                <button
                  className="btn btn-ghost btn-icon"
                  onClick={() => void Promise.all([loadRoots(), loadList(rootId, curPath)])}
                  title="刷新目录"
                  aria-label="刷新目录"
                >
                  <RefreshCw size={14} className={loading ? 'hv-spin' : ''} />
                </button>
              </div>
            </div>

            {selected.size > 0 && (
              <div className="batch-bar">
                <span>已选择 <strong className="num">{selected.size}</strong> 项</span>
                <div className="row" style={{ gap: 6 }}>
                  <button className="btn btn-danger btn-sm" onClick={() => setBatchDeleteOpen(true)}>
                    <Trash2 size={13} /> {canTrash ? '移入回收站' : '删除所选'}
                  </button>
                  <button className="btn btn-ghost btn-sm" onClick={() => setSelected(new Set())}>
                    取消选择
                  </button>
                </div>
              </div>
            )}

            {dragging && (
              <div className="banner banner-accent" style={{ marginBottom: 12, justifyContent: 'center' }}>
                松开鼠标即可上传文件到当前目录
              </div>
            )}

            {loading ? (
              <div className="empty-state" style={{ padding: 32 }}>正在读取目录...</div>
            ) : filteredEntries.length === 0 ? (
              <div className="empty-box">
                <span className="empty-icon"><FolderOpen size={24} /></span>
                <div style={{ fontSize: 14, fontWeight: 600 }}>
                  {search ? '没有匹配的文件或文件夹' : '当前目录为空'}
                </div>
                <div className="stat-sub">
                  {search
                    ? '尝试清空搜索关键词后再试。'
                    : '可拖入文件、点击右上角上传，或在手机「文件管理 · 智能存储」中直接存入文件。'}
                </div>
                {!search && curPath === '' && activeRoot?.kind === 'device' && (
                  <button className="btn btn-primary btn-sm" style={{ marginTop: 6 }} disabled={initBusy} onClick={() => void initCommonFolders()}>
                    <FolderPlus size={14} /> {initBusy ? '创建中...' : '一键初始化常用目录（文档 / 照片 / 视频 / 传输）'}
                  </button>
                )}
              </div>
            ) : (
              <div className="table-wrap">
                <table>
                  <thead>
                    <tr>
                      <th style={{ width: 34 }}>
                        <input
                          type="checkbox"
                          checked={filteredEntries.length > 0 && selected.size === filteredEntries.length}
                          onChange={toggleSelectAll}
                          aria-label="全选"
                        />
                      </th>
                      <th>名称</th>
                      <th>大小</th>
                      <th>修改时间</th>
                      <th style={{ textAlign: 'right' }}>操作</th>
                    </tr>
                  </thead>
                  <tbody>
                    {filteredEntries.map((entry) => {
                      const prevKind = canPreview(entry);
                      const dlHref = `/api/v1/drive/download?rootId=${encodeURIComponent(rootId)}&path=${encodeURIComponent(entry.relPath)}`;
                      const isChecked = selected.has(entry.relPath);
                      return (
                        <tr
                          key={entry.relPath}
                          className={entry.isDir || prevKind ? 'clickable' : undefined}
                          style={isChecked ? { background: 'var(--accent-soft)' } : undefined}
                          onClick={() => {
                            if (entry.isDir) {
                              setCurPath(entry.relPath);
                              setSearch('');
                            } else if (prevKind) {
                              void openPreview(entry);
                            }
                          }}
                        >
                          <td onClick={(e) => e.stopPropagation()}>
                            <input
                              type="checkbox"
                              checked={isChecked}
                              onChange={() => toggleSelect(entry.relPath)}
                              aria-label={`选择 ${entry.name}`}
                            />
                          </td>
                          <td>
                            <div className="row" style={{ gap: 10, flexWrap: 'nowrap', minWidth: 0 }}>
                              <EntryIcon entry={entry} />
                              <span style={{ fontWeight: 500, overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>
                                {entry.name}
                              </span>
                            </div>
                          </td>
                          <td className="num stat-sub">{entry.isDir ? '文件夹' : formatBytes(entry.size)}</td>
                          <td className="stat-sub" title={formatExactTime(entry.modTime)}>{formatRelativeTime(entry.modTime)}</td>
                          <td onClick={(e) => e.stopPropagation()}>
                            <div className="row" style={{ justifyContent: 'flex-end', gap: 3, flexWrap: 'nowrap' }}>
                              {prevKind && (
                                <button className="btn btn-ghost btn-icon" title="在线预览" onClick={() => void openPreview(entry)}>
                                  <Eye size={14} />
                                </button>
                              )}
                              <a
                                className="btn btn-ghost btn-icon"
                                href={dlHref}
                                title={entry.isDir ? '打包下载 ZIP' : '下载'}
                              >
                                {entry.isDir ? <Archive size={14} /> : <Download size={14} />}
                              </a>
                              <button
                                className="btn btn-ghost btn-icon"
                                title="重命名"
                                onClick={() => {
                                  setRenameTarget(entry);
                                  setRenameValue(entry.name);
                                }}
                              >
                                <Edit3 size={14} />
                              </button>
                              <button
                                className="btn btn-ghost btn-icon"
                                title={canTrash ? '移入回收站' : '删除'}
                                style={{ color: 'var(--danger)' }}
                                onClick={() => setDeleteTarget(entry)}
                              >
                                <Trash2 size={14} />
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
        </>
      )}

      {mkdirOpen && (
        <div className="modal-backdrop" onClick={() => setMkdirOpen(false)}>
          <div className="modal" style={{ maxWidth: 400 }} onClick={(e) => e.stopPropagation()} role="dialog" aria-modal="true">
            <div className="row-between" style={{ marginBottom: 12 }}>
              <h3 style={{ margin: 0, fontSize: 16, fontWeight: 700 }}>新建文件夹</h3>
              <button className="btn btn-ghost btn-icon" onClick={() => setMkdirOpen(false)} aria-label="关闭">
                <X size={15} />
              </button>
            </div>
            <div className="field">
              <label>文件夹名称</label>
              <input
                autoFocus
                className="input"
                value={mkdirName}
                onChange={(e) => setMkdirName(e.target.value)}
                placeholder="例如：文档、照片、资料"
                onKeyDown={(e) => {
                  if (e.key === 'Enter') void handleMkdir();
                }}
              />
            </div>
            <div className="row" style={{ justifyContent: 'flex-end' }}>
              <button className="btn" onClick={() => setMkdirOpen(false)}>取消</button>
              <button className="btn btn-primary" disabled={!mkdirName.trim()} onClick={() => void handleMkdir()}>创建</button>
            </div>
          </div>
        </div>
      )}

      {renameTarget && (
        <div className="modal-backdrop" onClick={() => setRenameTarget(null)}>
          <div className="modal" style={{ maxWidth: 400 }} onClick={(e) => e.stopPropagation()} role="dialog" aria-modal="true">
            <div className="row-between" style={{ marginBottom: 12 }}>
              <h3 style={{ margin: 0, fontSize: 16, fontWeight: 700 }}>重命名</h3>
              <button className="btn btn-ghost btn-icon" onClick={() => setRenameTarget(null)} aria-label="关闭">
                <X size={15} />
              </button>
            </div>
            <div className="field">
              <label>新名称</label>
              <input
                autoFocus
                className="input"
                value={renameValue}
                onChange={(e) => setRenameValue(e.target.value)}
                onKeyDown={(e) => {
                  if (e.key === 'Enter') void handleRename();
                }}
              />
            </div>
            <div className="row" style={{ justifyContent: 'flex-end' }}>
              <button className="btn" onClick={() => setRenameTarget(null)}>取消</button>
              <button className="btn btn-primary" disabled={!renameValue.trim()} onClick={() => void handleRename()}>保存</button>
            </div>
          </div>
        </div>
      )}

      {previewTarget && (
        <div className="modal-backdrop" onClick={() => setPreviewTarget(null)}>
          <div
            className="modal"
            style={{ maxWidth: previewTarget.kind === 'pdf' ? 920 : 840, width: '92vw', maxHeight: '88vh', display: 'flex', flexDirection: 'column' }}
            onClick={(e) => e.stopPropagation()}
            role="dialog"
            aria-modal="true"
          >
            <div className="row-between" style={{ marginBottom: 10 }}>
              <div className="row" style={{ gap: 8, minWidth: 0 }}>
                <strong style={{ fontSize: 15, overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>
                  {previewTarget.entry.name}
                </strong>
                {previewTarget.kind === 'image' && imageEntries.length > 1 && currentImgIdx >= 0 && (
                  <span className="badge badge-neutral num">{currentImgIdx + 1} / {imageEntries.length}</span>
                )}
              </div>
              <div className="row" style={{ gap: 6, flexShrink: 0 }}>
                {previewTarget.kind === 'image' && imageEntries.length > 1 && (
                  <>
                    <button
                      className="btn btn-ghost btn-icon"
                      title="上一张 (←)"
                      onClick={() => {
                        const prev = imageEntries[(currentImgIdx - 1 + imageEntries.length) % imageEntries.length];
                        setPreviewTarget({ entry: prev, kind: 'image' });
                      }}
                    >
                      <ChevronLeft size={16} />
                    </button>
                    <button
                      className="btn btn-ghost btn-icon"
                      title="下一张 (→)"
                      onClick={() => {
                        const next = imageEntries[(currentImgIdx + 1) % imageEntries.length];
                        setPreviewTarget({ entry: next, kind: 'image' });
                      }}
                    >
                      <ChevronRight size={16} />
                    </button>
                  </>
                )}
                <a
                  className="btn btn-sm"
                  href={`/api/v1/drive/download?rootId=${encodeURIComponent(rootId)}&path=${encodeURIComponent(previewTarget.entry.relPath)}`}
                >
                  <Download size={13} /> 下载
                </a>
                <button className="btn btn-ghost btn-icon" onClick={() => setPreviewTarget(null)} aria-label="关闭预览">
                  <X size={15} />
                </button>
              </div>
            </div>
            <div style={{ flex: 1, minHeight: 240, overflow: 'auto', borderRadius: 12, background: 'var(--bg-subtle)' }}>
              {previewTarget.kind === 'image' && (
                <img
                  src={`/api/v1/drive/preview?rootId=${encodeURIComponent(rootId)}&path=${encodeURIComponent(previewTarget.entry.relPath)}`}
                  alt={previewTarget.entry.name}
                  style={{ display: 'block', maxWidth: '100%', maxHeight: '72vh', margin: '0 auto' }}
                />
              )}
              {previewTarget.kind === 'pdf' && (
                <iframe
                  title={previewTarget.entry.name}
                  src={`/api/v1/drive/preview?rootId=${encodeURIComponent(rootId)}&path=${encodeURIComponent(previewTarget.entry.relPath)}`}
                  style={{ width: '100%', height: '72vh', border: 0 }}
                />
              )}
              {previewTarget.kind === 'text' && (
                <>
                  {previewTarget.truncated && (
                    <div className="banner banner-warn" style={{ borderRadius: 0, marginBottom: 0 }}>
                      <span>文件超过 512 KB，仅展示前 512 KB 内容，如需完整查看请点击右上角下载。</span>
                    </div>
                  )}
                  <pre className="mono" style={{ margin: 0, padding: 14, fontSize: 12.5, whiteSpace: 'pre-wrap', wordBreak: 'break-word' }}>
                    {previewTarget.text || ''}
                  </pre>
                </>
              )}
            </div>
          </div>
        </div>
      )}

      <ConfirmModal
        open={Boolean(deleteTarget)}
        title={canTrash ? '移入回收站' : '确认永久删除'}
        message={
          deleteTarget
            ? canTrash
              ? `确认将「${deleteTarget.name}」${deleteTarget.isDir ? '及其下所有内容' : ''}移入回收站？稍后可在「回收站」一键还原。`
              : `确认永久删除「${deleteTarget.name}」${deleteTarget.isDir ? '及其下所有内容' : ''}？宿主机共享卷不经过回收站，此操作不可撤销。`
            : ''
        }
        confirmText={canTrash ? '移入回收站' : '永久删除'}
        danger
        checkboxLabel={canTrash ? '跳过回收站，直接永久删除' : undefined}
        defaultChecked={false}
        onCancel={() => setDeleteTarget(null)}
        onConfirm={handleDelete}
      />

      <ConfirmModal
        open={batchDeleteOpen}
        title={canTrash ? '批量移入回收站' : '批量永久删除'}
        message={
          canTrash
            ? `确认将选中的 ${selected.size} 项移入回收站？稍后可在「回收站」一键还原。`
            : `确认永久删除选中的 ${selected.size} 项？此操作不可撤销。`
        }
        confirmText={canTrash ? '批量移入回收站' : '批量永久删除'}
        danger
        checkboxLabel={canTrash ? '跳过回收站，直接永久删除' : undefined}
        defaultChecked={false}
        onCancel={() => setBatchDeleteOpen(false)}
        onConfirm={handleBatchDelete}
      />
    </div>
  );
}
