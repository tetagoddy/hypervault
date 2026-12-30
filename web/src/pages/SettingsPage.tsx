import { useEffect, useState } from 'react';
import { Bell, Copy, Lock, Monitor, Moon, Send, Settings as SettingsIcon, Sun } from 'lucide-react';
import { apiFetch, copyToClipboard, SettingsData, ThemePref, WebhookConfig } from '../api';

export function SettingsPage({
  themePref,
  setThemePref,
  onRefreshCore,
  notify,
}: {
  themePref: ThemePref;
  setThemePref: (t: ThemePref) => void;
  onRefreshCore: () => Promise<void>;
  notify: (k: 'ok' | 'err' | 'info', t: string) => void;
}) {
  const [displayName, setDisplayName] = useState('HyperVault NAS');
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

  const [webUser, setWebUser] = useState('admin');
  const [password, setPassword] = useState('');
  const [authReq, setAuthReq] = useState(false);
  const [paths, setPaths] = useState({ dataDir: '/data', backupDir: '/backups', runDir: '/run/hypervault' });
  const [testingHook, setTestingHook] = useState(false);

  useEffect(() => {
    void apiFetch<SettingsData>('/api/v1/settings').then((s) => {
      setDisplayName(s.displayName);
      setCidrs((s.allowCidrs || []).join('\n'));
      setLowSpaceWarnGb(s.lowSpaceWarnGb ?? 50);
      if (s.webhook) setWebhook(s.webhook);
      setWebUser(s.webUser || 'admin');
      setAuthReq(s.authRequired);
      setPaths({ dataDir: s.dataDir, backupDir: s.backupDir, runDir: s.runDir });
    });
  }, []);

  const saveGeneralAndWebhook = async () => {
    try {
      await apiFetch('/api/v1/settings', {
        method: 'PUT',
        body: JSON.stringify({
          displayName,
          allowCidrs: cidrs.split(/\s+/).filter(Boolean),
          lowSpaceWarnGb: Number(lowSpaceWarnGb) || 0,
          webhook,
        }),
      });
      await onRefreshCore();
      notify('ok', '设置已保存');
    } catch (e: unknown) {
      notify('err', e instanceof Error ? e.message : '保存失败');
    }
  };

  return (
    <div>
      <div className="page-header">
        <div>
          <h1 className="page-title">系统设置</h1>
          <p className="page-desc">调整广播名称、外观主题、空间提醒、消息推送与访问安全。</p>
        </div>
      </div>

      <div className="grid-2" style={{ alignItems: 'start' }}>
        <div className="card">
          <h3 className="card-title"><SettingsIcon size={15} /> 常规与访问控制</h3>
          <div className="field">
            <label>默认 NAS 广播名称</label>
            <input className="input" value={displayName} onChange={(e) => setDisplayName(e.target.value)} />
          </div>

          <div className="field">
            <label>界面外观</label>
            <div className="segmented">
              <button type="button" className={themePref === 'system' ? 'active' : ''} onClick={() => setThemePref('system')}>
                <Monitor size={12} style={{ verticalAlign: -1, marginRight: 4 }} />跟随系统
              </button>
              <button type="button" className={themePref === 'light' ? 'active' : ''} onClick={() => setThemePref('light')}>
                <Sun size={12} style={{ verticalAlign: -1, marginRight: 4 }} />浅色
              </button>
              <button type="button" className={themePref === 'dark' ? 'active' : ''} onClick={() => setThemePref('dark')}>
                <Moon size={12} style={{ verticalAlign: -1, marginRight: 4 }} />深色
              </button>
            </div>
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

          <button className="btn btn-primary" onClick={() => void saveGeneralAndWebhook()}>
            保存常规设置
          </button>
        </div>

        <div style={{ display: 'grid', gap: 16 }}>
          {/* Webhook Notification */}
          <div className="card">
            <h3 className="card-title"><Bell size={15} /> 事件通知（Webhook）</h3>
            <label className="row" style={{ marginBottom: 14, cursor: 'pointer', fontWeight: 500 }}>
              <input
                type="checkbox"
                checked={webhook.enabled}
                onChange={(e) => setWebhook({ ...webhook, enabled: e.target.checked })}
              />
              <span>启用消息推送</span>
            </label>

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
                  className="input mono"
                  placeholder="https://..."
                  value={webhook.url}
                  onChange={(e) => setWebhook({ ...webhook, url: e.target.value })}
                />
              </div>
            </div>

            <div className="row" style={{ marginBottom: 14, gap: 14 }}>
              <label className="row" style={{ cursor: 'pointer', fontSize: 13 }}>
                <input
                  type="checkbox"
                  checked={webhook.onBackupDone}
                  onChange={(e) => setWebhook({ ...webhook, onBackupDone: e.target.checked })}
                />
                <span>备份完成</span>
              </label>
              <label className="row" style={{ cursor: 'pointer', fontSize: 13 }}>
                <input
                  type="checkbox"
                  checked={webhook.onRetentionRun}
                  onChange={(e) => setWebhook({ ...webhook, onRetentionRun: e.target.checked })}
                />
                <span>定时清理</span>
              </label>
              <label className="row" style={{ cursor: 'pointer', fontSize: 13 }}>
                <input
                  type="checkbox"
                  checked={webhook.onLowSpace}
                  onChange={(e) => setWebhook({ ...webhook, onLowSpace: e.target.checked })}
                />
                <span>空间不足</span>
              </label>
            </div>

            <div className="row">
              <button className="btn btn-primary btn-sm" onClick={() => void saveGeneralAndWebhook()}>
                保存推送配置
              </button>
              <button
                className="btn btn-sm"
                disabled={testingHook || !webhook.url.trim()}
                onClick={async () => {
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
            <h3 className="card-title"><Lock size={15} /> Web 登录保护</h3>
            <label className="row" style={{ marginBottom: 14, cursor: 'pointer', fontWeight: 500 }}>
              <input type="checkbox" checked={authReq} onChange={(e) => setAuthReq(e.target.checked)} />
              <span>访问界面需要输入密码</span>
            </label>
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
              onClick={async () => {
                try {
                  await apiFetch('/api/v1/settings/password', {
                    method: 'POST',
                    body: JSON.stringify({ username: webUser, password, authRequired: authReq }),
                  });
                  setPassword('');
                  notify('ok', authReq ? '已开启密码保护' : '已关闭密码保护');
                } catch (e: unknown) {
                  notify('err', e instanceof Error ? e.message : '更新失败');
                }
              }}
            >
              更新安全设置
            </button>

            <div style={{ marginTop: 16, paddingTop: 12, borderTop: '1px solid var(--border)', display: 'grid', gap: 5, fontSize: 12 }}>
              {[
                ['配置目录', paths.dataDir],
                ['备份目录', paths.backupDir],
                ['运行隔离目录', paths.runDir],
              ].map(([k, v]) => (
                <div key={k} className="row-between">
                  <span className="stat-sub">{k}</span>
                  <button
                    className="btn-ghost btn-sm mono"
                    style={{ padding: '2px 6px', fontSize: 11.5 }}
                    onClick={async () => {
                      const ok = await copyToClipboard(v);
                      notify(ok ? 'ok' : 'err', ok ? `已复制 ${v}` : '复制失败');
                    }}
                  >
                    {v} <Copy size={11} />
                  </button>
                </div>
              ))}
            </div>
          </div>
        </div>
      </div>
    </div>
  );
}
