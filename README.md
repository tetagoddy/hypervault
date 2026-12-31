# HyperVault

> **MIT-Licensed, 100% Clean-Room** self-hosted Smart Storage backup receiver for **Xiaomi HyperOS (`3.0.305+` / `OS4.0`)** phones. Runs on **any Linux/Docker host or NAS** (`linux/amd64` + `linux/arm64`), including Synology DSM, QNAP, Unraid, TrueNAS Scale, fnOS, CasaOS, Debian/Ubuntu, and ARM64 SBCs.

## Platform Support & Verification

HyperVault is built with portable multi-arch Docker packaging (`linux/amd64` + `linux/arm64`) and requires no NAS-vendor-specific APIs. **Real-device end-to-end verification has so far been completed on Synology DSM 7.x (`x86_64`) + Xiaomi HyperOS `4.0`** (full 500+ GB device backup with chunk verification). Test reports and PRs from other NAS platforms and Linux distributions are very welcome!

## Highlights

- **Strict Clean-Room Design**: Built from scratch against our open abstract wire specification ([`docs/PROTOCOL-SPEC.md`](docs/PROTOCOL-SPEC.md)). Zero proprietary binaries, source code, or third-party branding assets.
- **Multi-Account Concurrent Isolation**: Run multiple Xiaomi accounts simultaneously in a single container, each with its own DID, ECDSA P-256 certificates, KCP port (`49521+`), metered SMB port (`1446+`), private `smbd`, and backup folder.
- **ACL-Immune Isolated `smbd`**: Every private `smbd` runtime directory (`lock/msg.sock`, `private`, `state`, `cache`, `ncalrpc`, `smbpasswd`) lives strictly inside container-internal `/run/hypervault/`, eliminating inherited-ACL `msg.sock has 0755 should be 0700` failures on Synology DSM, TrueNAS, and other bind-mounted NAS shares.
- **Cross-Device Read-Only FUSE Restore**: Powered by `go-fuse/v2` when `/dev/fuse` is available; gracefully degrades when absent.
- **Native Chunk Verification & Streaming ZIP**: Verifies HyperOS `.bak.000/.001...`, `.split`, and companion `backup_*.zip` chunked backups without merging or duplicating data on disk. Streams ZIP downloads directly without temp files.
- **Modern Embedded Web UI**: Original React + TypeScript UI (HyperOS-inspired design, light/dark/system themes) embedded via Go `embed`, featuring live throughput chart, storage ring, inline image/XML preview, snapshot pin protection & notes, one-click system self-test, Webhook notifications, live SSE diagnostic logs, recycle bin, scheduled retention pruning, configurable idle timeouts/SMB keepalive, and built-in login authentication.

## Quick Start

Pull the prebuilt multi-arch image from GitHub Container Registry and start with Compose:

```bash
docker pull ghcr.io/tetagoddy/hypervault:latest
docker compose up -d
```

Check `PUID`/`PGID` in `docker-compose.yml` (`id -u` / `id -g` on your host; Synology DSM typical default is `1026` / `100`), then open `http://<NAS-IP>:8868/` and create your first Xiaomi account slot.

## Documentation

- [`docs/PROTOCOL-SPEC.md`](docs/PROTOCOL-SPEC.md) — Clean-room Layer 1–7 wire protocol specification
- [`README-SYNOLOGY.md`](README-SYNOLOGY.md) — Synology DSM 7.x deployment guide (currently real-device verified platform)

## License

MIT — see [`LICENSE`](LICENSE).
