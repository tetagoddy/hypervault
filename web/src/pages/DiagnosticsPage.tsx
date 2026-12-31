import { useCallback, useEffect, useRef, useState } from 'react';
import { CheckCircle2, AlertTriangle, XCircle, Copy, Download, Pause, Play, RefreshCw } from 'lucide-react';
import { AccountView, apiFetch, copyToClipboard, LogEntry, Page, SelfTestReport } from '../api';
import { SegmentedControl } from '../components/SegmentedControl';
import { Switch } from '../components/Switch';

const EVENT_LABELS: Record<string, string> = {
  ready: '账号引擎已就绪',
  status: '状态已同步',
  qr_challenge: '已生成登录二维码',
  qr_scanned: '手机已扫码，等待确认',
  qr_confirmed: '小米账号扫码确认成功',
  certs_enrolled: '设备互联证书已签发',
  qr_cancelled: '已取消扫码',
  qr_failed: '扫码登录未完成',
  mdns_started: 'mDNS 局域网广播已启动',
  mdns_goodbye_sent: '已发送 mDNS 下线告别包',
  mdns_query_replied: '已响应手机的 mDNS 发现查询',
  listener_started: 'KCP 控制端口已监听',
  peer_started: '发现手机建立 UDP 会话',
  kcp_conv_adopted: '已自动匹配对端 KCP 会话 ID',
  kcp_nonzero_initial_sn: '收到非零起始序号 KCP 首包',
  udp_datagram_ignored: '收到未识别的 UDP 传输包（已记录头字节）',
  peer_synced: '手机物理连接同步完成',
  peer_disconnected: '手机已主动断开连接',
  peer_expired: '手机会话超时已清理',
  account_pair_complete: 'AccountPair 双向认证成功',
  cached_key_fallback_fresh: '重连触发全新双向认证',
  networking_sync_replied: '已交换设备互联信息',
  dfs_data_endpoint_ready: 'DFS 数据通道端口就绪',
  dfs_channel_rx: '收到 DFS 通道请求',
  rpc_init: '智能存储服务初始化成功',
  rpc_path: '已下发备份目录与磁盘容量',
  rpc_metadata: '已完成目录清理（已移入回收站）',
  rpc_metadata_refused: '已拦截受保护目录清理请求',
  rpc_checksum: '已完成文件 MD5 校验响应',
  protocol_settings_updated: '传输保护参数已实时更新',
  storage_reloaded: '存储凭据已热重载',
  cloud_device_deleted: '已从小米云端移除设备',
};

