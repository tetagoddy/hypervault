# HyperVault 群晖 DSM 7.x 部署指南

HyperVault 为完全原创的 **MIT 协议洁净室自研项目**，理论上支持所有运行 Linux / Docker 的 NAS 与主机（`linux/amd64` + `linux/arm64`）；**目前已在群晖 DSM 7.x（x86_64）+ HyperOS 4.0 完成真机整机验证**。默认端口与现有常见备份容器错开（`8868/tcp`、`49521/udp`、`1446/tcp`），可安全并行运行。

## 目录说明

- `/volume1/docker/hypervault/data:/data` — 账号会话（AES-256-GCM 加密）、设备 DID/证书与系统配置
- `/volume1/docker/hypervault/backups:/backups` — 按小米账号隔离的手机整机/相册备份与回收站
- 容器内 `/run/hypervault` — 私有 `smbd` 运行态（`lock/msg.sock`、`private`、`smbpasswd`），**彻底免疫群晖、TrueNAS 等共享文件夹继承式 Windows ACL 报错**，无需对共享目录执行 `synoacltool -del`。

## 快速拉取与启动

1. 使用 GHCR 多架构镜像启动（推荐）：
   ```bash
   cd /volume1/docker/hypervault
   # 若从仓库直接下载 docker-compose.yml，请把 PUID/PGID 改为 1026/100（或按 `id` 输出填写），并将卷路径改为群晖实际目录
   sudo docker compose pull
   sudo docker compose up -d
   ```
   > 离线环境备选：也可先下载离线包后执行 `sudo docker load -i hypervault-0.3.21-amd64.tar`，再把 `docker-compose.yml` 中的 `image:` 指向 `hypervault:0.3.21`。
2. 检查健康状态：
   ```bash
   curl -s http://127.0.0.1:8868/api/v1/health
   ```
3. 浏览器访问：`http://<NAS-IP>:8868/`（例如 `http://192.168.1.100:8868/`）

## 防火墙放行建议（仅内网网段）

| 端口 / 协议 | 用途 |
|---|---|
| `8868/tcp` | Web 管理页面与 REST/SSE 接口 |
| `1446/tcp`（多账号递增） | 隔离 SMB 备份传输代理 |
| `5353/udp` | mDNS 局域网设备发现（`_lyra-mdns._udp`） |
| `49521/udp`（多账号递增） | KCP 控制通道 |
| 高位 `udp` | DFS 动态数据通道临时端口 |

## 手机端绑定

1. 在 Web UI「小米账号」中新建槽位并点击「扫码登录」，使用小米手机/米家 App 扫码确认。
2. 手机（HyperOS 3.0.305+ / OS4.0）开启 **设置 → 设备互联**，与群晖处于同一局域网。
3. 前往 **设置 → 我的设备 → 备份与恢复 → 智能存储** 选择 HyperVault NAS。
4. 若路由器阻断组播，可在对应账号的「定向发现 IP」中填入手机 IPv4 地址。
