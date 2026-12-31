import { useEffect, useState } from 'react';
import { Copy, Edit3, FolderOpen, HardDrive, Pause, Play, Plus, QrCode, Trash2, X } from 'lucide-react';
import { AccountStorageItem, AccountView, apiFetch, copyToClipboard, formatBytes } from '../api';
import { ConfirmModal } from '../components/ConfirmModal';
import { FolderPickerModal } from '../components/FolderPickerModal';
import { QRModal } from '../components/QRModal';

const IPV4_RE = /^(\d{1,3}\.){3}\d{1,3}$/;

export function AccountsPage({
  accounts,
  accountStorage,
  autoQRId,
  onClearAutoQR,
  onViewBackups,
  onOpenDrive,
  onRefresh,
  notify,
}: {
  accounts: AccountView[];
  accountStorage: AccountStorageItem[];
  autoQRId: string | null;
  onClearAutoQR: () => void;
  onViewBackups: (accountId: string) => void;
  onOpenDrive: (accountId: string) => void;
  onRefresh: () => Promise<void>;
  notify: (k: 'ok' | 'err' | 'info', t: string) => void;
}) {
  const [creating, setCreating] = useState(false);
  const [createOpen, setCreateOpen] = useState(false);
  const [newLabel, setNewLabel] = useState('');
  const [newDisplayName, setNewDisplayName] = useState('');
  const [newStorageDir, setNewStorageDir] = useState('');
  const [qrAccountId, setQrAccountId] = useState<string | null>(null);
  const [qrOverride, setQrOverride] = useState<AccountView | null>(null);
  const [targetInputs, setTargetInputs] = useState<Record<string, string>>({});
  const [editTarget, setEditTarget] = useState<AccountView | null>(null);
  const [editLabel, setEditLabel] = useState('');
  const [editDisplayName, setEditDisplayName] = useState('');
  const [editStorageDir, setEditStorageDir] = useState('');
  const [pickerMode, setPickerMode] = useState<'create' | 'edit' | null>(null);
  const [savingEdit, setSavingEdit] = useState(false);
  const [deleteTarget, setDeleteTarget] = useState<AccountView | null>(null);
  const [busyAcct, setBusyAcct] = useState<string | null>(null);

  const qrAccount =
    (qrAccountId && (qrOverride?.id === qrAccountId ? qrOverride : accounts.find((a) => a.id === qrAccountId))) || null;

  useEffect(() => {
    if (autoQRId) {
      setQrOverride(null);
      setQrAccountId(autoQRId);
      onClearAutoQR();
    }
  }, [autoQRId, onClearAutoQR]);

  const qrId = qrAccount?.id;
  const qrState = qrAccount?.qr.state;
  const qrLabel = qrAccount?.label;

  useEffect(() => {
    if (qrId && qrState === 'confirmed') {
      const t = setTimeout(() => {
        setQrAccountId(null);
        setQrOverride(null);
        notify('ok', `账号 ${qrLabel || ''} 授权成功`);
        void onRefresh();
      }, 900);
      return () => clearTimeout(t);
    }
  }, [qrId, qrState, qrLabel, notify, onRefresh]);

  useEffect(() => {
    if (!editTarget) return;
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape') setEditTarget(null);
    };
    window.addEventListener('keydown', onKey);
    return () => window.removeEventListener('keydown', onKey);
  }, [editTarget]);

  const createAccount = async (andScan = false, custom?: { label?: string; displayName?: string; storageDirName?: string }) => {
    setCreating(true);
    try {
      const res = await apiFetch<AccountView>('/api/v1/accounts', {
        method: 'POST',
        body: JSON.stringify({
          label: custom?.label?.trim() || '',
          displayName: custom?.displayName?.trim() || '',
          storageDirName: custom?.storageDirName?.trim() || '',
        }),
      });
      await onRefresh();
      setCreateOpen(false);
      setNewLabel('');
      setNewDisplayName('');
      setNewStorageDir('');
      if (andScan) {
        await apiFetch(`/api/v1/accounts/${res.id}/qr/start`, { method: 'POST' });
        setQrOverride(res);
        setQrAccountId(res.id);
      } else {
        notify('ok', `已创建账号槽位：${res.label}`);
      }
    } catch (e: unknown) {
      notify('err', e instanceof Error ? e.message : '创建失败');
    } finally {
      setCreating(false);
    }
  };

  const startQR = async (id: string) => {
    try {
      await apiFetch(`/api/v1/accounts/${id}/qr/start`, { method: 'POST' });
      const base = accounts.find((a) => a.id === id);
      if (base) {
        setQrOverride({ ...base, qr: { active: true, state: 'waiting' } });
      }
      setQrAccountId(id);
    } catch (e: unknown) {
      notify('err', e instanceof Error ? e.message : '拉取二维码失败');
    }
  };

  const cancelQR = async (id: string) => {
    setQrAccountId(null);
    setQrOverride(null);
    try {
      await apiFetch(`/api/v1/accounts/${id}/qr/cancel`, { method: 'POST' });
      await onRefresh();
    } catch {
      // ignore cancel errors
    }
  };

  const togglePause = async (acct: AccountView) => {
    setBusyAcct(acct.id);
    try {
      await apiFetch(`/api/v1/accounts/${acct.id}`, {
        method: 'PATCH',
        body: JSON.stringify({ paused: !acct.paused }),
      });
      await onRefresh();
      notify('ok', acct.paused ? `已恢复 ${acct.label}` : `已暂停 ${acct.label}`);
    } catch (e: unknown) {
      notify('err', e instanceof Error ? e.message : '操作失败');
    } finally {
      setBusyAcct(null);
    }
  };

  const addDirectedTarget = async (acct: AccountView) => {
    const ip = (targetInputs[acct.id] || '').trim();
    if (!IPV4_RE.test(ip)) {
      notify('err', '请输入有效的 IPv4 地址，例如 192.168.1.102');
      return;
    }
    setBusyAcct(acct.id);
    try {
      const next = Array.from(new Set([...(acct.directedTargets || []), ip]));
      await apiFetch(`/api/v1/accounts/${acct.id}`, {
        method: 'PATCH',
        body: JSON.stringify({ directedTargets: next }),
      });
      setTargetInputs((prev) => ({ ...prev, [acct.id]: '' }));
      await onRefresh();
      notify('ok', `已添加定向连接地址 ${ip}`);
    } catch (e: unknown) {
      notify('err', e instanceof Error ? e.message : '添加失败');
    } finally {
      setBusyAcct(null);
    }
  };

  const removeDirectedTarget = async (acct: AccountView, ip: string) => {
    try {
      const next = (acct.directedTargets || []).filter((x) => x !== ip);
      await apiFetch(`/api/v1/accounts/${acct.id}`, {
        method: 'PATCH',
        body: JSON.stringify({ directedTargets: next }),
      });
      await onRefresh();
      notify('ok', `已移除 ${ip}`);
    } catch (e: unknown) {
      notify('err', e instanceof Error ? e.message : '移除失败');
    }
  };

  return (
    <div className="hv-page">
      <div className="page-header">
        <div>
          <h1 className="page-title">小米账号</h1>
          <p className="page-desc">支持多小米账号并行接收，各自拥有独立备份目录、设备证书与端口。</p>
        </div>
        <button className="btn btn-primary" onClick={() => setCreateOpen(true)} disabled={creating}>
          <Plus size={15} /> {creating ? '创建中...' : '添加账号槽位'}
        </button>
      </div>

      {accounts.length === 0 ? (
        <div className="card empty-state">
          <div style={{ fontSize: 15, fontWeight: 600, color: 'var(--text)', marginBottom: 6 }}>还没有小米账号槽位</div>
          <div style={{ marginBottom: 16 }}>点击下方按钮即可创建槽位并直接弹出扫码框。</div>
          <button className="btn btn-primary" onClick={() => void createAccount(true)} disabled={creating}>
            <QrCode size={14} /> 创建账号并扫码
          </button>
        </div>
      ) : (
        <div className="grid-2 hv-stagger">
          {accounts.map((acct) => (
            <div className="card" key={acct.id}>
              <div className="row-between" style={{ marginBottom: 12 }}>
                <div>
                  <div className="row" style={{ gap: 8 }}>
                    <h3 style={{ margin: 0, fontSize: 17, fontWeight: 700 }}>{acct.label}</h3>
                    {acct.paused ? (
                      <span className="badge badge-warn">已暂停</span>
                    ) : acct.authenticated ? (
                      <span className="badge badge-ok">已就绪</span>
                    ) : (
                      <span className="badge badge-neutral">待扫码</span>
                    )}
                    {acct.peers && acct.peers.length > 0 && (
                      <span className="badge badge-accent">{acct.peers.length} 台在线</span>
                    )}
                  </div>
                  <div className="stat-sub" style={{ marginTop: 3 }}>
                    NAS 广播名：<strong style={{ color: 'var(--text-2)' }}>{acct.displayName}</strong>
                  </div>
                  <div className="stat-sub mono" style={{ marginTop: 2, fontSize: 11.5 }}>
                    目录：{acct.storageDirName === '.' ? '主存储根目录 (/)' : acct.storageDirName}
                  </div>
                </div>
                <button
                  className="btn btn-sm"
                  onClick={() => {
                    setEditTarget(acct);
                    setEditLabel(acct.label);
                    setEditDisplayName(acct.displayName);
                    setEditStorageDir(acct.storageDirName);
                  }}
                >
                  <Edit3 size={12} /> 编辑
                </button>
              </div>

              <div
                style={{
                  display: 'grid',
                  gridTemplateColumns: 'repeat(2, minmax(0, 1fr))',
                  gap: 8,
                  padding: '12px 14px',
                  borderRadius: 16,
                  background: 'var(--bg-subtle)',
                  fontSize: 12.5,
                  marginBottom: 14,
                }}
              >
                <div className="row" style={{ gap: 6 }}>
                  <span className={`dot ${acct.engineRunning ? 'ok-pulse' : 'danger'}`} />
                  <span>发现与认证：{acct.engineRunning ? '运行中' : '未启动'}</span>
                </div>
                <div className="row" style={{ gap: 6 }}>
                  <span className={`dot ${acct.paused ? 'warn' : acct.smbRunning !== false ? 'ok' : 'danger'}`} />
                  <span>
                    存储服务：{acct.paused ? '已暂停' : acct.smbRunning !== false ? '运行中' : '未就绪'}
                  </span>
                </div>
                <div>
                  账号：<span className="mono">{acct.userIdMasked || '未绑定'}</span>
                </div>
                <div>
                  DID：<span className="mono">{acct.didShort || '—'}</span>
                </div>
                <div className="row" style={{ gap: 5 }}>
                  <span>端口：</span>
                  <button
                    className="btn btn-ghost btn-sm mono"
                    style={{ padding: '2px 7px', fontSize: 11.5, borderRadius: 999 }}
                    title="点击复制端口"
                    onClick={async () => {
                      const ok = await copyToClipboard(`KCP ${acct.kcpPort} / SMB ${acct.smbPort}`);
                      notify(ok ? 'ok' : 'err', ok ? '已复制端口信息' : '复制失败');
                    }}
                  >
                    {acct.kcpPort} / {acct.smbPort} <Copy size={11} />
                  </button>
                </div>
                <div className="num">
                  流量：收 {formatBytes(acct.smbRxBytes)} / 发 {formatBytes(acct.smbTxBytes)}
                </div>
              </div>

              {/* Directed targets */}
              <div className="field" style={{ marginBottom: 14 }}>
                <label>定向连接 IP（可选，用于跨网段或搜索不到 NAS 时）</label>
                <div className="row" style={{ flexWrap: 'nowrap' }}>
                  <input
                    className="input mono"
                    placeholder="输入手机局域网 IP，例如 192.168.1.102"
                    value={targetInputs[acct.id] || ''}
                    onChange={(e) => setTargetInputs((prev) => ({ ...prev, [acct.id]: e.target.value }))}
                    onKeyDown={(e) => {
                      if (e.key === 'Enter') void addDirectedTarget(acct);
                    }}
                  />
                  <button className="btn btn-sm" disabled={busyAcct === acct.id} onClick={() => void addDirectedTarget(acct)}>
                    添加
                  </button>
                </div>
                {acct.directedTargets && acct.directedTargets.length > 0 && (
                  <div className="row" style={{ marginTop: 8 }}>
                    {acct.directedTargets.map((ip) => (
                      <span key={ip} className="badge badge-neutral mono" style={{ gap: 6 }}>
                        {ip}
                        <button
                          type="button"
                          onClick={() => void removeDirectedTarget(acct, ip)}
                          style={{ border: 0, background: 'transparent', cursor: 'pointer', padding: 0, display: 'inline-flex' }}
                          aria-label={`移除 ${ip}`}
                        >
                          <X size={11} />
                        </button>
                      </span>
                    ))}
                  </div>
                )}
              </div>

              <div className="row">
                <button className="btn btn-primary btn-sm" onClick={() => void startQR(acct.id)}>
                  <QrCode size={13} /> {acct.authenticated ? '重新扫码' : '扫码绑定'}
                </button>
                <button className="btn btn-sm" onClick={() => onOpenDrive(acct.id)}>
                  <HardDrive size={13} /> 文件空间
                </button>
                <button className="btn btn-sm" onClick={() => onViewBackups(acct.id)}>
                  <FolderOpen size={13} />
                  {(() => {
                    const st = accountStorage.find((x) => x.accountId === acct.id);
                    return st && st.snapshotCount > 0
                      ? `备份 (${st.snapshotCount} · ${formatBytes(st.bytes)})`
                      : '查看备份';
                  })()}
                </button>
                <button className="btn btn-sm" disabled={busyAcct === acct.id} onClick={() => void togglePause(acct)}>
                  {acct.paused ? <Play size={13} /> : <Pause size={13} />}
                  {acct.paused ? '恢复接收' : '暂停接收'}
                </button>
                <button className="btn btn-danger btn-sm" onClick={() => setDeleteTarget(acct)}>
                  <Trash2 size={13} /> 移除
                </button>
              </div>
            </div>
          ))}
        </div>
      )}

      <QRModal
        account={qrAccount}
        onAccountSnapshot={setQrOverride}
        onRetry={startQR}
        onCancel={cancelQR}
        notify={notify}
      />

      {createOpen && (
        <div className="modal-backdrop" onClick={() => setCreateOpen(false)}>
          <div className="modal" style={{ maxWidth: 440 }} onClick={(e) => e.stopPropagation()} role="dialog" aria-modal="true">
            <div className="row-between" style={{ marginBottom: 12 }}>
              <h3 style={{ margin: 0, fontSize: 17, fontWeight: 700 }}>添加小米账号槽位</h3>
              <button className="btn btn-ghost btn-icon" onClick={() => setCreateOpen(false)} aria-label="关闭">
                <X size={15} />
              </button>
            </div>
            <div className="field">
              <label>账号备注名称（可选）</label>
              <input className="input" placeholder="例如：主力机、家人手机" value={newLabel} onChange={(e) => setNewLabel(e.target.value)} />
            </div>
            <div className="field">
              <label>手机端显示的 NAS 名称（可选）</label>
              <input className="input" placeholder="留空使用系统默认名称" value={newDisplayName} onChange={(e) => setNewDisplayName(e.target.value)} />
            </div>
            <div className="field">
              <label>数据存储文件夹（可选，留空自动分配）</label>
              <div className="row" style={{ flexWrap: 'nowrap' }}>
                <input
                  className="input mono"
                  placeholder="例如：MyXiaomi 或 .（根目录）"
                  value={newStorageDir}
                  onChange={(e) => setNewStorageDir(e.target.value)}
                />
                <button type="button" className="btn btn-sm" onClick={() => setPickerMode('create')}>
                  <FolderOpen size={13} /> 选择
                </button>
              </div>
              <div className="stat-sub mono" style={{ marginTop: 6, fontSize: 11.5 }}>
                路径：{newStorageDir.trim() === '.' ? '/storage/（顶层平级）' : `/storage/${newStorageDir.trim() || 'acct-xxxx'}/`}
              </div>
            </div>
            <div className="row" style={{ justifyContent: 'flex-end' }}>
              <button className="btn" onClick={() => setCreateOpen(false)}>取消</button>
              <button
                className="btn"
                disabled={creating}
                onClick={() => void createAccount(false, { label: newLabel, displayName: newDisplayName, storageDirName: newStorageDir })}
              >
                仅创建槽位
              </button>
              <button
                className="btn btn-primary"
                disabled={creating}
                onClick={() => void createAccount(true, { label: newLabel, displayName: newDisplayName, storageDirName: newStorageDir })}
              >
                <QrCode size={14} /> {creating ? '创建中...' : '创建并扫码'}
              </button>
            </div>
          </div>
        </div>
      )}

      {editTarget && (
        <div className="modal-backdrop" onClick={() => setEditTarget(null)}>
          <div className="modal" style={{ maxWidth: 420 }} onClick={(e) => e.stopPropagation()} role="dialog" aria-modal="true">
            <div className="row-between" style={{ marginBottom: 12 }}>
              <h3 style={{ margin: 0, fontSize: 17, fontWeight: 700 }}>编辑账号信息</h3>
              <button className="btn btn-ghost btn-icon" onClick={() => setEditTarget(null)} aria-label="关闭">
                <X size={15} />
              </button>
            </div>
            <div className="field">
              <label>账号备注名称</label>
              <input className="input" value={editLabel} onChange={(e) => setEditLabel(e.target.value)} />
            </div>
            <div className="field">
              <label>手机端显示的 NAS 名称</label>
              <input className="input" value={editDisplayName} onChange={(e) => setEditDisplayName(e.target.value)} />
            </div>
            <div className="field">
              <label>数据存储文件夹</label>
              <div className="row" style={{ flexWrap: 'nowrap' }}>
                <input
                  className="input mono"
                  value={editStorageDir}
                  onChange={(e) => setEditStorageDir(e.target.value)}
                  placeholder=". 表示主存储根目录"
                />
                <button type="button" className="btn btn-sm" onClick={() => setPickerMode('edit')}>
                  <FolderOpen size={13} /> 选择
                </button>
              </div>
              <div className="stat-sub" style={{ marginTop: 5, fontSize: 11.5 }}>
                切换目录会重启该账号服务，不会删除原目录中的任何文件。
              </div>
            </div>
            <div className="row" style={{ justifyContent: 'flex-end' }}>
              <button className="btn" onClick={() => setEditTarget(null)}>取消</button>
              <button
                className="btn btn-primary"
                disabled={savingEdit}
                onClick={async () => {
                  setSavingEdit(true);
                  try {
                    const payload: Record<string, string> = {
                      label: editLabel.trim(),
                      displayName: editDisplayName.trim(),
                    };
                    if (editStorageDir.trim() && editStorageDir.trim() !== editTarget.storageDirName) {
                      payload.storageDirName = editStorageDir.trim();
                    }
                    await apiFetch(`/api/v1/accounts/${editTarget.id}`, {
                      method: 'PATCH',
                      body: JSON.stringify(payload),
                    });
                    setEditTarget(null);
                    await onRefresh();
                    notify('ok', '账号信息已更新');
                  } catch (e: unknown) {
                    notify('err', e instanceof Error ? e.message : '更新失败');
                  } finally {
                    setSavingEdit(false);
                  }
                }}
              >
                {savingEdit ? '保存中...' : '保存'}
              </button>
            </div>
          </div>
        </div>
      )}

      <FolderPickerModal
        open={pickerMode !== null}
        currentAccountId={pickerMode === 'edit' ? editTarget?.id : undefined}
        initialValue={pickerMode === 'edit' ? editStorageDir : newStorageDir}
        onSelect={(val) => {
          if (pickerMode === 'edit') setEditStorageDir(val);
          else setNewStorageDir(val);
        }}
        onClose={() => setPickerMode(null)}
        notify={notify}
      />

      <ConfirmModal
        open={Boolean(deleteTarget)}
        title="移除小米账号槽位"
        message={deleteTarget ? `确认移除「${deleteTarget.label}」？将停止该账号的发现与存储进程并清理云端授权凭证。` : ''}
        confirmText="确认移除"
        danger
        checkboxLabel={
          deleteTarget?.storageDirName === '.'
            ? '同时清理 HyperVault 管理的备份与回收站目录（保留宿主机挂载根目录）'
            : '同时永久删除该账号目录下的所有备份文件'
        }
        defaultChecked={false}
        onCancel={() => setDeleteTarget(null)}
        onConfirm={async (deleteData) => {
          if (!deleteTarget) return;
          try {
            await apiFetch(`/api/v1/accounts/${deleteTarget.id}?deleteData=${deleteData ? 'true' : 'false'}`, {
              method: 'DELETE',
            });
            setDeleteTarget(null);
            await onRefresh();
            notify('ok', '账号已移除');
          } catch (e: unknown) {
            notify('err', e instanceof Error ? e.message : '移除失败');
          }
        }}
      />
    </div>
  );
}
