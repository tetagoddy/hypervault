import { useEffect, useRef, useState } from 'react';
import { RefreshCw, X } from 'lucide-react';
import { formatBytes, VerifyReport } from '../api';
import { SegmentedControl } from './SegmentedControl';
import { Switch } from './Switch';

export function VerifyModal({
  open,
  title,
  report,
  loading,
  checkMd5,
  onToggleMode,
  onClose,
}: {
  open: boolean;
  title: string;
  report: VerifyReport | null;
  loading: boolean;
  checkMd5: boolean;
  onToggleMode: (md5: boolean) => void;
  onClose: () => void;
}) {
  const [onlyFailed, setOnlyFailed] = useState(false);
  const onCloseRef = useRef(onClose);
  onCloseRef.current = onClose;

  useEffect(() => {
    if (open) setOnlyFailed(false);
  }, [open]);

  useEffect(() => {
    if (!open) return;
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape') onCloseRef.current();
    };
    window.addEventListener('keydown', onKey);
    return () => window.removeEventListener('keydown', onKey);
  }, [open]);

  if (!open) return null;

  const items = (report?.items || []).filter((it) => !onlyFailed || !it.ok);

  return (
    <div className="modal-backdrop" onClick={onClose}>
      <div className="modal" style={{ maxWidth: 780 }} onClick={(e) => e.stopPropagation()} role="dialog" aria-modal="true">
        <div className="row-between" style={{ marginBottom: 12 }}>
          <div>
            <h3 style={{ margin: 0, fontSize: 17, fontWeight: 700 }}>完整性校验 — {title}</h3>
            <div className="stat-sub" style={{ marginTop: 2 }}>
              {checkMd5 ? '深度 MD5 模式：流式读取并核对全部分片摘要' : '快速模式：核对分片连续性与声明大小'}
            </div>
          </div>
          <button className="btn btn-ghost btn-icon" onClick={onClose} aria-label="关闭">
            <X size={16} />
          </button>
        </div>

        <div className="row-between" style={{ marginBottom: 14 }}>
          <SegmentedControl
            disabled={loading}
            value={checkMd5 ? 'md5' : 'quick'}
            options={[
              { value: 'quick', label: '快速校验' },
              { value: 'md5', label: '深度 MD5' },
            ]}
            onChange={(v) => onToggleMode(v === 'md5')}
          />
          <div className="row" style={{ gap: 14 }}>
            <Switch checked={onlyFailed} onChange={setOnlyFailed} label="仅看异常项" />
            <button className="btn btn-sm" disabled={loading} onClick={() => onToggleMode(checkMd5)}>
              <RefreshCw size={12} className={loading ? 'hv-spin' : ''} /> 重新校验
            </button>
          </div>
        </div>

        {loading || !report ? (
          <div className="empty-state">正在校验备份分片，请稍候...</div>
        ) : (
          <>
            <div className="row" style={{ marginBottom: 12 }}>
              <span className={`badge ${report.status === 'passed' ? 'badge-ok' : report.status === 'warning' ? 'badge-warn' : 'badge-danger'}`}>
                {report.status === 'passed' ? '全部通过' : report.status === 'warning' ? '部分异常' : '校验失败'}
              </span>
              <span className="stat-sub num">
                通过 {report.passedItems} / 共 {report.totalItems} 项 · 总计 {formatBytes(report.totalBytes)}
              </span>
            </div>
            <div className="table-wrap" style={{ border: '1px solid var(--border)', borderRadius: 16, maxHeight: 360, overflowY: 'auto' }}>
              <table>
                <thead>
                  <tr>
                    <th>项目</th>
                    <th>存储形式</th>
                    <th>实际大小</th>
                    <th>结果</th>
                  </tr>
                </thead>
                <tbody>
                  {items.length === 0 ? (
                    <tr>
                      <td colSpan={4} className="empty-state">当前筛选无异常项。</td>
                    </tr>
                  ) : (
                    items.map((it, idx) => (
                      <tr key={`${it.fileName}-${idx}`}>
                        <td>
                          <div style={{ fontWeight: 500 }}>{it.displayName}</div>
                          <div className="mono stat-sub" style={{ fontSize: 11 }}>{it.fileName}</div>
                        </td>
                        <td>
                          {it.mode === 'chunked' ? (
                            <span className="badge badge-neutral">分片 ×{it.chunkCount}</span>
                          ) : it.mode === 'single' ? (
                            <span className="badge badge-neutral">单文件</span>
                          ) : (
                            <span className="badge badge-danger">缺失</span>
                          )}
                        </td>
                        <td className="num">{formatBytes(it.actualBytes)}</td>
                        <td>
                          {it.ok ? (
                            <span className="badge badge-ok">正常</span>
                          ) : (
                            <span className="badge badge-danger">{it.error || '校验不通过'}</span>
                          )}
                        </td>
                      </tr>
                    ))
                  )}
                </tbody>
              </table>
            </div>
          </>
        )}
      </div>
    </div>
  );
}
