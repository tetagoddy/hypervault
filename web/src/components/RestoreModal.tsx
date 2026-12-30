import { useEffect, useRef, useState } from 'react';
import { X } from 'lucide-react';
import { AccountView, apiFetch, relSnapshotPath, Snapshot } from '../api';

export function RestoreModal({
  snapshot,
  accounts,
  snapshots,
  onSuccess,
  onClose,
  notify,
}: {
  snapshot: Snapshot | null;
  accounts: AccountView[];
  snapshots: Snapshot[];
  onSuccess: () => Promise<void>;
  onClose: () => void;
  notify: (k: 'ok' | 'err' | 'info', t: string) => void;
}) {
  const [targetDevId, setTargetDevId] = useState('');
  const [busy, setBusy] = useState(false);

  const onCloseRef = useRef(onClose);
  onCloseRef.current = onClose;
  const busyRef = useRef(busy);
  busyRef.current = busy;

  const snapshotId = snapshot?.id;

  useEffect(() => {
    if (!snapshotId) return;
    setTargetDevId('');
    setBusy(false);
  }, [snapshotId]);

  useEffect(() => {
    if (!snapshotId) return;
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape' && !busyRef.current) onCloseRef.current();
    };
    window.addEventListener('keydown', onKey);
    return () => window.removeEventListener('keydown', onKey);
  }, [snapshotId]);

  if (!snapshot) return null;

  // Collect known devices under same account (peers + existing backup snapshots) excluding source device
  const candidates = new Map<string, string>();
  const acct = accounts.find((a) => a.id === snapshot.accountId);
  for (const p of acct?.peers || []) {
    if (p.deviceId && p.deviceId !== snapshot.deviceId) {
      candidates.set(p.deviceId, p.marketName || p.name || p.model || p.deviceId);
    }
  }
  for (const s of snapshots) {
    if (s.accountId === snapshot.accountId && s.deviceId && s.deviceId !== snapshot.deviceId && !candidates.has(s.deviceId)) {
      candidates.set(s.deviceId, s.deviceName || s.deviceId);
    }
  }

  return (
    <div className="modal-backdrop" onClick={() => !busy && onClose()}>
      <div className="modal" style={{ maxWidth: 460 }} onClick={(e) => e.stopPropagation()} role="dialog" aria-modal="true">
        <div className="row-between" style={{ marginBottom: 10 }}>
          <h3 style={{ margin: 0, fontSize: 17, fontWeight: 700 }}>挂载只读跨设备还原</h3>
          <button className="btn btn-ghost btn-icon" disabled={busy} onClick={onClose} aria-label="关闭">
            <X size={16} />
          </button>
        </div>
        <p className="stat-sub" style={{ margin: '0 0 14px', lineHeight: 1.5 }}>
          将 <strong style={{ color: 'var(--text)' }}>{snapshot.deviceName}</strong> 的快照（<span className="mono">{snapshot.name}</span>）以只读方式映射给目标新手机，不复制或破坏原始备份文件。
        </p>

        {candidates.size > 0 && (
          <div className="field">
            <label>从同账号已知设备中选择</label>
            <div className="row">
              {Array.from(candidates.entries()).map(([devId, label]) => (
                <button
                  key={devId}
                  type="button"
                  className={`btn btn-sm ${targetDevId === devId ? 'btn-primary' : ''}`}
                  onClick={() => setTargetDevId(devId)}
                >
                  {label} <span className="mono" style={{ opacity: 0.75 }}>{devId.slice(0, 6)}</span>
                </button>
              ))}
            </div>
          </div>
        )}

        <div className="field">
          <label>目标新手机 Device ID</label>
          <input
            className="input mono"
            value={targetDevId}
            onChange={(e) => setTargetDevId(e.target.value)}
            placeholder="例如 54efc73974a2（可在新手机在线卡片查看）"
          />
        </div>

        <div className="row" style={{ justifyContent: 'flex-end' }}>
          <button className="btn" disabled={busy} onClick={onClose}>
            取消
          </button>
          <button
            className="btn btn-primary"
            disabled={busy || !targetDevId.trim()}
            onClick={async () => {
              setBusy(true);
              try {
                await apiFetch('/api/v1/restore', {
                  method: 'POST',
                  body: JSON.stringify({
                    accountId: snapshot.accountId,
                    sourcePath: relSnapshotPath(snapshot),
                    sourceDeviceId: snapshot.deviceId,
                    targetDeviceId: targetDevId.trim(),
                    snapshotName: snapshot.name,
                  }),
                });
                await onSuccess();
                onClose();
                notify('ok', '只读跨设备还原视图已挂载，可在新手机智能存储中恢复');
              } catch (e: unknown) {
                notify('err', e instanceof Error ? e.message : '挂载失败');
              } finally {
                setBusy(false);
              }
            }}
          >
            {busy ? '挂载中...' : '确认挂载'}
          </button>
        </div>
      </div>
    </div>
  );
}
