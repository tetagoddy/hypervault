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
}

export interface PeerInfo {
  ip: string;
  port: number;
  deviceId: string;
  name: string;
  marketName: string;
  model: string;
  osVersion: string;
  authenticated: boolean;
  lastSeen: number;
}

export interface QRState {
  active: boolean;
  state: string;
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
  kind: string;
  name: string;
  path: string;
  status: string;
  hasDescriptor: boolean;
  hasEndMarker: boolean;
  totalBytes: number;
  fileCount: number;
  modTime: string;
}

export interface VerifyItemResult {
  fileName: string;
  displayName: string;
  mode: string;
  chunkCount: number;
  expectedBytes: number;
  actualBytes: number;
  ok: boolean;
  error?: string;
  md5?: string;
}

export interface VerifyReport {
  snapshotPath: string;
  status: string;
  checkedAt: string;
  totalItems: number;
  passedItems: number;
  failedItems: number;
  totalBytes: number;
  items: VerifyItemResult[];
}

export interface FileEntry {
  name: string;
  relPath: string;
  isDir: boolean;
  size: number;
  modTime: string;
}

export interface TrashItem {
  id: string;
  accountId: string;
  deviceName: string;
  snapshotName: string;
  originalPath: string;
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

export interface LogEntry {
  seq: number;
  ts: string;
  level: string;
  source: string;
  accountId?: string;
  message: string;
  data?: Record<string, unknown>;
}

export async function apiFetch<T>(url: string, init?: RequestInit): Promise<T> {
  const res = await fetch(url, {
    credentials: 'include',
    headers: { 'Content-Type': 'application/json', ...(init?.headers || {}) },
    ...init,
  });
  if (res.status === 401) {
    throw new Error('UNAUTHORIZED');
  }
  const text = await res.text();
  const data = text ? JSON.parse(text) : {};
  if (!res.ok) {
    throw new Error(data.error || `HTTP ${res.status}`);
  }
  return data as T;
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
  return `${val.toFixed(val >= 100 || idx === 0 ? 0 : 1)} ${units[idx]}`;
}

export function formatRate(bps: number): string {
  return `${formatBytes(bps)}/s`;
}

export function relSnapshotPath(sn: Snapshot): string {
  const marker = `/backups/`;
  const idx = sn.path.replace(/\\/g, '/').indexOf(marker);
  if (idx >= 0) {
    return sn.path.replace(/\\/g, '/').slice(idx + 1);
  }
  return sn.path;
}
