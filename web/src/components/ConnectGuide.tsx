import { useState } from 'react';
import { ChevronDown, ChevronUp, Copy, CheckCircle2, Smartphone } from 'lucide-react';
import { copyToClipboard, Page } from '../api';

export function ConnectGuide({
  hasAccount,
  hasAuthenticated,
  hasSnapshots,
  hostIp,
  kcpPortBase,
  onNavigate,
  notify,
}: {
  hasAccount: boolean;
  hasAuthenticated: boolean;
  hasSnapshots: boolean;
  hostIp: string;
  kcpPortBase: number;
  onNavigate: (p: Page) => void;
  notify: (k: 'ok' | 'err' | 'info', t: string) => void;
}) {
  const ready = hasAccount && hasAuthenticated && hasSnapshots;
  const [expanded, setExpanded] = useState(!ready);

  const handleCopyIp = async () => {
    const ok = await copyToClipboard(hostIp);
    notify(ok ? 'ok' : 'err', ok ? `已复制 NAS 地址 ${hostIp}` : '复制失败，请手动选中复制');
  };

  if (ready && !expanded) {
    return (
      <div className="card card-compact row-between" style={{ marginBottom: 16 }}>
        <div className="row">
          <Smartphone size={16} style={{ color: 'var(--accent-text)' }} />
          <span style={{ fontSize: 13 }}>手机连接指南：在小米手机「设置 → 我的设备 → 备份与恢复 → 智能存储」中选择当前 NAS。</span>
        </div>
        <button className="btn btn-ghost btn-sm" onClick={() => setExpanded(true)}>
          查看步骤 <ChevronDown size={14} />
        </button>
      </div>
    );
  }

  return (
    <div className="card" style={{ marginBottom: 16 }}>
      <div className="row-between" style={{ marginBottom: 12 }}>
        <div className="row">
          <Smartphone size={16} style={{ color: 'var(--accent-text)' }} />
          <h3 className="card-title" style={{ margin: 0 }}>手机连接步骤</h3>
        </div>
        <div className="row">
          <button className="btn btn-sm" onClick={handleCopyIp}>
            <Copy size={12} /> <span className="mono">{hostIp}</span>
          </button>
          {ready && (
            <button className="btn btn-ghost btn-sm" onClick={() => setExpanded(false)}>
              收起 <ChevronUp size={14} />
            </button>
          )}
        </div>
      </div>

      <div className="grid-3">
        <div style={{ padding: 12, borderRadius: 8, background: 'var(--bg-subtle)' }}>
          <div className="row" style={{ marginBottom: 6 }}>
            <span className={`badge ${hasAuthenticated ? 'badge-ok' : 'badge-neutral'}`}>
              {hasAuthenticated ? <CheckCircle2 size={12} /> : '1'}
            </span>
            <strong style={{ fontSize: 13 }}>绑定小米账号</strong>
          </div>
          <p className="stat-sub" style={{ margin: '0 0 8px' }}>
            在「账号管理」新建槽位，使用与手机相同的小米账号扫码授权。
          </p>
          {!hasAuthenticated && (
            <button className="btn btn-primary btn-sm" onClick={() => onNavigate('accounts')}>
              前往绑定
            </button>
          )}
        </div>

        <div style={{ padding: 12, borderRadius: 8, background: 'var(--bg-subtle)' }}>
          <div className="row" style={{ marginBottom: 6 }}>
            <span className="badge badge-neutral">2</span>
            <strong style={{ fontSize: 13 }}>开启手机智能存储</strong>
          </div>
          <p className="stat-sub" style={{ margin: 0 }}>
            确保手机与 NAS 在同一局域网，开启「设备互联」，进入「设置 → 我的设备 → 备份与恢复 → 智能存储」即可自动发现。
          </p>
        </div>

        <div style={{ padding: 12, borderRadius: 8, background: 'var(--bg-subtle)' }}>
          <div className="row" style={{ marginBottom: 6 }}>
            <span className="badge badge-neutral">3</span>
            <strong style={{ fontSize: 13 }}>搜不到设备？</strong>
          </div>
          <p className="stat-sub" style={{ margin: 0 }}>
            跨网段或路由器隔离 mDNS 时，可在「账号管理」填入手机局域网 IP 定向连接，并放行 UDP 5353 及 <span className="mono">{kcpPortBase}+</span>。
          </p>
        </div>
      </div>
    </div>
  );
}
