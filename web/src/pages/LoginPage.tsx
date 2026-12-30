import { useState } from 'react';
import { apiFetch } from '../api';
import logoSvg from '../assets/logo.svg';

export function LoginPage({ onSuccess }: { onSuccess: () => void }) {
  const [username, setUsername] = useState('admin');
  const [password, setPassword] = useState('');
  const [err, setErr] = useState('');
  const [busy, setBusy] = useState(false);

  const submit = async (e: React.FormEvent) => {
    e.preventDefault();
    setErr('');
    setBusy(true);
    try {
      await apiFetch('/api/v1/auth/login', {
        method: 'POST',
        body: JSON.stringify({ username, password }),
      });
      onSuccess();
    } catch (ex: unknown) {
      setErr(ex instanceof Error ? ex.message : '登录失败');
    } finally {
      setBusy(false);
    }
  };

  return (
    <div className="login-wrap">
      <form className="card login-card" onSubmit={submit}>
        <div className="row" style={{ marginBottom: 18 }}>
          <img src={logoSvg} alt="HyperVault" style={{ width: 34, height: 34 }} />
          <div>
            <div style={{ fontSize: 16, fontWeight: 700, lineHeight: 1.2 }}>HyperVault</div>
            <div className="stat-sub">请输入管理凭据继续访问</div>
          </div>
        </div>

        {err && (
          <div className="banner banner-warn" style={{ marginBottom: 14, color: 'var(--danger)', background: 'var(--danger-soft)' }}>
            {err}
          </div>
        )}

        <div className="field">
          <label>用户名</label>
          <input className="input" value={username} onChange={(e) => setUsername(e.target.value)} autoFocus />
        </div>
        <div className="field">
          <label>密码</label>
          <input className="input" type="password" value={password} onChange={(e) => setPassword(e.target.value)} />
        </div>
        <button className="btn btn-primary" style={{ width: '100%', padding: '9px 14px' }} disabled={busy}>
          {busy ? '正在验证...' : '登录'}
        </button>
      </form>
    </div>
  );
}
