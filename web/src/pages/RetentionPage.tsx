import { useEffect, useState } from 'react';
import { apiFetch, formatBytes, RetentionPolicy, RetentionRunResult } from '../api';
import { ConfirmModal } from '../components/ConfirmModal';
import { Switch } from '../components/Switch';

function reasonLabel(r: string): string {
  if (r === 'exceeds_keep_count') return '超出保留份数';
  if (r === 'exceeds_max_age_days') return '超过保留天数';
  return r;
}

export function RetentionPage({
  onRefreshCore,
  notify,
}: {
  onRefreshCore: () => Promise<void>;
  notify: (k: 'ok' | 'err' | 'info', t: string) => void;
}) {
  const [savedPolicy, setSavedPolicy] = useState<RetentionPolicy>({
    enabled: false,
    scheduleTime: '03:30',
    keepCount: 7,
    maxAgeDays: 0,
    moveToTrash: true,
  });
  const [policy, setPolicy] = useState<RetentionPolicy>(savedPolicy);
  const [preview, setPreview] = useState<RetentionRunResult | null>(null);
  const [confirmRun, setConfirmRun] = useState(false);
  const [saving, setSaving] = useState(false);
  const [previewing, setPreviewing] = useState(false);

  useEffect(() => {
    void apiFetch<{ policy: RetentionPolicy }>('/api/v1/retention')
      .then((d) => {
        setSavedPolicy(d.policy);
        setPolicy(d.policy);
      })
      .catch((e: unknown) => notify('err', e instanceof Error ? e.message : '加载策略失败'));
  }, [notify]);

  const dirty = JSON.stringify(policy) !== JSON.stringify(savedPolicy);

  const summaryParts: string[] = [];
  if (policy.keepCount > 0) summaryParts.push(`每台设备保留最新 ${policy.keepCount} 份`);
  if (policy.maxAgeDays > 0) summaryParts.push(`清理超过 ${policy.maxAgeDays} 天的快照`);
  const ruleText = summaryParts.length > 0 ? summaryParts.join('，且') : '当前未限制份数与天数';

  return (
    <div className="hv-page">
      <div className="page-header">
        <div>
          <div className="row" style={{ gap: 10 }}>
            <h1 className="page-title">自动清理</h1>
            {dirty && <span className="badge badge-warn">有未保存改动</span>}
          </div>
          <p className="page-desc">已锁定的快照、正在备份中的快照与活跃还原视图会自动跳过。</p>
        </div>
      </div>

      <div className="card" style={{ maxWidth: 680 }}>
        <div
          style={{
            padding: '12px 15px',
            borderRadius: 16,
            background: 'var(--bg-subtle)',
            fontSize: 13,
            marginBottom: 18,
            color: 'var(--text-2)',
          }}
        >
          规则摘要：{policy.enabled ? `每天 ${policy.scheduleTime} 自动执行` : '未开启定时执行'} · {ruleText} ·{' '}
          {policy.moveToTrash ? '清理后先移入回收站' : '直接永久删除'}。
        </div>

        <div style={{ marginBottom: 18 }}>
          <Switch
            checked={policy.enabled}
            onChange={(enabled) => setPolicy({ ...policy, enabled })}
            label="开启每日定时清理"
          />
        </div>

        <div className="grid-3">
          <div className="field">
            <label>执行时间 (HH:MM)</label>
            <input className="input mono" value={policy.scheduleTime} onChange={(e) => setPolicy({ ...policy, scheduleTime: e.target.value })} />
          </div>
          <div className="field">
            <label>每台设备保留份数 (0=不限)</label>
            <input className="input num" type="number" min={0} value={policy.keepCount} onChange={(e) => setPolicy({ ...policy, keepCount: Number(e.target.value) })} />
          </div>
          <div className="field">
            <label>最大保留天数 (0=不限)</label>
            <input className="input num" type="number" min={0} value={policy.maxAgeDays} onChange={(e) => setPolicy({ ...policy, maxAgeDays: Number(e.target.value) })} />
          </div>
        </div>

        <div style={{ marginBottom: 20 }}>
          <Switch
            checked={policy.moveToTrash}
            onChange={(moveToTrash) => setPolicy({ ...policy, moveToTrash })}
            label="优先移入回收站，避免误删"
          />
        </div>

        <div className="row">
          <button
            className="btn btn-primary"
            disabled={saving}
            onClick={async () => {
              setSaving(true);
              try {
                await apiFetch('/api/v1/retention', { method: 'PUT', body: JSON.stringify(policy) });
                setSavedPolicy(policy);
                notify('ok', '清理策略已保存');
              } catch (e: unknown) {
                notify('err', e instanceof Error ? e.message : '保存失败');
              } finally {
                setSaving(false);
              }
            }}
          >
            {saving ? '保存中...' : '保存策略'}
          </button>
          <button
            className="btn"
            disabled={previewing}
            onClick={async () => {
              setPreviewing(true);
              try {
                const res = await apiFetch<RetentionRunResult>('/api/v1/retention/run', {
                  method: 'POST',
                  body: JSON.stringify({ dryRun: true, policy }),
                });
                setPreview(res);
                notify('info', `试算完成：匹配 ${res.candidates.length} 个快照`);
              } catch (e: unknown) {
                notify('err', e instanceof Error ? e.message : '试算失败');
              } finally {
                setPreviewing(false);
              }
            }}
          >
            {previewing ? '计算中...' : '预览待清理项'}
          </button>
          <button className="btn btn-danger" onClick={() => setConfirmRun(true)}>
            立即执行一次
          </button>
        </div>

        {preview && (
          <div style={{ marginTop: 18, paddingTop: 16, borderTop: '1px solid var(--border)' }}>
            <div style={{ fontSize: 13.5, fontWeight: 600, marginBottom: 8 }}>
              {preview.dryRun ? '预览结果（按当前表单规则试算）' : '执行结果'}：匹配 <span className="num">{preview.candidates.length}</span> 个快照，
              {preview.dryRun ? '预计释放' : '已释放'} <span className="num">{formatBytes(preview.freedBytes)}</span>
            </div>
            {preview.candidates.length === 0 ? (
              <div className="stat-sub">当前没有符合清理条件的快照。</div>
            ) : (
              <div style={{ display: 'grid', gap: 6 }}>
                {preview.candidates.map((c, idx) => (
                  <div key={idx} className="row-between" style={{ fontSize: 12.5, padding: '8px 12px', borderRadius: 12, background: 'var(--bg-subtle)' }}>
                    <span>
                      {c.deviceName} / <span className="mono">{c.snapshotName}</span>
                    </span>
                    <span className="row">
                      <span className="badge badge-neutral">{reasonLabel(c.reason)}</span>
                      <span className="num">{formatBytes(c.sizeBytes)}</span>
                    </span>
                  </div>
                ))}
              </div>
            )}
          </div>
        )}
      </div>

      <ConfirmModal
        open={confirmRun}
        title="立即执行清理"
        message={
          dirty
            ? policy.moveToTrash
              ? '检测到规则有未保存改动，确认后将先保存当前规则并立即执行清理，匹配项会移入回收站。'
              : '检测到规则有未保存改动，确认后将先保存当前规则并立即执行清理；注意当前未开启“移入回收站”，匹配项将被永久删除！'
            : policy.moveToTrash
              ? '确认按当前规则立即执行清理？匹配项将移入回收站，稍后仍可还原。'
              : '确认按当前规则立即执行清理？注意当前未开启“移入回收站”，匹配项将被永久删除。'
        }
        confirmText="立即执行"
        danger
        onCancel={() => setConfirmRun(false)}
        onConfirm={async () => {
          try {
            if (dirty) {
              await apiFetch('/api/v1/retention', { method: 'PUT', body: JSON.stringify(policy) });
              setSavedPolicy(policy);
            }
            const res = await apiFetch<RetentionRunResult>('/api/v1/retention/run', {
              method: 'POST',
              body: JSON.stringify({ dryRun: false }),
            });
            setPreview(res);
            setConfirmRun(false);
            await onRefreshCore();
            notify('ok', `清理完成，共处理 ${res.candidates.length} 个快照`);
          } catch (e: unknown) {
            notify('err', e instanceof Error ? e.message : '执行失败');
          }
        }}
      />
    </div>
  );
}
