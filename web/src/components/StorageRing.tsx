import { formatBytes } from '../api';

export function StorageRing({
  totalBytes,
  freeBytes,
  backupBytes,
}: {
  totalBytes: number;
  freeBytes: number;
  backupBytes: number;
}) {
  const usedBytes = Math.max(0, totalBytes - freeBytes);
  const usedPct = totalBytes > 0 ? Math.min(100, Math.round((usedBytes / totalBytes) * 100)) : 0;
  const backupPct = totalBytes > 0 ? Math.min(100, (backupBytes / totalBytes) * 100) : 0;

  const size = 118;
  const stroke = 11;
  const r = (size - stroke) / 2;
  const circ = 2 * Math.PI * r;
  const usedDash = (usedPct / 100) * circ;
  const backupDash = (backupPct / 100) * circ;

  return (
    <div style={{ display: 'flex', alignItems: 'center', gap: 18 }}>
      <div style={{ position: 'relative', width: size, height: size, flexShrink: 0 }}>
        <svg width={size} height={size} viewBox={`0 0 ${size} ${size}`} style={{ transform: 'rotate(-90deg)' }}>
          <circle cx={size / 2} cy={size / 2} r={r} fill="none" stroke="var(--bg-subtle)" strokeWidth={stroke} />
          {usedDash > 0 && (
            <circle
              cx={size / 2}
              cy={size / 2}
              r={r}
              fill="none"
              stroke="var(--border-strong)"
              strokeWidth={stroke}
              strokeDasharray={`${usedDash} ${circ}`}
              strokeLinecap="round"
              style={{ transition: 'stroke-dasharray 0.55s cubic-bezier(0.22, 1, 0.36, 1)' }}
            />
          )}
          {backupDash > 0 && (
            <circle
              cx={size / 2}
              cy={size / 2}
              r={r}
              fill="none"
              stroke="var(--accent)"
              strokeWidth={stroke}
              strokeDasharray={`${backupDash} ${circ}`}
              strokeLinecap="round"
              style={{ transition: 'stroke-dasharray 0.55s cubic-bezier(0.22, 1, 0.36, 1)' }}
            />
          )}
        </svg>
        <div
          style={{
            position: 'absolute',
            inset: 0,
            display: 'flex',
            flexDirection: 'column',
            alignItems: 'center',
            justifyContent: 'center',
          }}
        >
          <span className="num" style={{ fontSize: 20, fontWeight: 700, lineHeight: 1.1 }}>
            {totalBytes > 0 ? `${usedPct}%` : '—'}
          </span>
          <span className="stat-sub" style={{ fontSize: 11 }}>已用空间</span>
        </div>
      </div>

      <div style={{ display: 'grid', gap: 6, flex: 1, minWidth: 0 }}>
        <div className="row-between" style={{ fontSize: 12.5 }}>
          <span className="row" style={{ gap: 6 }}>
            <span className="dot" style={{ background: 'var(--accent)' }} />
            <span>HyperVault 备份</span>
          </span>
          <strong className="num">{formatBytes(backupBytes)}</strong>
        </div>
        <div className="row-between" style={{ fontSize: 12.5 }}>
          <span className="row" style={{ gap: 6 }}>
            <span className="dot" style={{ background: 'var(--border-strong)' }} />
            <span>卷其他占用</span>
          </span>
          <span className="num stat-sub">{formatBytes(Math.max(0, usedBytes - backupBytes))}</span>
        </div>
        <div className="row-between" style={{ fontSize: 12.5 }}>
          <span className="row" style={{ gap: 6 }}>
            <span className="dot" style={{ background: 'var(--bg-subtle)' }} />
            <span>剩余可用</span>
          </span>
          <span className="num" style={{ fontWeight: 600, color: 'var(--ok)' }}>{formatBytes(freeBytes)}</span>
        </div>
      </div>
    </div>
  );
}
