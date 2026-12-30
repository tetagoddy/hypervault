import { useEffect, useRef, useState } from 'react';
import { QRCodeSVG } from 'qrcode.react';
import { AlertCircle, Copy, Loader2, RefreshCw, X } from 'lucide-react';
import { AccountView, apiFetch, copyToClipboard } from '../api';

export function QRModal({
  account,
  onAccountSnapshot,
  onRetry,
  onCancel,
  notify,
}: {
  account: AccountView | null;
  onAccountSnapshot: (fresh: AccountView) => void;
  onRetry: (id: string) => Promise<void>;
  onCancel: (id: string) => Promise<void>;
  notify: (k: 'ok' | 'err' | 'info', t: string) => void;
}) {
  const totalSec = account?.qr.expiresSeconds || 300;
  const [leftSec, setLeftSec] = useState(totalSec);
  const [refreshing, setRefreshing] = useState(false);

  const onSnapshotRef = useRef(onAccountSnapshot);
  onSnapshotRef.current = onAccountSnapshot;
  const onCancelRef = useRef(onCancel);
  onCancelRef.current = onCancel;
  const refreshTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);

  const accountId = account?.id;

  // Fast 600ms polling while QR modal is open so QR image & scan state appear instantaneously
  useEffect(() => {
    if (!accountId) return;
    let stopped = false;
    let inFlight = false;
    let timer: ReturnType<typeof setInterval> | null = null;

    const poll = async () => {
      if (stopped || inFlight) return;
      inFlight = true;
      try {
        const fresh = await apiFetch<AccountView>(`/api/v1/accounts/${accountId}`);
        if (!stopped) {
          onSnapshotRef.current(fresh);
          if (fresh.qr.loginUrl || fresh.qr.qrUrl || fresh.qr.state === 'failed' || fresh.qr.state === 'confirmed') {
            setRefreshing(false);
            if (refreshTimerRef.current) {
              clearTimeout(refreshTimerRef.current);
              refreshTimerRef.current = null;
            }
          }
          if (fresh.qr.state === 'confirmed') {
            stopped = true;
            if (timer) clearInterval(timer);
          }
        }
      } catch {
        // ignore transient poll errors
      } finally {
        inFlight = false;
      }
    };
    void poll();
    timer = setInterval(() => void poll(), 600);
    return () => {
      stopped = true;
      if (timer) clearInterval(timer);
      if (refreshTimerRef.current) {
        clearTimeout(refreshTimerRef.current);
        refreshTimerRef.current = null;
      }
    };
  }, [accountId]);

  useEffect(() => {
    if (!accountId) return;
    setLeftSec(account?.qr.expiresSeconds || 300);
  }, [accountId, account?.qr.loginUrl, account?.qr.expiresSeconds]);

  useEffect(() => {
    if (!accountId || account?.qr.state !== 'waiting') return;
    const t = setInterval(() => {
      setLeftSec((s) => (s > 0 ? s - 1 : 0));
    }, 1000);
    return () => clearInterval(t);
  }, [accountId, account?.qr.state]);

  useEffect(() => {
    if (!accountId) return;
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape') void onCancelRef.current(accountId);
    };
    window.addEventListener('keydown', onKey);
    return () => window.removeEventListener('keydown', onKey);
  }, [accountId]);

  if (!account) return null;

  const pct = Math.max(0, Math.min(100, Math.round((leftSec / Math.max(1, totalSec)) * 100)));
  const qrValue = refreshing ? '' : account.qr.loginUrl || account.qr.qrUrl || '';

  return (
    <div className="modal-backdrop" onClick={() => void onCancel(account.id)}>
      <div className="modal" style={{ maxWidth: 400, textAlign: 'center' }} onClick={(e) => e.stopPropagation()} role="dialog" aria-modal="true">
        <div className="row-between" style={{ marginBottom: 6 }}>
          <h3 style={{ margin: 0, fontSize: 17, fontWeight: 700 }}>小米账号扫码授权</h3>
          <button className="btn btn-ghost btn-icon" onClick={() => void onCancel(account.id)} aria-label="取消">
            <X size={16} />
          </button>
        </div>
        <div className="stat-sub" style={{ marginBottom: 8 }}>目标槽位：{account.label}</div>

        {qrValue ? (
          <div className="qr-box">
            <QRCodeSVG value={qrValue} size={196} level="M" />
          </div>
        ) : !refreshing && account.qr.state === 'failed' ? (
          <div className="qr-skeleton">
            <AlertCircle size={26} style={{ color: 'var(--danger)' }} />
            <span style={{ fontSize: 12.5 }}>授权或证书签发未完成</span>
          </div>
        ) : (
          <div className="qr-skeleton">
            <Loader2 size={24} className="hv-spin" style={{ color: 'var(--accent)' }} />
            <span style={{ fontSize: 12.5 }}>正在向小米服务器获取二维码...</span>
          </div>
        )}

        <div className="progress-track">
          <div className="progress-fill" style={{ width: `${pct}%` }} />
        </div>

        <div style={{ fontSize: 13.5, fontWeight: 500, minHeight: 22, marginBottom: 6 }}>
          {account.qr.state === 'waiting' && qrValue && (
            <span>请使用小米手机扫码授权（剩余 <span className="num">{leftSec}s</span>）</span>
          )}
          {account.qr.state === 'scanned' && <span style={{ color: 'var(--accent-text)' }}>已扫码，请在手机上点击「确认登录」</span>}
          {account.qr.state === 'confirmed' && <span style={{ color: 'var(--ok)' }}>授权成功，正在签发设备证书...</span>}
          {account.qr.state === 'failed' && <span style={{ color: 'var(--danger)' }}>获取失败：{account.qr.error || '二维码已过期，请刷新重试'}</span>}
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
          <button
            className="btn btn-sm"
            disabled={refreshing}
            onClick={async () => {
              setRefreshing(true);
              if (refreshTimerRef.current) clearTimeout(refreshTimerRef.current);
              await onRetry(account.id);
              refreshTimerRef.current = setTimeout(() => {
                setRefreshing(false);
                refreshTimerRef.current = null;
              }, 4000);
            }}
          >
            <RefreshCw size={12} className={refreshing ? 'hv-spin' : ''} /> 刷新二维码
          </button>
          <button className="btn btn-sm" onClick={() => void onCancel(account.id)}>
            关闭
          </button>
        </div>
      </div>
    </div>
  );
}