export function DiagnosticsPage({
  accounts,
  onNavigate,
  notify,
}: {
  accounts: AccountView[];
  onNavigate: (p: Page) => void;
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
  const [showRaw, setShowRaw] = useState(false);
  const pausedRef = useRef(paused);
  const boxRef = useRef<HTMLDivElement>(null);
  pausedRef.current = paused;

  const runSelfTest = useCallback(
    async (manual = false) => {
      setTesting(true);
      try {
        const res = await apiFetch<SelfTestReport>('/api/v1/diagnostics/selftest');
        setSelfTest(res);
        if (manual) {
          notify('ok', res.overall === 'ok' ? '系统自检全部正常' : '自检完成，请查看提示项');
        }
      } catch (e: unknown) {
        notify('err', e instanceof Error ? e.message : '自检失败');
      } finally {
        setTesting(false);
      }
    },
    [notify],
  );

  useEffect(() => {
    void runSelfTest(false);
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
    <div className="hv-page">
      <div className="page-header">
        <div>
          <h1 className="page-title">运行诊断</h1>
          <p className="page-desc">检查网络端口、目录权限与存储可用性，并实时观察设备连接事件。</p>
        </div>
      </div>

      {/* Self-test card */}
      <div className="card" style={{ marginBottom: 16 }}>
        <div className="row-between" style={{ marginBottom: 14 }}>
          <div className="row">
            <h3 className="card-title" style={{ margin: 0 }}>系统自检</h3>
            {selfTest && (
              <span className={`badge ${selfTest.overall === 'ok' ? 'badge-ok' : selfTest.overall === 'warn' ? 'badge-warn' : 'badge-danger'}`}>
                {selfTest.overall === 'ok' ? '全部正常' : selfTest.overall === 'warn' ? '存在提示项' : '存在异常'}
              </span>
            )}
          </div>
          <button className="btn btn-sm" disabled={testing} onClick={() => void runSelfTest(true)}>
            <RefreshCw size={12} className={testing ? 'hv-spin' : ''} /> {testing ? '检查中...' : '重新检查'}
          </button>
        </div>

        {!selfTest ? (
          <div className="empty-state" style={{ padding: 18 }}>正在执行系统检查...</div>
        ) : (
          <div className="grid-2 hv-stagger" style={{ gap: 10 }}>
            {selfTest.checks.map((c) => (
              <div
                key={c.id}
                style={{
                  display: 'flex',
                  alignItems: 'flex-start',
                  justifyContent: 'space-between',
                  gap: 10,
                  padding: '12px 14px',
                  borderRadius: 16,
                  background: 'var(--bg-subtle)',
                }}
              >
                <div style={{ display: 'flex', alignItems: 'flex-start', gap: 10, minWidth: 0 }}>
                  <span style={{ marginTop: 2, flexShrink: 0, color: c.status === 'ok' ? 'var(--ok)' : c.status === 'warn' ? 'var(--warn)' : 'var(--danger)' }}>
                    {c.status === 'ok' ? <CheckCircle2 size={16} /> : c.status === 'warn' ? <AlertTriangle size={16} /> : <XCircle size={16} />}
                  </span>
                  <div style={{ minWidth: 0 }}>
                    <div style={{ fontSize: 13.5, fontWeight: 600 }}>{c.name}</div>
                    <div className="stat-sub" style={{ marginTop: 2, wordBreak: 'break-word' }}>{c.detail}</div>
                  </div>
                </div>
                {c.status !== 'ok' && c.id === 'accounts' && (
                  <button className="btn btn-sm" style={{ flexShrink: 0 }} onClick={() => onNavigate('accounts')}>
                    去添加
                  </button>
                )}
                {c.status !== 'ok' && c.id === 'disk_space' && (
                  <button className="btn btn-sm" style={{ flexShrink: 0 }} onClick={() => onNavigate('retention')}>
                    去清理
                  </button>
                )}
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
              <span className={`dot ${sseConnected ? 'ok-pulse' : 'warn'}`} />
              {sseConnected ? '已连接' : '重连中'}
            </span>
          </div>
          <div className="row">
            <Switch checked={showRaw} onChange={setShowRaw} label="原始字段" />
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
              <Download size={13} /> 导出
            </a>
          </div>
        </div>

        <div className="row" style={{ marginBottom: 12 }}>
          <SegmentedControl
            value={level}
            options={[
              { value: 'all', label: '全部' },
              { value: 'info', label: 'INFO' },
              { value: 'warn', label: 'WARN' },
              { value: 'error', label: 'ERROR' },
            ]}
            onChange={setLevel}
          />
          <select className="select" style={{ width: 170, padding: '7px 12px', fontSize: 12.5 }} value={acct} onChange={(e) => setAcct(e.target.value)}>
            <option value="">全部账号</option>
            {accounts.map((a) => (
              <option key={a.id} value={a.id}>{a.label}</option>
            ))}
          </select>
          <input
            className="input"
            style={{ maxWidth: 240, padding: '7px 12px', fontSize: 12.5 }}
            placeholder="过滤关键词..."
            value={search}
            onChange={(e) => setSearch(e.target.value)}
          />
        </div>

        <div className="log-console" ref={boxRef}>
          {filtered.map((l) => {
            const label = !showRaw && EVENT_LABELS[l.message] ? `${EVENT_LABELS[l.message]} (${l.message})` : l.message;
            return (
              <div key={`${l.seq}-${l.ts}`} className={`log-line log-${l.level}`}>
                [{l.ts.slice(11, 19)}] [{l.level.toUpperCase()}] [{l.source}
                {l.accountId ? `:${l.accountId}` : ''}] {label} {showRaw && l.data ? JSON.stringify(l.data) : ''}
              </div>
            );
          })}
          {filtered.length === 0 && <div style={{ opacity: 0.6 }}>等待日志事件...</div>}
        </div>
      </div>
    </div>
  );
}
