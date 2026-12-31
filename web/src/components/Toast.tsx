import { CheckCircle2, AlertCircle, Info, X } from 'lucide-react';

export interface ToastAction {
  label: string;
  onClick: () => void | Promise<void>;
}

export interface ToastMessage {
  id: number;
  kind: 'ok' | 'err' | 'info';
  text: string;
  action?: ToastAction;
}

export function ToastStack({
  items,
  onDismiss,
}: {
  items: ToastMessage[];
  onDismiss: (id: number) => void;
}) {
  if (items.length === 0) return null;
  return (
    <div className="toast-stack" role="status" aria-live="polite">
      {items.map((t) => (
        <div key={t.id} className="toast-item">
          <span
            style={{
              display: 'inline-flex',
              flexShrink: 0,
              color: t.kind === 'ok' ? 'var(--ok)' : t.kind === 'err' ? 'var(--danger)' : 'var(--accent-text)',
            }}
          >
            {t.kind === 'ok' ? <CheckCircle2 size={16} /> : t.kind === 'err' ? <AlertCircle size={16} /> : <Info size={16} />}
          </span>
          <span style={{ lineHeight: 1.35 }}>{t.text}</span>
          {t.action && (
            <button
              className="btn btn-primary btn-sm"
              style={{ padding: '3px 10px', fontSize: 12, marginLeft: 4 }}
              onClick={() => {
                onDismiss(t.id);
                void t.action?.onClick();
              }}
            >
              {t.action.label}
            </button>
          )}
          <button
            className="btn btn-ghost btn-icon"
            style={{ width: 22, height: 22, marginLeft: 2, flexShrink: 0 }}
            onClick={() => onDismiss(t.id)}
            aria-label="关闭提示"
          >
            <X size={13} />
          </button>
        </div>
      ))}
    </div>
  );
}
