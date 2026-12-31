export type ThemePref = 'system' | 'light' | 'dark';

export type Page =
  | 'overview'
  | 'accounts'
  | 'drive'
  | 'backups'
  | 'trash'
  | 'retention'
  | 'diagnostics'
  | 'settings';

export interface PeerInfo {
  ip: string;
  port: number;
  deviceId: string;
  deviceType?: number;
  name: string;
  marketName: string;
  model: string;
  osVersion: string;
  authenticated: boolean;
  lastSeen: number;
}

export interface QRState {
  active: boolean;
  state: 'idle' | 'waiting' | 'scanned' | 'confirmed' | 'failed' | 'cancelled';
  qrUrl?: string;
  loginUrl?: string;
  expiresSeconds?: number;
  error?: string;
}

export interface AccountView {
  id: string;
  label: string;
  slot: number;
  storageDirName: string;
  displayName: string;
  directedTargets: string[];
  paused: boolean;
  createdAt: string;
  kcpPort: number;
  smbPort: number;
  smbInnerPort?: number;
  smbRunning?: boolean;
  authenticated: boolean;
  engineRunning: boolean;
  userIdMasked?: string;
  didShort?: string;
  hasCerts: boolean;
  peers: PeerInfo[];
  qr: QRState;
  smbRxBytes: number;
  smbTxBytes: number;
  smbRxRate: number;
  smbTxRate: number;
}

export interface Snapshot {
  id: string;
  accountId: string;
  deviceDir: string;
  deviceId: string;
  deviceName: string;
  kind: 'full' | 'app' | 'album';
  name: string;
  path: string;
  relPath?: string;
  status: 'complete' | 'descriptor_only' | 'in_progress';
  hasDescriptor: boolean;
  hasEndMarker: boolean;
  totalBytes: number;
  fileCount: number;
  modTime: string;
  pinned?: boolean;
  note?: string;
}

export interface AccountStorageItem {
  accountId: string;
  label: string;
  bytes: number;
  snapshotCount: number;
}

export interface StalledSnapshotItem {
  id: string;
  accountId: string;
  deviceName: string;
  name: string;
  modTime: string;
  ageMinutes: number;
  totalBytes: number;
}

export interface DriveRoot {
  id: string;
  name: string;
  kind: 'device' | 'account' | 'shared';
  phoneSynced?: boolean;
  accountId?: string;
  deviceDir?: string;
  deviceName?: string;
  storageDirName?: string;
  nasPath?: string;
  smbHint: string;
  totalBytes: number;
  freeBytes: number;
}

export interface Overview {
  version: string;
  hostIp: string;
  accountCount: number;
  onlinePeers: number;
  snapshotCount: number;
  backupBytes: number;
  diskTotalBytes: number;
  diskFreeBytes: number;
  smbRxRate: number;
  smbTxRate: number;
  fuseAvailable: boolean;
  fuseReason: string;
  activeRestores: number;
  displayName: string;
  kcpPortBase: number;
  smbPortBase: number;
  accountStorage?: AccountStorageItem[];
  recentSnapshots?: Snapshot[];
  trashCount?: number;
  trashBytes?: number;
  lowSpaceWarnGb?: number;
  lowSpaceAlert?: boolean;
  sharedAvailable?: boolean;
  sharedDir?: string;
  stalledSnapshots?: StalledSnapshotItem[];
}

export interface DescriptorItem {
  name: string;
  packageName?: string;
  fileName: string;
  size: number;
  md5?: string;
  bakType?: string;
  feature?: string;
  splitFile?: string;
  splitFileSize?: number;
  totalChunks?: number;
  zipTotalChunks?: number;
}

export interface DescriptorData {
  deviceName?: string;
  osVersion?: string;
  createdAt?: string;
  backupType?: string;
  items: DescriptorItem[];
  parseSource: string;
}

export interface VerifyReport {
  snapshotPath: string;
  status: 'passed' | 'warning' | 'failed';
  checkedAt: string;
  totalItems: number;
  passedItems: number;
  failedItems: number;
  totalBytes: number;
  items: {
    fileName: string;
    displayName: string;
    mode: string;
    chunkCount: number;
    expectedBytes: number;
    actualBytes: number;
    ok: boolean;
    error?: string;
    md5?: string;
  }[];
}

export interface FileEntry {
  name: string;
  relPath: string;
  isDir: boolean;
  size: number;
  modTime: string;
}

export interface RestoreTask {
  taskId: string;
  accountId: string;
  sourceDeviceId: string;
  targetDeviceId: string;
  snapshotName: string;
  mountPath: string;
  createdAt: string;
}

export interface TrashItem {
  id: string;
  accountId: string;
  kind?: 'snapshot' | 'drive';
  source?: 'web' | 'phone' | 'retention';
  isDir?: boolean;
  deviceName: string;
  snapshotName: string;
  originalPath?: string;
  originalRelPath: string;
  sizeBytes: number;
  deletedAt: string;
}

export interface RetentionPolicy {
  enabled: boolean;
  scheduleTime: string;
  keepCount: number;
  maxAgeDays: number;
  moveToTrash: boolean;
}

