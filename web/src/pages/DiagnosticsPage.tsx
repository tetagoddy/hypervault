import { useCallback, useEffect, useRef, useState } from 'react';
import { CheckCircle2, AlertTriangle, XCircle, Copy, Download, Pause, Play, RefreshCw } from 'lucide-react';
import { AccountView, apiFetch, copyToClipboard, LogEntry, SelfTestReport } from '../api';

export function DiagnosticsPage({
  accounts,
  notify,
}: {
  accounts: AccountView[];
  notify: (k: 'ok' | 'err' | 'info', t: string) => void;
}) {
  const [selfTest, setSelfTest] = useState<SelfTestReport | null>(null);
  const [testing, setTesting] = useState(false);

  const [logs, setLogs] = useState<LogEntry[]>([]);
  const [sseConnected, setSseConnected] = useState(false);
  const [level, setLevel] = useState<'all' | 'info' | 'warn' | 'error'>('all');
  const [acct, setAcct] = useState('');
  const [search, setSearch] = useState('');
  const [paused, setPaused] = useState(false);
  const pausedRef = useRef(paused);
  const boxRef = useRef<HTMLDivElement>(null);
  pausedRef.current = paused;

  const runSelfTest = useCallback(async () => {
    setTesting(true);
    try {
      const res = await apiFetch<SelfTestReport>('/api/v1/diagnostics/selftest');
      setSelfTest(res);
    } catch (e: unknown) {
      notify('err', e instanceof Error ? e.message : '自检失败');
    } finally {
      setTesting(false);
    }
  }, [notify]);

  useEffect(() => {
    void runSelfTest();
  }, [runSelfTest]);

  useEffect(() => {
    const es = new EventSource('/api/v1/diagnostics/stream', { withCredentials: true });
    es.onopen = () => setSseConnected(true);
    es.onerror = () => setSseConnected(false);
    es.onmessage = (evt) => {
      setSseConnected(true);
      if (pausedRef.current) return;
      try {
        const entry: LogEntry = JSON.parse(evt.data);
        setLogs((prev) => {
          const next = [...prev, entry];
          return next.length > 500 ? next.slice(next.length - 500) : next;
        });
      } catch {
        // ignore keepalive
      }
    };
    return () => es.close();
  }, []);

  useEffect(() => {
    if (!paused && boxRef.current) {
      boxRef.current.scrollTop = boxRef.current.scrollHeight;
    }
  }, [logs, paused]);

  const filtered = logs.filter((l) => {
    if (level !== 'all' && l.level !== level) return false;
    if (acct && l.accountId !== acct) return false;
    if (search && !`${l.source} ${l.message} ${JSON.stringify(l.data || {})}`.toLowerCase().includes(search.toLowerCase())) {
      return false;
    }
    return true;
  });

  return (
    <div>
      <div className="page-header">
        <div>
          <h1 className="page-title">运行诊断</h1>
          <p className="page-desc">检查网络端口、目录权限与存储可用性，并实时观察设备连接事件。</p>
        </div>
      </div>

      {/* Self-test card */}
      <div className="card" style={{ marginBottom: 16 }}>
        <div className="row-between" style={{ marginBottom: 12 }}>
          <div className="row">
            <h3 className="card-title" style={{ margin: 0 }}>系统自检</h3>
            {selfTest && (
              <span className={`badge ${selfTest.overall === 'ok' ? 'badge-ok' : selfTest.overall === 'warn' ? 'badge-warn' : 'badge-danger'}`}>
                {selfTest.overall === 'ok' ? '全部正常' : selfTest.overall === 'warn' ? '存在提示项' : '存在异常'}
              </span>
            )}
          </div>
          <button className="btn btn-sm" disabled={testing} onClick={() => void runSelfTest()}>
            <RefreshCw size={12} /> {testing ? '检查中...' : '重新检查'}
          </button>
        </div>

        {!selfTest ? (
          <div className="empty-state" style={{ padding: 18 }}>正在执行系统检查...</div>
        ) : (
          <div className="grid-2" style={{ gap: 10 }}>
            {selfTest.checks.map((c) => (
              <div
                key={c.id}
                style={{
                  display: 'flex',
                  alignItems: 'flex-start',
                  gap: 10,
                  padding: '10px 12px',
                  borderRadius: 8,
                  background: 'var(--bg-subtle)',
                }}
              >
                <span style={{ marginTop: 2, flexShrink: 0, color: c.status === 'ok' ? 'var(--ok)' : c.status === 'warn' ? 'var(--warn)' : 'var(--danger)' }}>
                  {c.status === 'ok' ? <CheckCircle2 size={16} /> : c.status === 'warn' ? <AlertTriangle size={16} /> : <XCircle size={16} />}
                </span>
                <div style={{ minWidth: 0 }}>
                  <div style={{ fontSize: 13, fontWeight: 600 }}>{c.name}</div>
                  <div className="stat-sub" style={{ marginTop: 2, wordBreak: 'break-word' }}>{c.detail}</div>
                </div>
              </div>
            ))}
          </div>
        )}
      </div>

      {/* Live SSE Log Console */}
      <div className="card">
        <div className="row-between" style={{ marginBottom: 12 }}>
          <div className="row">
            <h3 className="card-title" style={{ margin: 0 }}>实时事件流</h3>
            <span className="badge badge-neutral">
              <span className={`dot ${sseConnected ? 'ok' : 'warn'}`} />
              {sseConnected ? '已连接' : '连接中'}
            </span>
          </div>
          <div className="row">
            <button className="btn btn-sm" onClick={() => setPaused((p) => !p)}>
              {paused ? <Play size={13} /> : <Pause size={13} />} {paused ? '继续' : '暂停'}
            </button>
            <button
              className="btn btn-sm"
              onClick={async () => {
                const txt = filtered
                  .map((l) => `[${l.ts}] [${l.level}] [${l.source}] ${l.message} ${l.data ? JSON.stringify(l.data) : ''}`)
                  .join('\n');
                const ok = await copyToClipboard(txt);
                notify(ok ? 'ok' : 'err', ok ? '已复制当前日志' : '复制失败');
              }}
            >
              <Copy size={13} /> 复制
            </button>
            <button className="btn btn-sm" onClick={() => setLogs([])}>清屏</button>
            <a className="btn btn-primary btn-sm" href="/api/v1/diagnostics/export">
              <Download size={13} /> 导出 JSONL
            </a>
          </div>
        </div>

        <div className="row" style={{ marginBottom: 12 }}>
          <div className="segmented">
            <button className={level === 'all' ? 'active' : ''} onClick={() => setLevel('all')}>全部</button>
            <button className={level === 'info' ? 'active' : ''} onClick={() => setLevel('info')}>INFO</button>
            <button className={level === 'warn' ? 'active' : ''} onClick={() => setLevel('warn')}>WARN</button>
            <button className={level === 'error' ? 'active' : ''} onClick={() => setLevel('error')}>ERROR</button>
          </div>
          <select className="select" style={{ width: 170, padding: '6px 10px', fontSize: 12.5 }} value={acct} onChange={(e) => setAcct(e.target.value)}>
            <option value="">全部账号</option>
            {accounts.map((a) => (
              <option key={a.id} value={a.id}>{a.label}</option>
            ))}
          </select>
          <input
            className="input"
            style={{ maxWidth: 240, padding: '6px 10px', fontSize: 12.5 }}
            placeholder="过滤关键词..."
            value={search}
            onChange={(e) => setSearch(e.target.value)}
          />
        </div>

        <div className="log-console" ref={boxRef}>
          {filtered.map((l) => (
            <div key={`${l.seq}-${l.ts}`} className={`log-line log-${l.level}`}>
              [{l.ts.slice(11, 19)}] [{l.level.toUpperCase()}] [{l.source}
              {l.accountId ? `:${l.accountId}` : ''}] {l.message} {l.data ? JSON.stringify(l.data) : ''}
            </div>
          ))}
          {filtered.length === 0 && <div style={{ opacity: 0.6 }}>等待日志事件...</div>}
        </div>
      </div>
    </div>
  );
}
