import { useEffect, useState } from 'react';
import { X } from 'lucide-react';
import { Switch } from './Switch';

export function ConfirmModal({
  open,
  title,
  message,
  confirmText = '确认',
  cancelText = '取消',
  danger = false,
  checkboxLabel,
  defaultChecked = false,
  onConfirm,
  onCancel,
}: {
  open: boolean;
  title: string;
  message: string;
  confirmText?: string;
  cancelText?: string;
  danger?: boolean;
  checkboxLabel?: string;
  defaultChecked?: boolean;
  onConfirm: (checked: boolean) => void | Promise<void>;
  onCancel: () => void;
}) {
  const [checked, setChecked] = useState(defaultChecked);
  const [busy, setBusy] = useState(false);

  useEffect(() => {
    if (open) {
      setChecked(defaultChecked);
      setBusy(false);
    }
  }, [open, defaultChecked]);

  useEffect(() => {
    if (!open) return;
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape' && !busy) onCancel();
    };
    window.addEventListener('keydown', onKey);
    return () => window.removeEventListener('keydown', onKey);
  }, [open, busy, onCancel]);

  if (!open) return null;

  return (
    <div className="modal-backdrop" onClick={() => !busy && onCancel()}>
      <div className="modal" style={{ maxWidth: 420 }} onClick={(e) => e.stopPropagation()} role="dialog" aria-modal="true">
        <div className="row-between" style={{ marginBottom: 10 }}>
          <h3 style={{ margin: 0, fontSize: 17, fontWeight: 700 }}>{title}</h3>
          <button className="btn btn-ghost btn-icon" disabled={busy} onClick={onCancel} aria-label="关闭">
            <X size={15} />
          </button>
        </div>
        <p style={{ margin: '0 0 16px', fontSize: 13.5, color: 'var(--text-2)', lineHeight: 1.6 }}>{message}</p>
        {checkboxLabel && (
          <div
            style={{
              padding: '10px 14px',
              borderRadius: 14,
              background: 'var(--bg-subtle)',
              marginBottom: 18,
            }}
          >
            <Switch checked={checked} onChange={setChecked} label={checkboxLabel} />
          </div>
        )}
        <div className="row" style={{ justifyContent: 'flex-end' }}>
          <button className="btn" disabled={busy} onClick={onCancel}>
            {cancelText}
          </button>
          <button
            className={`btn ${danger ? 'btn-danger-solid' : 'btn-primary'}`}
            disabled={busy}
            onClick={async () => {
              setBusy(true);
              try {
                await onConfirm(checked);
              } finally {
                setBusy(false);
              }
            }}
          >
            {busy ? '处理中...' : confirmText}
          </button>
        </div>
      </div>
    </div>
  );
}