export interface RetentionRunResult {
  dryRun: boolean;
  evaluatedAt: string;
  freedBytes: number;
  candidates: {
    accountId: string;
    deviceId: string;
    deviceName: string;
    snapshotName: string;
    path: string;
    sizeBytes: number;
    reason: string;
  }[];
  errors?: string[];
}

export interface SelfTestCheck {
  id: string;
  name: string;
  status: 'ok' | 'warn' | 'error';
  detail: string;
}

export interface SelfTestReport {
  checkedAt: string;
  overall: 'ok' | 'warn' | 'error';
  checks: SelfTestCheck[];
}

export interface WebhookConfig {
  enabled: boolean;
  url: string;
  preset: 'generic' | 'bark' | 'feishu' | 'dingtalk' | 'wechat' | 'ntfy';
  onBackupDone: boolean;
  onRetentionRun: boolean;
  onLowSpace: boolean;
}

export interface ProtocolSettings {
  peerIdleTimeoutSec: number;
  unauthIdleTimeoutSec: number;
  smbActivityKeepalive: boolean;
  asyncRemoveDirectory: boolean;
  hideNonMobilePeers: boolean;
}

export interface SettingsData {
  displayName: string;
  webUser: string;
  authRequired: boolean;
  allowCidrs: string[];
  lowSpaceWarnGb: number;
  webhook: WebhookConfig;
  protocol?: ProtocolSettings;
  dataDir: string;
  storageDir?: string;
  backupDir: string;
  sharedDir?: string;
  sharedAvailable?: boolean;
  runDir: string;
  hostIp: string;
  kcpPortBase: number;
  smbPortBase: number;
}

export interface LogEntry {
  seq: number;
  ts: string;
  level: 'info' | 'warn' | 'error';
  source: string;
  accountId?: string;
  message: string;
  data?: Record<string, unknown>;
}

export class ApiError extends Error {
  status: number;
  constructor(message: string, status: number) {
    super(message);
    this.name = 'ApiError';
    this.status = status;
  }
}

export async function apiFetch<T>(url: string, opts?: RequestInit): Promise<T> {
  const res = await fetch(url, {
    credentials: 'same-origin',
    headers: { 'Content-Type': 'application/json', ...(opts?.headers || {}) },
    ...opts,
  });
  if (!res.ok) {
    let msg = `请求失败 (${res.status})`;
    try {
      const body = await res.json();
      if (body?.error) msg = body.error;
    } catch {
      // ignore non-json body
    }
    throw new ApiError(msg, res.status);
  }
  return res.json() as Promise<T>;
}

export function formatBytes(bytes: number): string {
  if (!bytes || bytes <= 0) return '0 B';
  const units = ['B', 'KB', 'MB', 'GB', 'TB'];
  let idx = 0;
  let val = bytes;
  while (val >= 1024 && idx < units.length - 1) {
    val /= 1024;
    idx++;
  }
  return `${val >= 100 || idx === 0 ? val.toFixed(0) : val.toFixed(1)} ${units[idx]}`;
}

export function formatRate(bytesPerSec: number): string {
  return `${formatBytes(bytesPerSec)}/s`;
}

export function formatExactTime(iso: string): string {
  if (!iso) return '—';
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return iso;
  const pad = (n: number) => String(n).padStart(2, '0');
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())} ${pad(d.getHours())}:${pad(d.getMinutes())}:${pad(d.getSeconds())}`;
}

export function formatRelativeTime(iso: string): string {
  if (!iso) return '—';
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return iso;
  const diffSec = Math.floor((Date.now() - d.getTime()) / 1000);
  if (diffSec < 45) return '刚刚';
  const diffMin = Math.floor(diffSec / 60);
  if (diffMin < 60) return `${diffMin} 分钟前`;
  const diffHr = Math.floor(diffMin / 60);
  if (diffHr < 24) return `${diffHr} 小时前`;
  const diffDay = Math.floor(diffHr / 24);
  const pad = (n: number) => String(n).padStart(2, '0');
  if (diffDay === 1) return `昨天 ${pad(d.getHours())}:${pad(d.getMinutes())}`;
  if (diffDay < 7) return `${diffDay} 天前`;
  return `${pad(d.getMonth() + 1)}-${pad(d.getDate())} ${pad(d.getHours())}:${pad(d.getMinutes())}`;
}

export function relSnapshotPath(s: Snapshot): string {
  if (s.relPath) return s.relPath;
  const kindDir = s.kind === 'full' ? '.AllBackup' : s.kind === 'app' ? '.AppBackup' : '';
  return kindDir ? `backups/devices/${s.deviceDir}/${kindDir}/${s.name}` : `backups/devices/${s.deviceDir}/${s.name}`;
}

export async function copyToClipboard(text: string): Promise<boolean> {
  if (!text) return false;
  try {
    if (navigator.clipboard && window.isSecureContext) {
      await navigator.clipboard.writeText(text);
      return true;
    }
  } catch {
    // Fallback below for HTTP LAN access
  }
  try {
    const ta = document.createElement('textarea');
    ta.value = text;
    ta.setAttribute('readonly', '');
    ta.style.position = 'fixed';
    ta.style.left = '-9999px';
    ta.style.top = '-9999px';
    document.body.appendChild(ta);
    ta.select();
    const ok = document.execCommand('copy');
    document.body.removeChild(ta);
    return ok;
  } catch {
    return false;
  }
}
