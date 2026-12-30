import { formatRate } from '../api';

export interface RateSample {
  rx: number;
  tx: number;
}

export function Sparkline({ samples }: { samples: RateSample[] }) {
  const width = 460;
  const height = 96;
  const pad = 4;

  const list = samples.length > 0 ? samples : [{ rx: 0, tx: 0 }];
  const peak = Math.max(1024, ...list.map((s) => Math.max(s.rx, s.tx)));
  const current = list[list.length - 1];

  const buildPath = (vals: number[]) => {
    if (vals.length === 1) {
      const y = height - pad - (vals[0] / peak) * (height - pad * 2);
      return `M ${pad} ${y.toFixed(1)} L ${width - pad} ${y.toFixed(1)}`;
    }
    return vals
      .map((v, idx) => {
        const x = pad + (idx / (vals.length - 1)) * (width - pad * 2);
        const y = height - pad - (v / peak) * (height - pad * 2);
        return `${idx === 0 ? 'M' : 'L'} ${x.toFixed(1)} ${y.toFixed(1)}`;
      })
      .join(' ');
  };

  const rxPath = buildPath(list.map((s) => s.rx));
  const txPath = buildPath(list.map((s) => s.tx));
  const rxArea = `${rxPath} L ${width - pad} ${height - pad} L ${pad} ${height - pad} Z`;

  return (
    <div>
      <div className="row-between" style={{ marginBottom: 8 }}>
        <div className="row" style={{ gap: 14 }}>
          <span className="stat-sub" style={{ display: 'inline-flex', alignItems: 'center', gap: 6 }}>
            <span className="dot" style={{ background: 'var(--accent-text)' }} />
            接收 <strong className="num" style={{ color: 'var(--text)' }}>{formatRate(current.rx)}</strong>
          </span>
          <span className="stat-sub" style={{ display: 'inline-flex', alignItems: 'center', gap: 6 }}>
            <span className="dot" style={{ background: 'var(--warn)' }} />
            发送 <strong className="num" style={{ color: 'var(--text)' }}>{formatRate(current.tx)}</strong>
          </span>
        </div>
        <span className="stat-sub num">峰值 {formatRate(peak === 1024 ? 0 : peak)}</span>
      </div>
      <svg viewBox={`0 0 ${width} ${height}`} style={{ width: '100%', height: 96, display: 'block' }} aria-label="实时传输速率曲线">
        <line x1={pad} y1={height / 2} x2={width - pad} y2={height / 2} stroke="var(--border)" strokeDasharray="3 3" strokeWidth="1" />
        <line x1={pad} y1={height - pad} x2={width - pad} y2={height - pad} stroke="var(--border)" strokeWidth="1" />
        <path d={rxArea} fill="var(--accent-soft)" />
        <path d={txPath} fill="none" stroke="var(--warn)" strokeWidth="1.6" strokeLinejoin="round" />
        <path d={rxPath} fill="none" stroke="var(--accent-text)" strokeWidth="2" strokeLinejoin="round" />
      </svg>
    </div>
  );
}
