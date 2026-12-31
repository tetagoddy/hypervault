import { useEffect, useRef, useState } from 'react';
import { Bell, Copy, Lock, Monitor, Moon, Send, Settings as SettingsIcon, ShieldCheck, Sun } from 'lucide-react';
import { apiFetch, copyToClipboard, ProtocolSettings, SettingsData, ThemePref, WebhookConfig } from '../api';
import { SegmentedControl } from '../components/SegmentedControl';
import { Switch } from '../components/Switch';

const DEFAULT_PROTOCOL: ProtocolSettings = {
  peerIdleTimeoutSec: 3600,
  unauthIdleTimeoutSec: 15,
  smbActivityKeepalive: true,
  asyncRemoveDirectory: true,
  hideNonMobilePeers: false,
};

const IDLE_PRESETS: { label: string; value: number }[] = [
  { label: '10 分钟', value: 600 },
  { label: '30 分钟', value: 1800 },
  { label: '1 小时', value: 3600 },
  { label: '2 小时', value: 7200 },
  { label: '永不超时', value: 0 },
];

export function SettingsPage({
  themePref,
  setThemePref,
  onRefreshCore,
  onAuthChanged,
  notify,
}: {
  themePref: ThemePref;
  setThemePref: (t: ThemePref) => void;
  onRefreshCore: () => Promise<void>;
  onAuthChanged: () => Promise<void>;
  notify: (k: 'ok' | 'err' | 'info', t: string) => void;
}) {
  const [displayName, setDisplayName] = useState('HyperVault NAS');
  const [syncAccounts, setSyncAccounts] = useState(true);
  const [cidrs, setCidrs] = useState('');
  const [lowSpaceWarnGb, setLowSpaceWarnGb] = useState(50);
  const [webhook, setWebhook] = useState<WebhookConfig>({
    enabled: false,
    url: '',
    preset: 'generic',
    onBackupDone: true,
    onRetentionRun: true,
    onLowSpace: true,
  });
  const [protocol, setProtocol] = useState<ProtocolSettings>(DEFAULT_PROTOCOL);

  const [webUser, setWebUser] = useState('admin');
  const [password, setPassword] = useState('');
  const [authReq, setAuthReq] = useState(false);
  const [paths, setPaths] = useState({
    dataDir: '/data',
    storageDir: '/storage',
    backupDir: '/backups',
    runDir: '/run/hypervault',
    sharedDir: '/share',
    sharedAvailable: false,
  });
  const [savingGeneral, setSavingGeneral] = useState(false);
  const [testingHook, setTestingHook] = useState(false);
  const [savingAuth, setSavingAuth] = useState(false);
  const [savedSig, setSavedSig] = useState('');
  const [savedSnapshot, setSavedSnapshot] = useState<{
    displayName: string;
    cidrs: string;
    lowSpaceWarnGb: number;
    webhook: WebhookConfig;
    protocol: ProtocolSettings;
  } | null>(null);
  const hookUrlRef = useRef<HTMLInputElement>(null);

  useEffect(() => {
    void apiFetch<SettingsData>('/api/v1/settings')
      .then((s) => {
        const cidrText = (s.allowCidrs || []).join('\n');
        const warnGb = s.lowSpaceWarnGb ?? 50;
        const wh = s.webhook || {
          enabled: false,
          url: '',
          preset: 'generic' as const,
          onBackupDone: true,
          onRetentionRun: true,
          onLowSpace: true,
        };
        const proto: ProtocolSettings = { ...DEFAULT_PROTOCOL, ...(s.protocol || {}) };
        setDisplayName(s.displayName);
        setCidrs(cidrText);
        setLowSpaceWarnGb(warnGb);
        setWebhook(wh);
        setProtocol(proto);
        setWebUser(s.webUser || 'admin');
        setAuthReq(s.authRequired);
        setPaths({
          dataDir: s.dataDir,
          storageDir: s.storageDir || s.backupDir,
          backupDir: s.backupDir,
          runDir: s.runDir,
          sharedDir: s.sharedDir || '/share',
          sharedAvailable: Boolean(s.sharedAvailable),
        });
        setSavedSnapshot({ displayName: s.displayName, cidrs: cidrText, lowSpaceWarnGb: warnGb, webhook: wh, protocol: proto });
        setSavedSig(JSON.stringify({ displayName: s.displayName, cidrs: cidrText, lowSpaceWarnGb: warnGb, webhook: wh, protocol: proto }));
      })
      .catch((e: unknown) => notify('err', e instanceof Error ? e.message : '加载设置失败'));
  }, [notify]);

  const dirty =
    savedSig !== '' &&
    savedSig !== JSON.stringify({ displayName, cidrs, lowSpaceWarnGb, webhook, protocol });

  const saveGeneralAndWebhook = async () => {
    const cidrList = cidrs.split(/\s+/).filter(Boolean);
    for (const item of cidrList) {
      if (!item.includes('/') && !/^[\d.:]+$/.test(item)) {
        notify('err', `CIDR 格式无效：${item}`);
        return;
      }
    }
    const peerSec = Math.round(Number(protocol.peerIdleTimeoutSec) || 0);
    if (peerSec !== 0 && (peerSec < 60 || peerSec > 86400)) {
      notify('err', '设备空闲超时须为 0（永不超时）或 60～86400 秒');
      return;
    }
    const unauthSec = Math.round(Number(protocol.unauthIdleTimeoutSec) || 0);
    if (unauthSec < 5 || unauthSec > 300) {
      notify('err', '未认证探测超时须在 5～300 秒之间');
      return;
    }
    const normalizedProto: ProtocolSettings = {
      ...protocol,
      peerIdleTimeoutSec: peerSec,
      unauthIdleTimeoutSec: unauthSec,
    };
    setSavingGeneral(true);
    try {
      await apiFetch('/api/v1/settings', {
        method: 'PUT',
        body: JSON.stringify({
          displayName,
          allowCidrs: cidrList,
          lowSpaceWarnGb: Math.max(0, Number(lowSpaceWarnGb) || 0),
          webhook,
          protocol: normalizedProto,
          syncDisplayNameToAccounts: syncAccounts,
        }),
      });
      await onRefreshCore();
      setProtocol(normalizedProto);
      setSavedSnapshot({ displayName, cidrs, lowSpaceWarnGb, webhook, protocol: normalizedProto });
      setSavedSig(JSON.stringify({ displayName, cidrs, lowSpaceWarnGb, webhook, protocol: normalizedProto }));
      notify('ok', syncAccounts ? '设置已保存并同步到所有账号' : '设置已保存并实时生效');
    } catch (e: unknown) {
      notify('err', e instanceof Error ? e.message : '保存失败');
    } finally {
      setSavingGeneral(false);
    }
  };

  return (
    <div className="hv-page">
      <div className="page-header">
        <div>
          <div className="row" style={{ gap: 10 }}>
            <h1 className="page-title">系统设置</h1>
            {dirty && <span className="badge badge-warn">有未保存改动</span>}
          </div>
          <p className="page-desc">调整广播名称、外观主题、空间提醒、传输保护、消息推送与访问安全。</p>
        </div>
        <div className="row">
          {dirty && savedSnapshot && (
            <button
              className="btn"
              onClick={() => {
                setDisplayName(savedSnapshot.displayName);
                setCidrs(savedSnapshot.cidrs);
                setLowSpaceWarnGb(savedSnapshot.lowSpaceWarnGb);
                setWebhook(savedSnapshot.webhook);
                setProtocol(savedSnapshot.protocol);
              }}
            >
              放弃修改
            </button>
          )}
          <button className="btn btn-primary" disabled={savingGeneral || !dirty} onClick={() => void saveGeneralAndWebhook()}>
            {savingGeneral ? '保存中...' : '保存全部更改'}
          </button>
        </div>
      </div>

      <div className="grid-2 hv-stagger" style={{ alignItems: 'start' }}>
        <div style={{ display: 'grid', gap: 16 }}>
          <div className="card">
            <h3 className="card-title"><SettingsIcon size={15} style={{ color: 'var(--accent-text)' }} /> 常规与访问控制</h3>
            <div className="field">
              <label>默认 NAS 广播名称</label>
              <input className="input" value={displayName} onChange={(e) => setDisplayName(e.target.value)} />
              <div style={{ marginTop: 10 }}>
                <Switch checked={syncAccounts} onChange={setSyncAccounts} label="保存时同步更新已创建账号的广播名" />
              </div>
            </div>

            <div className="field">
              <label>界面外观</label>
              <SegmentedControl
                value={themePref}
                options={[
                  { value: 'system', label: <><Monitor size={12} /> 跟随系统</> },
                  { value: 'light', label: <><Sun size={12} /> 浅色</> },
                  { value: 'dark', label: <><Moon size={12} /> 深色</> },
                ]}
                onChange={setThemePref}
              />
            </div>

            <div className="field">
              <label>磁盘低空间提醒阈值 (GB，0 表示关闭)</label>
              <input
                className="input num"
                type="number"
                min={0}
                value={lowSpaceWarnGb}
                onChange={(e) => setLowSpaceWarnGb(Number(e.target.value))}
              />
            </div>

            <div className="field">
              <label>允许访问 Web 界面的网段（CIDR，每行一条）</label>
              <textarea className="textarea mono" rows={4} value={cidrs} onChange={(e) => setCidrs(e.target.value)} />
            </div>
          </div>

          <div className="card">
            <div className="row-between" style={{ marginBottom: 14 }}>
              <h3 className="card-title" style={{ margin: 0 }}>
                <ShieldCheck size={15} style={{ color: 'var(--accent-text)' }} /> 连接与传输保护
              </h3>
              <span className="badge badge-ok">实时生效，无需重启</span>
            </div>

            <div className="field">
              <label>已认证设备息屏空闲超时（秒，0 为永不超时）</label>
              <div className="row" style={{ gap: 6, marginBottom: 8, flexWrap: 'wrap' }}>
                {IDLE_PRESETS.map((preset) => (
                  <button
                    key={preset.value}
                    type="button"
                    className={`btn btn-sm ${protocol.peerIdleTimeoutSec === preset.value ? 'btn-primary' : ''}`}
                    style={{ borderRadius: 999 }}
                    onClick={() => setProtocol({ ...protocol, peerIdleTimeoutSec: preset.value })}
                  >
                    {preset.label}
                  </button>
                ))}
              </div>
              <input
                className="input num"
                type="number"
                min={0}
                max={86400}
                value={protocol.peerIdleTimeoutSec}
                onChange={(e) => setProtocol({ ...protocol, peerIdleTimeoutSec: Number(e.target.value) })}
              />
              <div className="stat-sub" style={{ marginTop: 6, fontSize: 12 }}>
                大应用息屏打包间隔可能超过 10 分钟，推荐 1 小时（3600 秒）或永不超时。
              </div>
            </div>

            <div className="field">
              <label>未认证探测清理超时（秒，5～300）</label>
              <input
                className="input num"
                type="number"
                min={5}
                max={300}
                value={protocol.unauthIdleTimeoutSec}
                onChange={(e) => setProtocol({ ...protocol, unauthIdleTimeoutSec: Number(e.target.value) })}
              />
            </div>

            <div style={{ display: 'grid', gap: 12, marginBottom: 16 }}>
              <div>
                <Switch
                  checked={protocol.smbActivityKeepalive}
                  onChange={(v) => setProtocol({ ...protocol, smbActivityKeepalive: v })}
                  label="SMB3 传输活跃保活"
                />
                <div className="stat-sub" style={{ fontSize: 12, marginTop: 3 }}>
                  活跃 SMB 连接或传输流量自动续期会话，防止大文件备份中被超时断开。
                </div>
              </div>
              <div>
                <Switch
                  checked={protocol.asyncRemoveDirectory}
                  onChange={(v) => setProtocol({ ...protocol, asyncRemoveDirectory: v })}
                  label="异步目录清理"
                />
                <div className="stat-sub" style={{ fontSize: 12, marginTop: 3 }}>
                  取消未完成大备份时在后台线程池删除，不阻塞 DFS 通道响应。
                </div>
              </div>
              <div>
                <Switch
                  checked={protocol.hideNonMobilePeers}
                  onChange={(v) => setProtocol({ ...protocol, hideNonMobilePeers: v })}
                  label="隐藏同账号电脑节点"
                />
                <div className="stat-sub" style={{ fontSize: 12, marginTop: 3 }}>
                  概览与设备列表仅展示手机/平板，隐藏局域网小米电脑管家节点。
                </div>
              </div>
            </div>
          </div>
        </div>

        <div style={{ display: 'grid', gap: 16 }}>
          {/* Webhook Notification */}
          <div className="card">
            <div className="row-between" style={{ marginBottom: 14 }}>
              <h3 className="card-title" style={{ margin: 0 }}>
                <Bell size={15} style={{ color: 'var(--accent-text)' }} /> 事件通知（Webhook）
              </h3>
              <Switch checked={webhook.enabled} onChange={(enabled) => setWebhook({ ...webhook, enabled })} />
            </div>

            <div className="grid-2" style={{ gap: 10 }}>
              <div className="field">
                <label>推送通道格式</label>
                <select
                  className="select"
                  value={webhook.preset}
                  onChange={(e) => setWebhook({ ...webhook, preset: e.target.value as WebhookConfig['preset'] })}
                >
                  <option value="generic">通用 JSON</option>
                  <option value="bark">Bark</option>
                  <option value="feishu">飞书机器人</option>
                  <option value="dingtalk">钉钉机器人</option>
                  <option value="wechat">企业微信机器人</option>
                  <option value="ntfy">ntfy</option>
                </select>
              </div>
              <div className="field">
                <label>推送地址 (URL)</label>
                <input
                  ref={hookUrlRef}
                  className="input mono"
                  placeholder="https://..."
                  value={webhook.url}
                  onChange={(e) => setWebhook({ ...webhook, url: e.target.value })}
                />
              </div>
            </div>

            <div className="row" style={{ marginBottom: 16, gap: 16 }}>
              <Switch checked={webhook.onBackupDone} onChange={(v) => setWebhook({ ...webhook, onBackupDone: v })} label="备份完成" />
              <Switch checked={webhook.onRetentionRun} onChange={(v) => setWebhook({ ...webhook, onRetentionRun: v })} label="定时清理" />
              <Switch checked={webhook.onLowSpace} onChange={(v) => setWebhook({ ...webhook, onLowSpace: v })} label="空间不足" />
            </div>

            <div className="row">
              <button
                className="btn btn-sm"
                disabled={testingHook}
                onClick={async () => {
                  if (!webhook.url.trim()) {
                    hookUrlRef.current?.focus();
                    notify('info', '请先填写推送地址');
                    return;
                  }
                  setTestingHook(true);
                  try {
                    await apiFetch('/api/v1/settings/webhook/test', {
                      method: 'POST',
                      body: JSON.stringify({ url: webhook.url, preset: webhook.preset }),
                    });
                    notify('ok', '测试通知已发送');
                  } catch (e: unknown) {
                    notify('err', e instanceof Error ? e.message : '发送失败');
                  } finally {
                    setTestingHook(false);
                  }
                }}
              >
                <Send size={12} /> {testingHook ? '发送中...' : '发送测试通知'}
              </button>
            </div>
          </div>

          {/* Auth & Paths */}
          <div className="card">
            <div className="row-between" style={{ marginBottom: 14 }}>
              <h3 className="card-title" style={{ margin: 0 }}>
                <Lock size={15} style={{ color: 'var(--accent-text)' }} /> Web 登录保护
              </h3>
              <Switch checked={authReq} onChange={setAuthReq} />
            </div>
            <div className="grid-2" style={{ gap: 10 }}>
              <div className="field">
                <label>用户名</label>
                <input className="input" value={webUser} onChange={(e) => setWebUser(e.target.value)} />
              </div>
              <div className="field">
                <label>新密码（至少 6 位）</label>
                <input
                  className="input"
                  type="password"
                  value={password}
                  onChange={(e) => setPassword(e.target.value)}
                  placeholder="关闭保护时可留空"
                />
              </div>
            </div>
            <button
              className="btn btn-primary btn-sm"
              disabled={savingAuth}
              onClick={async () => {
                if (authReq && password.length < 6) {
                  notify('err', '开启保护时请输入至少 6 位密码');
                  return;
                }
                setSavingAuth(true);
                try {
                  await apiFetch('/api/v1/settings/password', {
                    method: 'POST',
                    body: JSON.stringify({ username: webUser, password, authRequired: authReq }),
                  });
                  setPassword('');
                  await onAuthChanged();
                  notify('ok', authReq ? '已开启密码保护' : '已关闭密码保护');
                } catch (e: unknown) {
                  notify('err', e instanceof Error ? e.message : '更新失败');
                } finally {
                  setSavingAuth(false);
                }
              }}
            >
              {savingAuth ? '更新中...' : '更新安全设置'}
            </button>

            <div style={{ marginTop: 16, paddingTop: 12, borderTop: '1px solid var(--border)', display: 'grid', gap: 5, fontSize: 12 }}>
              {[
                ['配置目录', paths.dataDir],
                ['主存储目录', paths.storageDir],
                ['运行隔离目录', paths.runDir],
              ].map(([k, v]) => (
                <div key={k} className="row-between">
                  <span className="stat-sub">{k}</span>
                  <button
                    className="btn btn-ghost btn-sm mono"
                    style={{ padding: '2px 8px', fontSize: 11.5, borderRadius: 999 }}
                    onClick={async () => {
                      const ok = await copyToClipboard(v);
                      notify(ok ? 'ok' : 'err', ok ? `已复制 ${v}` : '复制失败');
                    }}
                  >
                    {v} <Copy size={11} />
                  </button>
                </div>
              ))}
              <div className="row-between">
                <span className="stat-sub">
                  宿主机共享卷{' '}
                  <span className={`badge ${paths.sharedAvailable ? 'badge-ok' : 'badge-neutral'}`} style={{ marginLeft: 4, fontSize: 10, padding: '1px 6px' }}>
                    {paths.sharedAvailable ? '已挂载' : '未挂载'}
                  </span>
                </span>
                <button
                  className="btn btn-ghost btn-sm mono"
                  style={{ padding: '2px 8px', fontSize: 11.5, borderRadius: 999 }}
                  onClick={async () => {
                    const ok = await copyToClipboard(paths.sharedDir);
                    notify(ok ? 'ok' : 'err', ok ? `已复制 ${paths.sharedDir}` : '复制失败');
                  }}
                >
                  {paths.sharedDir} <Copy size={11} />
                </button>
              </div>
            </div>
          </div>
        </div>
      </div>
    </div>
  );
}
