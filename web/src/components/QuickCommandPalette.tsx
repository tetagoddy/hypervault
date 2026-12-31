import { useEffect, useState } from 'react';
import { Search, X } from 'lucide-react';
import { Page } from '../api';

interface CommandItem {
  id: string;
  label: string;
  hint: string;
  action: () => void;
}

export function QuickCommandPalette({
  open,
  onClose,
  onNavigate,
  onToggleTheme,
}: {
  open: boolean;
  onClose: () => void;
  onNavigate: (p: Page) => void;
  onToggleTheme: () => void;
}) {
  const [query, setQuery] = useState('');
  const [idx, setIdx] = useState(0);

  const commands: CommandItem[] = [
    { id: 'overview', label: '前往 概览', hint: '设备状态、速率与空间分布', action: () => onNavigate('overview') },
    { id: 'accounts', label: '前往 账号管理', hint: '小米账号绑定、端口与定向连接 IP', action: () => onNavigate('accounts') },
    { id: 'drive', label: '前往 文件空间', hint: '与手机文件管理互通及可选 /share 共享卷', action: () => onNavigate('drive') },
    { id: 'backups', label: '前往 备份快照', hint: '浏览、校验、锁定与跨设备还原', action: () => onNavigate('backups') },
    { id: 'trash', label: '前往 回收站', hint: '恢复已删除快照或清空空间', action: () => onNavigate('trash') },
    { id: 'retention', label: '前往 自动清理', hint: '定时保留策略与预览', action: () => onNavigate('retention') },
    { id: 'diagnostics', label: '前往 运行诊断', hint: '一键自检与实时事件流', action: () => onNavigate('diagnostics') },
    { id: 'settings', label: '前往 系统设置', hint: '广播名、Webhook 通知与登录安全', action: () => onNavigate('settings') },
    { id: 'theme', label: '切换 浅色 / 深色主题', hint: '立即切换界面外观', action: onToggleTheme },
  ];

  const filtered = commands.filter((c) => !query.trim() || `${c.label} ${c.hint}`.toLowerCase().includes(query.toLowerCase()));

  useEffect(() => {
    if (open) {
      setQuery('');
      setIdx(0);
    }
  }, [open]);

  useEffect(() => {
    if (!open) return;
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape') {
        onClose();
      } else if (e.key === 'ArrowDown') {
        e.preventDefault();
        setIdx((i) => (filtered.length ? (i + 1) % filtered.length : 0));
      } else if (e.key === 'ArrowUp') {
        e.preventDefault();
        setIdx((i) => (filtered.length ? (i - 1 + filtered.length) % filtered.length : 0));
      } else if (e.key === 'Enter' && filtered[idx]) {
        e.preventDefault();
        filtered[idx].action();
        onClose();
      }
    };
    window.addEventListener('keydown', onKey);
    return () => window.removeEventListener('keydown', onKey);
  }, [open, filtered, idx, onClose]);

  if (!open) return null;

  return (
    <div className="modal-backdrop" style={{ alignItems: 'flex-start', paddingTop: '12vh' }} onClick={onClose}>
      <div className="modal" style={{ maxWidth: 480, padding: 0, overflow: 'hidden' }} onClick={(e) => e.stopPropagation()} role="dialog" aria-modal="true">
        <div className="row" style={{ padding: '12px 14px', borderBottom: '1px solid var(--border)', flexWrap: 'nowrap' }}>
          <Search size={15} style={{ color: 'var(--muted)', flexShrink: 0 }} />
          <input
            autoFocus
            style={{ border: 0, outline: 'none', background: 'transparent', width: '100%', fontSize: 14 }}
            placeholder="快速跳转页面或切换设置..."
            value={query}
            onChange={(e) => {
              setQuery(e.target.value);
              setIdx(0);
            }}
          />
          <button className="btn btn-ghost btn-icon" onClick={onClose} aria-label="关闭">
            <X size={14} />
          </button>
        </div>
        <div style={{ maxHeight: 320, overflowY: 'auto', padding: 6 }}>
          {filtered.length === 0 ? (
            <div className="empty-state" style={{ padding: 20 }}>没有匹配的操作。</div>
          ) : (
            filtered.map((item, i) => (
              <button
                key={item.id}
                className="nav-btn"
                style={{
                  background: i === idx ? 'var(--surface-hover)' : 'transparent',
                  color: i === idx ? 'var(--text)' : 'var(--text-2)',
                  justifyContent: 'space-between',
                }}
                onMouseEnter={() => setIdx(i)}
                onClick={() => {
                  item.action();
                  onClose();
                }}
              >
                <span>{item.label}</span>
                <span className="stat-sub" style={{ fontSize: 11.5 }}>{item.hint}</span>
              </button>
            ))
          )}
        </div>
      </div>
    </div>
  );
}
