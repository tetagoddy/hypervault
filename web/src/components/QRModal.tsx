import { useEffect, useState } from 'react';
import { QRCodeSVG } from 'qrcode.react';
import { Copy, RefreshCw, X } from 'lucide-react';
import { AccountView, copyToClipboard } from '../api';

export function QRModal({
  account,
  onRetry,
  onCancel,
  notify,
}: {
  account: AccountView | null;
  onRetry: (id: string) => Promise<void>;
  onCancel: (id: string) => Promise<void>;
  notify: (k: 'ok' | 'err' | 'info', t: string) => void;
}) {
  const totalSec = account?.qr.expiresSeconds || 300;
  const [leftSec, setLeftSec] = useState(totalSec);

  useEffect(() => {
    if (!account) return;
    setLeftSec(account.qr.expiresSeconds || 300);
  }, [account?.id, account?.qr.loginUrl, account?.qr.expiresSeconds]);

  useEffect(() => {
    if (!account || account.qr.state !== 'waiting') return;
    const t = setInterval(() => {
      setLeftSec((s) => (s > 0 ? s - 1 : 0));
    }, 1000);
    return () => clearInterval(t);
  }, [account?.id, account?.qr.state]);

  useEffect(() => {
    if (!account) return;
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape') void onCancel(account.id);
    };
    window.addEventListener('keydown', onKey);
    return () => window.removeEventListener('keydown', onKey);
  }, [account, onCancel]);

  if (!account) return null;

  const pct = Math.max(0, Math.min(100, Math.round((leftSec / Math.max(1, totalSec)) * 100)));
  const qrValue = account.qr.loginUrl || account.qr.qrUrl || '';

  return (
    <div className="modal-backdrop" onClick={() => void onCancel(account.id)}>
      <div className="modal" style={{ maxWidth: 400, textAlign: 'center' }} onClick={(e) => e.stopPropagation()} role="dialog" aria-modal="true">
        <div className="row-between" style={{ marginBottom: 8 }}>
          <h3 style={{ margin: 0, fontSize: 16, fontWeight: 600 }}>小米账号扫码授权</h3>
          <button className="btn btn-ghost btn-icon" onClick={() => void onCancel(account.id)} aria-label="取消">
            <X size={16} />
          </button>
        </div>
        <div className="stat-sub" style={{ marginBottom: 6 }}>目标槽位：{account.label}</div>

        {qrValue ? (
          <div className="qr-box">
            <QRCodeSVG value={qrValue} size={204} level="M" />
          </div>
        ) : (
          <div className="empty-state" style={{ padding: 28 }}>正在请求小米登录二维码...</div>
        )}

        <div className="progress-track">
          <div className="progress-fill" style={{ width: `${pct}%` }} />
        </div>

        <div style={{ fontSize: 13.5, fontWeight: 500, marginBottom: 6 }}>
          {account.qr.state === 'waiting' && (
            <span>请使用小米手机相机、微信或小米账号扫码（剩余 <span className="num">{leftSec}s</span>）</span>
          )}
          {account.qr.state === 'scanned' && <span style={{ color: 'var(--accent-text)' }}>已扫码，请在手机上点击确认登录</span>}
          {account.qr.state === 'confirmed' && <span style={{ color: 'var(--ok)' }}>授权成功，正在初始化设备证书...</span>}
          {account.qr.state === 'failed' && <span style={{ color: 'var(--danger)' }}>登录失败：{account.qr.error || '二维码已过期或网络异常'}</span>}
        </div>

        <div className="row" style={{ justifyContent: 'center', marginTop: 14 }}>
          {qrValue && (
            <button
              className="btn btn-sm"
              onClick={async () => {
                const ok = await copyToClipboard(qrValue);
                notify(ok ? 'ok' : 'err', ok ? '已复制登录链接' : '复制失败');
              }}
            >
              <Copy size={12} /> 复制链接
            </button>
          )}
          <button className="btn btn-sm" onClick={() => void onRetry(account.id)}>
            <RefreshCw size={12} /> 刷新二维码
          </button>
          <button className="btn btn-sm" onClick={() => void onCancel(account.id)}>
            关闭
          </button>
        </div>
      </div>
    </div>
  );
}
