# HyperVault

> **MIT-Licensed, 100% Clean-Room** self-hosted Smart Storage backup receiver & LAN file space for **Xiaomi HyperOS (`3.0.305+` / `OS4.0`)** phones. Runs on **any Linux/Docker host or NAS** (`linux/amd64` + `linux/arm64`), including Synology DSM, QNAP, Unraid, TrueNAS Scale, fnOS, CasaOS, Debian/Ubuntu, and ARM64 SBCs.

> **基于 MIT 协议、100% 洁净室自研** 的小米澎湃 OS（`3.0.305+` / `OS4.0`）智能存储 NAS 备份与局域网文件空间服务。支持任意 Linux/Docker 主机与 NAS（`amd64` / `arm64`）。

## Quick Start / 快速开始

Prebuilt multi-arch images are published on both **Docker Hub** and **GitHub Container Registry (GHCR)**:

```bash
# Docker Hub (searchable via `docker search hypervault`)
docker pull tetagoddy/hypervault:latest

# Or GHCR
docker pull ghcr.io/tetagoddy/hypervault:latest

docker compose up -d
```

Set `PUID`/`PGID` in [`docker-compose.yml`](docker-compose.yml) (`id -u` / `id -g`; typical Synology DSM default is `1026` / `100`), then open `http://<NAS-IP>:8868/` and create your first Xiaomi account slot.

> **Windows Docker Desktop Note / 注意**: Docker Desktop on Windows runs `--network host` behind an internal NAT (`192.168.65.x`), so external `_lyra-mdns._udp` multicast discovery packets and UDP `49521+` callbacks from phones cannot reach the container. Use a native **Linux host or NAS** (or macvlan/VM bridged networking).

## Storage Layout / 目录结构

Mount any host directory to `/storage` (legacy `/backups` mounts remain auto-detected). Each Xiaomi account slot can choose its own storage folder (including the `/storage` root `.` itself) via the built-in visual folder picker in the Web UI:

```text
/storage/                         # Or /storage/<storageDirName>/ for multi-account setups
├── 文档/  照片/  视频/  传输/     # Your folders & files — two-way synced with Mi File Manager & Web「文件空间」
├── backups/
│   ├── AllBackup/<timestamp>/    # Protected visible HyperOS full backups (系统整机备份，自动受保护)
│   └── AppBackup/<timestamp>/    # Protected visible HyperOS app backups (应用备份，自动受保护)
├── .AllBackup -> backups/AllBackup  # Internal allowlisted bridge for HyperOS protocol compatibility
├── .AppBackup -> backups/AppBackup
└── .hypervault-trash/            # Unified 4-way Recycle Bin (phone RPC + phone SMB vfs_recycle + Web + snapshots)

/share                            # Optional extra host bind mount exposed as [Shared] SMB share & Web Drive root
```

All deletions — phone folder/file deletes (`removeDirectory`), phone single-file deletes (Samba `vfs_recycle`), Web Drive single/batch deletes, and snapshot removals — land in the unified Recycle Bin with 1-click Restore and toast **Undo**.

## Key Features / 核心特性

- **Strict Clean-Room Design**: Implemented from scratch against [`docs/PROTOCOL-SPEC.md`](docs/PROTOCOL-SPEC.md). Zero proprietary binaries or third-party branding assets.
- **Multi-Account Isolation & Clean Pause**: Independent DID, ECDSA P-256 certs, KCP port (`49521+`), metered SMB proxy (`1446+`), and private `smbd` per account. Pausing sends mDNS `TTL=0` goodbye broadcasts and closes active SMB proxy connections immediately.
- **ACL-Immune Isolated `smbd`**: Runtime directories (`lock/msg.sock`, `private`, `smbpasswd`) stay strictly inside container-internal `/run/hypervault/`, avoiding inherited Windows ACL errors on Synology DSM, TrueNAS, etc.
- **Web File Space & 4-Way Recycle Bin**: Drag-and-drop streaming upload with progress bar, folder CRUD, multi-select batch actions, sorting, inline image carousel (`←`/`→`)/text/PDF preview, visual storage folder picker, and unified Recycle Bin (covering phone RPC, phone SMB `vfs_recycle`, Web Drive, and snapshots) with **Undo** toast.
- **Zero-Temp-Disk Chunk Verification & Streaming Export**: Verifies HyperOS `.bak.000/.001...`, `.split`, and `backup_*.zip` archives natively; supports per-item ZIP export and zero-temp-disk chunked stream-merge downloads with exact `Content-Length`.
- **Cross-Device Read-Only FUSE Restore**: Powered by `go-fuse/v2` when `/dev/fuse` is available; degrades gracefully otherwise.
- **Modern Embedded Web UI**: HyperOS-inspired React + TypeScript interface with light/dark/system themes, live throughput chart, storage ring, stalled-backup warning banner, snapshot pinning & notes, recycle bin, scheduled retention, system self-test, Webhook notifications, SSE live logs, and optional login auth.

## Environment Variables / 环境变量

| Variable | Default | Description |
|---|---|---|
| `PUID` / `PGID` | `1000` / `1000` | File ownership UID/GID (Synology DSM typical: `1026` / `100`) |
| `WEB_PORT` | `8868` | Web UI & REST/SSE API port |
| `KCP_PORT_BASE` | `49521` | Base UDP KCP port (increments per account) |
| `SMB_PORT_BASE` | `1446` | Base TCP SMB proxy port (increments per account) |
| `SMB_INNER_BASE` | `24460` | Base loopback `smbd` port |
| `DISPLAY_NAME` | `HyperVault NAS` | Default mDNS display name on phones |
| `SHARED_DIR` | `/share` | Optional mounted host share directory exposed as `[Shared]` |
| `WEB_USER` / `WEB_PASSWORD` | `admin` / *(empty)* | Optional initial login credentials (empty disables login on allowed CIDRs) |
| `WEB_ALLOW` | RFC1918 + loopback | Allowed CIDR whitelist for Web UI access |
| `TZ` | `Asia/Shanghai` | Container timezone for scheduled retention & logs |

## Ports / 端口说明

| Port / Protocol | Purpose |
|---|---|
| `8868/tcp` | Web management UI & REST/SSE API |
| `1446/tcp` *(+slot)* | Isolated SMB proxy for backups & Smart Storage file access |
| `5353/udp` | mDNS discovery (`_lyra-mdns._udp.local.`) |
| `49521/udp` *(+slot)* | KCP control channel |
| Ephemeral `udp` | DFS dynamic data channel |

## Platform Verification / 真机验证情况

Real-device end-to-end verification has been completed on **Synology DSM 7.x (`x86_64`) + Xiaomi HyperOS `4.0`** (including a complete 512.86 GB device backup and native chunk integrity verification). Reports and PRs from other NAS platforms and `arm64` hosts are welcome!

## Documentation / 文档

- [`docs/PROTOCOL-SPEC.md`](docs/PROTOCOL-SPEC.md) — Clean-room Layer 1–7 wire protocol specification
- [`README-SYNOLOGY.md`](README-SYNOLOGY.md) — Synology DSM 7.x deployment guide

## License

MIT — see [`LICENSE`](LICENSE).
