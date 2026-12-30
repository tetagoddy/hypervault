import { useEffect, useRef, useState } from 'react';
import { ChevronDown, ChevronUp, Copy, CheckCircle2, Smartphone } from 'lucide-react';
import { copyToClipboard, Page } from '../api';

export function ConnectGuide({
  hasAccount,
  hasAuthenticated,
  hasSnapshots,
  hostIp,
  kcpPortBase,
  onNavigate,
  onQuickCreateAndQR,
  notify,
}: {
  hasAccount: boolean;
  hasAuthenticated: boolean;
  hasSnapshots: boolean;
  hostIp: string;
  kcpPortBase: number;
  onNavigate: (p: Page) => void;
  onQuickCreateAndQR: () => void;
  notify: (k: 'ok' | 'err' | 'info', t: string) => void;
}) {
  const ready = hasAccount && hasAuthenticated && hasSnapshots;
  const [expanded, setExpanded] = useState(!ready);
  const userToggledRef = useRef(false);

  useEffect(() => {
    if (!userToggledRef.current) {
      setExpanded(!ready);
    }
  }, [ready]);

  const handleCopyIp = async () => {
    const ok = await copyToClipboard(hostIp);
    notify(ok ? 'ok' : 'err', ok ? `已复制 NAS 地址 ${hostIp}` : '复制失败，请手动选中复制');
  };

  if (ready && !expanded) {
    return (
      <div className="card card-compact row-between" style={{ marginBottom: 16 }}>
        <div className="row">
          <Smartphone size={16} style={{ color: 'var(--accent-text)' }} />
          <span style={{ fontSize: 13 }}>手机连接提示：进入手机「设置 → 我的设备 → 备份与恢复 → 智能存储」即可选择此 NAS。</span>
        </div>
        <button
          className="btn btn-ghost btn-sm"
          onClick={() => {
            userToggledRef.current = true;
            setExpanded(true);
          }}
        >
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
          <h3 className="card-title" style={{ margin: 0 }}>手机连接引导</h3>
        </div>
        <div className="row">
          <button className="btn btn-sm" onClick={handleCopyIp}>
            <Copy size={12} /> <span className="mono">{hostIp}</span>
          </button>
          {ready && (
            <button
              className="btn btn-ghost btn-sm"
              onClick={() => {
                userToggledRef.current = true;
                setExpanded(false);
              }}
            >
              收起 <ChevronUp size={14} />
            </button>
          )}
        </div>
      </div>

      <div className="grid-3">
        <div style={{ padding: 14, borderRadius: 16, background: 'var(--bg-subtle)' }}>
          <div className="row" style={{ marginBottom: 6 }}>
            <span className={`badge ${hasAuthenticated ? 'badge-ok' : 'badge-accent'}`}>
              {hasAuthenticated ? <CheckCircle2 size={12} /> : '1'}
            </span>
            <strong style={{ fontSize: 13.5 }}>绑定小米账号</strong>
          </div>
          <p className="stat-sub" style={{ margin: '0 0 10px' }}>
            使用与手机相同的小米账号扫码授权，系统会自动签发设备互联证书。
          </p>
          {!hasAuthenticated && (
            <button
              className="btn btn-primary btn-sm"
              onClick={() => {
                if (!hasAccount) {
                  onQuickCreateAndQR();
                } else {
                  onNavigate('accounts');
                }
              }}
            >
              {hasAccount ? '去扫码绑定' : '创建账号并扫码'}
            </button>
          )}
        </div>

        <div style={{ padding: 14, borderRadius: 16, background: 'var(--bg-subtle)' }}>
          <div className="row" style={{ marginBottom: 6 }}>
            <span className="badge badge-neutral">2</span>
            <strong style={{ fontSize: 13.5 }}>开启手机智能存储</strong>
          </div>
          <p className="stat-sub" style={{ margin: 0 }}>
            将手机连入同一 Wi-Fi 并开启「设备互联」，前往「设置 → 我的设备 → 备份与恢复 → 智能存储」即可自动发现。
          </p>
        </div>

        <div style={{ padding: 14, borderRadius: 16, background: 'var(--bg-subtle)' }}>
          <div className="row" style={{ marginBottom: 6 }}>
            <span className="badge badge-neutral">3</span>
            <strong style={{ fontSize: 13.5 }}>搜不到设备？</strong>
          </div>
          <p className="stat-sub" style={{ margin: '0 0 10px' }}>
            跨网段时可在「小米账号」填入手机 IP 定向发现，并放行 UDP 5353 与 <span className="mono">{kcpPortBase}+</span>。
          </p>
          <button className="btn btn-sm" onClick={() => onNavigate('diagnostics')}>
            查看系统自检
          </button>
        </div>
      </div>
    </div>
  );
}
