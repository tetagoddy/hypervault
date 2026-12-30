# HyperVault

> **MIT-Licensed, 100% Clean-Room** self-hosted Smart Storage backup receiver for **Xiaomi HyperOS (`3.0.305+` / `OS4.0`)** phones on Synology DSM, Linux, and Docker (`linux/amd64` + `linux/arm64`).

## Highlights

- **Strict Clean-Room Design**: Built from scratch against our open abstract wire specification ([`docs/PROTOCOL-SPEC.md`](docs/PROTOCOL-SPEC.md)). Zero proprietary binaries, source code, or third-party branding assets.
- **Multi-Account Concurrent Isolation**: Run multiple Xiaomi accounts simultaneously in a single container, each with its own DID, ECDSA P-256 certificates, KCP port (`49521+`), metered SMB port (`1446+`), private `smbd`, and backup folder.
- **Synology Windows-ACL Immune**: Every private `smbd` runtime directory (`lock/msg.sock`, `private`, `state`, `cache`, `ncalrpc`, `smbpasswd`) lives strictly inside container-internal `/run/hypervault/`, eliminating `msg.sock has 0755 should be 0700` failures on DSM shared folders.
- **Cross-Device Read-Only FUSE Restore**: Powered by `go-fuse/v2` when `/dev/fuse` is available; gracefully degrades when absent.
- **Native Chunk Verification & Streaming ZIP**: Verifies HyperOS `.bak.000/.001...` and `.zip.000` chunked backups without merging or duplicating data on disk. Streams ZIP downloads directly without temp files.
- **Modern Embedded Web UI**: Original React + TypeScript UI (HyperOS-inspired design, light/dark/system themes) embedded via Go `embed`, featuring live throughput chart, storage ring, inline image/XML preview, snapshot pin protection & notes, one-click system self-test, Webhook notifications, live SSE diagnostic logs, recycle bin, scheduled retention pruning, and built-in login authentication.

## Quick Start

```bash
docker compose up -d
```

Open `http://<NAS-IP>:8868/` and create your first Xiaomi account slot.

## Documentation

- [`docs/PROTOCOL-SPEC.md`](docs/PROTOCOL-SPEC.md) — Clean-room Layer 1–7 wire protocol specification
- [`README-SYNOLOGY.md`](README-SYNOLOGY.md) — Synology DSM 7.x deployment guide (DS224+ parallel-safe defaults)

## License

MIT — see [`LICENSE`](LICENSE).
