import { useEffect, useState } from 'react';
import { Archive, ArrowLeft, Download, Eye, FileText, Folder, Image as ImageIcon, Search, X } from 'lucide-react';
import { apiFetch, FileEntry, formatBytes, formatRelativeTime } from '../api';

const IMAGE_EXTS = ['.jpg', '.jpeg', '.png', '.webp', '.gif'];
const TEXT_EXTS = ['.xml', '.txt', '.json', '.log', '.md', '.ini', '.cfg', '.csv'];

function getExt(name: string): string {
  const idx = name.lastIndexOf('.');
  return idx >= 0 ? name.slice(idx).toLowerCase() : '';
}

function isPreviewable(name: string): 'image' | 'text' | null {
  const ext = getExt(name);
  if (IMAGE_EXTS.includes(ext)) return 'image';
  if (TEXT_EXTS.includes(ext)) return 'text';
  return null;
}

export function FileBrowserModal({
  context,
  onClose,
}: {
  context: { accountId: string; rootRel: string; title: string } | null;
  onClose: () => void;
}) {
  const [currentRel, setCurrentRel] = useState('');
  const [entries, setEntries] = useState<FileEntry[]>([]);
  const [loading, setLoading] = useState(false);
  const [query, setQuery] = useState('');
  const [previewFile, setPreviewFile] = useState<FileEntry | null>(null);
  const [previewText, setPreviewText] = useState<string>('');
  const [previewErr, setPreviewErr] = useState<string>('');

  const loadDir = async (accountId: string, rel: string) => {
    setLoading(true);
    try {
      const res = await apiFetch<{ entries: FileEntry[] }>(
        `/api/v1/backups/files?accountId=${encodeURIComponent(accountId)}&path=${encodeURIComponent(rel)}`,
      );
      setEntries(res.entries || []);
      setCurrentRel(rel);
      setQuery('');
    } finally {
      setLoading(false);
    }
  };

  useEffect(() => {
    if (!context) return;
    setPreviewFile(null);
    setPreviewText('');
    setPreviewErr('');
    void loadDir(context.accountId, context.rootRel);
  }, [context]);

  useEffect(() => {
    if (!context) return;
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape') onClose();
    };
    window.addEventListener('keydown', onKey);
    return () => window.removeEventListener('keydown', onKey);
  }, [context, onClose]);

  const openPreview = async (f: FileEntry) => {
    if (!context) return;
    const kind = isPreviewable(f.name);
    if (!kind) return;
    setPreviewFile(f);
    setPreviewText('');
    setPreviewErr('');
    if (kind === 'text') {
      try {
        const res = await fetch(
          `/api/v1/backups/preview?accountId=${encodeURIComponent(context.accountId)}&path=${encodeURIComponent(f.relPath)}`,
          { credentials: 'same-origin' },
        );
        if (!res.ok) {
          throw new Error(`预览失败 (${res.status})`);
        }
        const txt = await res.text();
        setPreviewText(txt);
      } catch (e: unknown) {
        setPreviewErr(e instanceof Error ? e.message : '预览失败');
      }
    }
  };

  if (!context) return null;

  const relParts = currentRel.replace(context.rootRel, '').split('/').filter(Boolean);
  const filtered = entries.filter((e) => !query.trim() || e.name.toLowerCase().includes(query.toLowerCase()));
  const previewKind = previewFile ? isPreviewable(previewFile.name) : null;

  return (
    <div className="modal-backdrop" onClick={onClose}>
      <div className="modal" style={{ maxWidth: 960 }} onClick={(e) => e.stopPropagation()} role="dialog" aria-modal="true">
        <div className="row-between" style={{ marginBottom: 12 }}>
          <div>
            <h3 style={{ margin: 0, fontSize: 16, fontWeight: 600 }}>文件浏览 — {context.title}</h3>
            <div className="row" style={{ marginTop: 4, gap: 4, fontSize: 12, color: 'var(--muted)' }}>
              <button
                className="btn-ghost btn-sm"
                style={{ padding: '2px 6px' }}
                onClick={() => void loadDir(context.accountId, context.rootRel)}
              >
                根目录
              </button>
              {relParts.map((part, idx) => {
                const target = `${context.rootRel}/${relParts.slice(0, idx + 1).join('/')}`;
                return (
                  <span key={target} className="row" style={{ gap: 4 }}>
                    <span>/</span>
                    <button
                      className="btn-ghost btn-sm"
                      style={{ padding: '2px 6px' }}
                      onClick={() => void loadDir(context.accountId, target)}
                    >
                      {part}
                    </button>
                  </span>
                );
              })}
            </div>
          </div>
          <div className="row">
            {currentRel !== context.rootRel && (
              <button
                className="btn btn-sm"
                onClick={() => {
                  const parent = currentRel.split('/').slice(0, -1).join('/');
                  void loadDir(context.accountId, parent || context.rootRel);
                }}
              >
                <ArrowLeft size={13} /> 上一级
              </button>
            )}
            <a
              className="btn btn-sm"
              href={`/api/v1/backups/zip?accountId=${encodeURIComponent(context.accountId)}&path=${encodeURIComponent(currentRel)}`}
            >
              <Archive size={13} /> 打包当前目录
            </a>
            <button className="btn btn-ghost btn-icon" onClick={onClose} aria-label="关闭">
              <X size={16} />
            </button>
          </div>
        </div>

        <div className="row" style={{ marginBottom: 10 }}>
          <div style={{ position: 'relative', flex: 1, maxWidth: 280 }}>
            <Search size={13} style={{ position: 'absolute', left: 10, top: 10, color: 'var(--muted)' }} />
            <input
              className="input"
              style={{ paddingLeft: 30, paddingTop: 6, paddingBottom: 6, fontSize: 12.5 }}
              placeholder="筛选当前目录文件名..."
              value={query}
              onChange={(e) => setQuery(e.target.value)}
            />
          </div>
          <span className="stat-sub num">共 {filtered.length} 项</span>
        </div>

        <div className="browser-grid">
          <div className="table-wrap" style={{ border: '1px solid var(--border)', borderRadius: 8, maxHeight: 420, overflowY: 'auto' }}>
            {loading ? (
              <div className="empty-state">加载中...</div>
            ) : filtered.length === 0 ? (
              <div className="empty-state">目录为空或无匹配项。</div>
            ) : (
              <table>
                <thead>
                  <tr>
                    <th>名称</th>
                    <th>大小</th>
                    <th>时间</th>
                    <th style={{ textAlign: 'right' }}>操作</th>
                  </tr>
                </thead>
                <tbody>
                  {filtered.map((f) => {
                    const pKind = !f.isDir ? isPreviewable(f.name) : null;
                    return (
                      <tr key={f.relPath}>
                        <td>
                          {f.isDir ? (
                            <button
                              className="btn-ghost btn-sm"
                              style={{ padding: '2px 6px', fontWeight: 500 }}
                              onClick={() => void loadDir(context.accountId, f.relPath)}
                            >
                              <Folder size={14} style={{ color: 'var(--accent-text)' }} />
                              <span>{f.name}</span>
                            </button>
                          ) : (
                            <span className="row" style={{ gap: 6 }}>
                              {pKind === 'image' ? (
                                <ImageIcon size={14} style={{ color: 'var(--accent-text)', flexShrink: 0 }} />
                              ) : (
                                <FileText size={14} style={{ color: 'var(--muted)', flexShrink: 0 }} />
                              )}
                              <span className="mono" style={{ fontSize: 12.5, wordBreak: 'break-all' }}>{f.name}</span>
                            </span>
                          )}
                        </td>
                        <td className="num stat-sub">{f.isDir ? '—' : formatBytes(f.size)}</td>
                        <td className="stat-sub">{formatRelativeTime(f.modTime)}</td>
                        <td style={{ textAlign: 'right' }}>
                          <div className="row" style={{ justifyContent: 'flex-end', flexWrap: 'nowrap' }}>
                            {pKind && (
                              <button className="btn btn-sm" onClick={() => void openPreview(f)}>
                                <Eye size={12} /> 预览
                              </button>
                            )}
                            {f.isDir ? (
                              <a
                                className="btn btn-sm"
                                href={`/api/v1/backups/zip?accountId=${encodeURIComponent(context.accountId)}&path=${encodeURIComponent(f.relPath)}`}
                              >
                                <Archive size={12} /> ZIP
                              </a>
                            ) : (
                              <a
                                className="btn btn-sm"
                                href={`/api/v1/backups/download?accountId=${encodeURIComponent(context.accountId)}&path=${encodeURIComponent(f.relPath)}`}
                              >
                                <Download size={12} /> 下载
                              </a>
                            )}
                          </div>
                        </td>
                      </tr>
                    );
                  })}
                </tbody>
              </table>
            )}
          </div>

          <div className="preview-pane">
            <div className="row-between" style={{ marginBottom: 8 }}>
              <span style={{ fontSize: 12.5, fontWeight: 600 }}>文件预览</span>
              {previewFile && (
                <span className="mono stat-sub" style={{ fontSize: 11 }}>{formatBytes(previewFile.size)}</span>
              )}
            </div>
            {!previewFile ? (
              <div className="empty-state" style={{ margin: 'auto', padding: 16 }}>
                点击照片或 XML/文本文件旁的「预览」按钮即可在此直接查看。
              </div>
            ) : previewKind === 'image' ? (
              <img
                className="preview-img"
                alt={previewFile.name}
                src={`/api/v1/backups/preview?accountId=${encodeURIComponent(context.accountId)}&path=${encodeURIComponent(previewFile.relPath)}`}
              />
            ) : previewErr ? (
              <div className="stat-sub" style={{ color: 'var(--danger)' }}>{previewErr}</div>
            ) : (
              <pre className="preview-text mono">{previewText || '读取中...'}</pre>
            )}
          </div>
        </div>
      </div>
    </div>
  );
}
