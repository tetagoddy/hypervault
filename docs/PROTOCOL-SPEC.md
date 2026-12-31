# HyperVault Clean-Room Wire Protocol Specification

> Version: 0.1.0 | License: MIT | Status: Clean-Room Interoperability Spec

This document specifies the abstract wire-level protocol implemented from scratch by **HyperVault** to interoperate with Xiaomi HyperOS (`3.0.305+` / `OS4.0`) native **Smart Storage** backup and restore. It contains **no** proprietary binaries, source code, icons, or real user/device credentials.

All numeric values are unsigned unless noted otherwise. Multi-byte integers specify explicit endianness (`BE` = big-endian, `LE` = little-endian).

---

## Architecture Overview

```
┌──────────────────────────────────────────────────────────────────────┐
│ Layer 7: Private smbd Isolation, Backup Format, Chunk Verify, FUSE   │
│   /run/hypervault/samba/<acct>/  |  descript.xml + .000..NNN + end   │
├──────────────────────────────────────────────────────────────────────┤
│ Layer 6: Smart Storage DFS (DistributedFile / DistributedFileServer) │
│   16B ChannelFrame | UDP DataSocket (TLV + AES-GCM) | NPacket | RPC  │
├──────────────────────────────────────────────────────────────────────┤
│ Layer 5: AccountPair Mutual Auth, Cached Keys & Record Encryption    │
│   UidFeature | 4-step P-256 ECDH + Cert3 | HKDF-SHA256 | AES-256-GCM │
├──────────────────────────────────────────────────────────────────────┤
│ Layer 4: UDP KCP Transport, Mesh Framing & Netbus Protobuf           │
│   KCP (conv=0x12345678, MTU=1400) | 4B Mesh | MiConnectFrame | 00150323
├──────────────────────────────────────────────────────────────────────┤
│ Layer 3: LAN Discovery (_lyra-mdns._udp.local.) & Directed Unicast   │
│   mDNS PTR/SRV/TXT/A | Binary AppData TLV | 224.0.0.251:5353         │
├──────────────────────────────────────────────────────────────────────┤
│ Layer 2: Device Identity & Cloud PKI (Cert2 / Cert3)                 │
│   ECDSA P-256 | CN=lyra.<hash>.<did>.20 | MIoT AES-GCM Signed RPC    │
├──────────────────────────────────────────────────────────────────────┤
│ Layer 1: Xiaomi Passport QR Login & miconnect Token Refresh          │
│   serviceLogin -> longPolling/loginUrl -> lp -> STS clientSign       │
└──────────────────────────────────────────────────────────────────────┘
```

### HyperVault Port & Directory Isolation Model

| Resource | Default | Scope |
|---|---|---|
| Web UI & REST/SSE API | `8868/tcp` (`WEB_PORT`) | `0.0.0.0:8868` |
| KCP Control Channel | `49521/udp + slot` (`KCP_PORT_BASE`) | Per Xiaomi account |
| External SMB Proxy | `1446/tcp + slot` (`SMB_PORT_BASE`) | `0.0.0.0`, metered by Go |
| Internal Private `smbd` | `24460/tcp + slot` | `127.0.0.1` loopback only |
| DFS Dynamic Data Socket | Ephemeral UDP (`port=0`) | Per active DFS channel |
| Persistent State | `/data` (`DATA_DIR`) | Identities, encrypted sessions, settings |
| Persistent Backups | `/backups` (`BACKUP_DIR`) | Per-account isolated folders + trash |
| Ephemeral Runtime | `/run/hypervault` (`RUN_DIR`) | Container-internal POSIX FS (`0700` safe) |

---

## Layer 1: Xiaomi Passport QR Login & `miconnect` Token Refresh

- **Origin**: `https://account.xiaomi.com`
- **Service ID (`sid`)**: `miconnect`
- **Response Prefix**: JSON responses may begin with `&&&START&&&`. Strip this exact prefix before JSON parsing.
- **Persistent `deviceId`**: Random ASCII string matching `[A-Za-z0-9_-]{16,32}` persisted per account and sent as cookie `deviceId` (domain `.account.xiaomi.com`, `Secure`).

### 1.1 QR Login State Machine

1. **Initialize Login**
   - `GET https://account.xiaomi.com/pass/serviceLogin?sid=miconnect&_json=true`
   - Parse JSON fields: `_sign`, `callback`, `qs`.
2. **Request QR URL**
   - `GET https://account.xiaomi.com/longPolling/loginUrl?sid=miconnect&_json=true&_sign=...&callback=...&qs=...`
   - Parse JSON fields:
     - `qr`: QR code image URL
     - `loginUrl`: Mobile confirmation URL
     - `lp`: Long-polling endpoint URL
     - `timeout`: Expiry window in seconds
3. **Long-Poll Confirmation**
   - `GET <lp>` with ~30s socket read timeout; retry on `ReadTimeout` until `timeout` elapses or the user cancels.
   - Confirmed payload provides: `userId`, `cUserId`, `passToken`, `ssecurity`, `nonce`, `location`.
4. **Exchange STS `serviceToken`**
   - Compute:
     ```
     clientSign = base64(SHA1("nonce=" + str(nonce) + "&" + ssecurity))
     ```
   - `GET <location>&clientSign=<url_encode(clientSign)>&_userIdNeedEncrypt=true`
   - Extract service token from `Set-Cookie` headers in priority order:
     1. `<cUserId>_serviceToken`
     2. `miconnect_serviceToken`
     3. `serviceToken`

### 1.2 Session Refresh

- `GET https://account.xiaomi.com/pass/serviceLogin?_locale=zh_CN&_snsNone=true&sid=miconnect&_json=true`
- Cookie header:
  ```
  passToken=<pt>; userId=<uid>; cUserId=<cuid>; deviceId=<devid>; uDevId=<base64(SHA1(uid + devid))>; locale=zh_CN
  ```
- Complete step 4 (`clientSign` → `<location>`) to obtain a fresh `serviceToken` and `ssecurity`.

### 1.3 Persistence & Redaction

- Store session JSON encrypted at rest at `<DATA_DIR>/accounts/<account_id>/session.enc` using **AES-256-GCM** (`nonce(12B) || ciphertext || tag(16B)`) keyed by a per-installation 32-byte master key (`0600`).
- **Redaction rule**: Never log `Cookie`, `passToken`, `ssecurity`, `serviceToken`, or long-poll query tickets.

---

## Layer 2: Device Identity & Cloud PKI (`Cert2` / `Cert3`)

Each Xiaomi account owns an isolated identity directory at `<DATA_DIR>/accounts/<account_id>/identity/` (`0700`):

| Artifact | Format | Notes |
|---|---|---|
| `device-hash.bin` | 32 random bytes | Raw `device_digest` |
| `did_encoded` | `base64url_nopad(device_digest)` | 43 ASCII chars |
| `did_short` | `device_digest[:4].hex().upper()` | 8 uppercase hex chars |
| `uni-did.txt` | UUIDv4 string | Installation unique ID |
| `signing-key.pem` | ECDSA P-256 (`SECP256R1`) private key | `0600` |
| `cert2.pem` | Intermediate CA X.509 PEM | Retrieved from cloud |
| `cert3.pem` | Leaf device X.509 PEM | Signed for `deviceType = 20` |

### 2.1 CSR Subject Format

```
account_hash = base64url_nopad(SHA256((did_encoded + user_id).encode("utf-8")))
CN = "lyra." + account_hash + "." + did_encoded + ".20"
```

- `CN` length is ~95 characters, intentionally exceeding X.520's customary 64-character recommendation. Libraries that enforce length validation (e.g. Python `cryptography`) must pass `_validate=False` when constructing the `NameAttribute` (with fallback for older versions).
- `device_type = 20` identifies a Xiaomi Smart Storage / NAS node.

### 2.2 Encrypted MIoT Cloud RPC

- **Request**: `POST https://idm.api.io.mi.com/app<uri>`
- **Important**: Signature calculation uses `<uri>` **without** the `/app` prefix.
- **Headers**:
  - `Content-Type: application/x-www-form-urlencoded`
  - `User-Agent: IDM`
  - `X-XIAOMI-PROTOCAL-FLAG: PROTOCAL-HTTPS`
  - `MIOT-ENCRYPT-ALGORITHM: ENCRYPT-AES`
  - `SHA-ALGORITHM: HASH-SHA256`
  - `X-Trace-Id: <random 32 lowercase hex>`
  - `Cookie: cUserId=<cUserId>;serviceToken=<serviceToken>`
- **Cryptographic Envelope**:
  ```
  raw_nonce    = rand(8) || BE32(floor(unix_seconds / 60))   # 12 bytes
  _nonce       = base64(raw_nonce)
  key          = SHA256(base64_decode(ssecurity) || raw_nonce)  # 32 bytes
  signed_nonce = base64(key)
  gcm_iv       = rand(12)
  data         = base64(gcm_iv || AES-256-GCM(key, gcm_iv, aad="", compact_json))
  rc4_hash__   = 10 random ASCII alphanumeric characters
  signature    = base64(SHA256("POST&" + uri + "&data=" + data + "&rc4_hash__=" + rc4_hash__ + "&" + signed_nonce))
  ```
- **Form Fields**: `_nonce`, `data`, `rc4_hash__`, `signature`
- **Response Decryption**: `base64_decode(body)` → `iv(12B) || ciphertext || tag(16B)` → decrypt with `AES-256-GCM(key, iv, aad="")` → UTF-8 JSON.

### 2.3 Endpoints

| Purpose | `<uri>` | Payload |
|---|---|---|
| Fetch Cert2 intermediate CA | `/appgateway/miot/miconnect_server/MiconnectService/common/lv2Cert` | `{}` |
| Issue Cert3 leaf certificate | `/appgateway/miot/miconnect_server/MiconnectService/common/lyra/getCert` | `{"did": did_encoded, "deviceType": 20, "csr": csr_pem}` |
| Pull account device directory | `/appgateway/miot/miconnect_server/MiconnectService/dm/lyra/pullDeviceInfo` | `{"bizCode": 1, "did": did_encoded, "maxNum": 100, "pullType": "DEFAULT"}` |
| Delete device registration | `/appgateway/miot/miconnect_server/MiconnectService/dm/lyra/deleteDevice` | `{"did": did_encoded}` |

### 2.4 Pinned Intermediate Certificate Allowlist

- DER SHA-256 lowercase hex of the known Mijia Cert2 intermediate CA:
  ```
  a880a6b728b87fee49a4006d5d3e8d7f85bf61d6acea147088712ff8babf7c7e
  ```
- During peer handshake verification, a freshly fetched account `cert2.pem` (and any allowlisted intermediate) may serve as a chain intermediate, provided signature verification (`ECDSA-SHA256`), validity window, CA flag, and leaf non-CA constraints all pass.

---

## Layer 3: LAN Discovery (`_lyra-mdns._udp.local.`)

- **Service Type**: `_lyra-mdns._udp.local.`
- **Multicast Group**: `224.0.0.251:5353` (bind with `SO_REUSEADDR` and `SO_REUSEPORT` so multiple accounts share port 5353 in the same container)
- **Instance Name**: `<did_short>._lyra-mdns._udp.local.`
- **Host Name**: `<did_short>.local.`
- **DNS Header Flags**: `0x8400` (`QR=1, AA=1`), `TTL=120s`

### 3.1 Answer / Additional Records

| Type | Code | Class | Name | Value |
|---|---|---|---|---|
| `PTR` | 12 | `0x0001` | `_lyra-mdns._udp.local.` | `<instance>` |
| `SRV` | 33 | `0x8001` | `<instance>` | `priority=0, weight=0, port=5353, target=<hostname>` |
| `TXT` | 16 | `0x8001` | `<instance>` | `AppData=<std_base64>`, `MediumType=<decimal>` |
| `A` | 1 | `0x8001` | `<hostname>` | 4-byte IPv4 address |

> Note: The SRV port is always `5353`. The actual UDP KCP listener port is carried inside `AppData` TLV `0x0a`.

### 3.2 Binary `AppData` Format

Fixed header (9 bytes when signed in; 7 bytes without account):

```
Offset  Size  Field
0       2     flags (BE16): 0x0041 (account present) | 0x0040 (no account)
2       1     device_type: 20 (0x14 = Smart Storage NAS)
3       4     device_digest[0:4]
7       2     account_digest[0:2]  (SHA256(user_id.encode())[0:2]; omitted if 0x0040)
```

Followed by ordered TLV records (`tag:u8, len:u8, value[len]`, total `AppData` base64 string must fit within 255 bytes per DNS TXT string):

| Tag | Meaning | Encoding |
|---|---|---|
| `0x00` | Head extension | `bytes([0x01, conn_medium])` (`conn_medium=0x04` for LAN/WIFI_LAN) |
| `0x0a` | KCP endpoint | `b"\x01" + BE16(kcp_port)` |
| `0x01` | Networking bitmap | `bytes([0x20])` |
| `0x23` | Networking service marker | Empty `b""` followed by another `0x23` with `LE16(state_version)` |
| `0x02` | UTF-8 display name | `display_name.encode("utf-8")[:63]` |

### 3.3 Medium Normalization

Main LAN link media (`{0x40, 0x80, 0x100, 0x200, 0x2000, 0x4000, 0x8000, 0x100000}`) map to `WIFI_LAN` connection capability `0x80` → compact wire byte `0x04`. Default `MediumType` TXT value for Ethernet NAS is `8192` (`0x2000`).

### 3.4 Directed Unicast Discovery

To support VLANs/mesh Wi-Fi that drop multicast, operators may configure up to 32 phone IPv4 addresses. Every announcement cycle also sends the identical mDNS answer packet via unicast UDP to `(target_ip, 5353)`.

---

## Layer 4: UDP KCP Transport, Mesh Framing & Netbus Protobuf

### 4.1 KCP Framing

- 24-byte little-endian header: `<IBBHIIII` → `(conv, cmd, frg, wnd, ts, sn, una, len)`
- Fixed conversation ID: `conv = 0x12345678` (`305419896`)
- Commands: `PUSH=81`, `ACK=82`, `WASK=83`, `WINS=84`
- Recommended parameters: `mtu=1400`, `mss=1376`, `nodelay=1`, `interval=10..20ms`, `fastresend=2`, `nc=1`, `snd_wnd=128`, `rcv_wnd=128`.

### 4.2 Mesh Stream Framing

```
Byte 0:   (version & 0x07) | ((data_type & 0x1F) << 3)   # version = 1
Byte 1:   header_len                                      # encoder writes 4; decoder accepts 4..15 with upper nibble 0
Bytes 2-3: BE16(total_len)                                # includes header_len; max 65535
Bytes header_len..total_len: payload
```

| `data_type` | Byte 0 | Description |
|---|---|---|
| `1` | `0x09` | Physical control (`MiConnectFrame.v0.physical`) |
| `2` | `0x11` | Logical control (`MiConnectFrame.v0.logical`) |
| `4` | `0x21` | Encrypted user payload: `dest_logical_id:u8` + `AES-256-GCM record` |
| `5` | `0x29` | Flagged user payload: `dest_logical_id:u8` + `encrypted_flag:u8` + `payload` |

### 4.3 Netbus Protobuf Schemas

Decoders **must** skip unknown protobuf field numbers and preserve bounded depth/size checks. In particular, **HyperOS 4.0** transmits field `8` (`unknown_8_wire`, length-delimited bytes) inside `SyncRequest`.

- `MiConnectFrame`: `1: version(int32)`, `2: v0(V0Frame)`
- `V0Frame`: `1: logical(repeated LogiConnFrame)`, `2: physical(PhysConnFrame)`
- `PhysConnFrame`: `1: connection_id(uint32)`, `2: frame_type(int32: 1=sync_req, 2=sync_resp, 3=update_device, 4=keepalive_req, 5=keepalive_resp, 6=disconnect_req, 7=disconnect_resp, 8=update_net)`, `3: sync_request`, `4: sync_response`, `5: update_device_wire(bytes)`, `6: keep_alive_request`, `7: keep_alive_response`, `8: disconnect_request`, `9: disconnect_response`, `10: update_network_wire(bytes)`
- `SyncRequest`: `1: timestamp_ms(uint64)`, `2: device(DeviceInfo)`, `3: peer_connection_id(uint32)`, `4: private_data(bytes)`, `5: medium_type_group(uint32)`, `6: network_info_wire(repeated bytes)`, `7: ext_options(PhysConnExtOptions)`, `8: unknown_8_wire(bytes)`
- `SyncResponse`: `1: timestamp_ms(uint64)`, `2: device(DeviceInfo)`, `3: peer_connection_id(uint32)`, `4: private_data(bytes)`, `5: status(uint32)`, `6: network_info_wire(repeated bytes)`
- `KeepAlive`: `1: timestamp_ms(uint64)`, `2: flag(uint32)`, `3: peer_timestamp_ms(uint64)`, `4: unknown_4(uint32)`
- `DeviceInfo`: `1: unknown_1(uint32)`, `2: device_id(bytes, 8-byte uppercase ASCII hex short ID)`, `3: has_account(bool)`, `4: account_id(bytes, 4-byte uppercase ASCII hex account digest prefix)`, `5: device_type(uint32=20)`, `6: name(string)`, `7: unknown_7(int32)`, `8: os_version(string)`, `9: unknown_9(uint32)`, `10: wifi_capabilities_wire(bytes)`, `11: lyra_version(string)`, `12: detail_state_wire(bytes)`
- `LogiConnFrame`: `1: local_id(uint32)`, `2: remote_id(uint32)`, `3: logical_connection_id(uint32)`, `4: encrypted(bool)`, `5: inner_wire(bytes)`
- `LogiConnInnerFrame`: `1: frame_type(int32: 1=request, 2=response, 3=response_ack, 4=disconnect, 5=sync_info, 6=auth_handshake)`, `2: request(LogiRequest)`, `3: response(LogiResponse)`, `4: response_ack(LogiResponseAck)`, `5: disconnect(Disconnect)`, `6: sync_info_wire(bytes)`, `7: auth_handshake(AuthHandshakeFrame)`, `8: upgrade_wire(bytes)`
- `LogiRequest`: `1: peer_confirm(bool)`, `2: service_name(string)`, `3: private_data(bytes)`, `4: trust_level(uint32)`, `5: unknown_5(uint32)`, `6: user_medium_type(uint32)`, `7: support_no_security(bool)`, `10: options_wire(bytes)`
- `LogiResponse`: `1: status(uint32)`, `2: private_data(bytes)`, `3: unknown_3(bool)`, `4: options_wire(bytes)`
- `LogiResponseAck`: `1: status(uint32)`, `2: private_data(bytes)`, `3: options_wire(bytes)`
- `AuthHandshakeFrame`: `1: key_index(uint32)`, `2: data(bytes)`
- `SyncInfo`: `1: timeout_ms(uint64)`, `2: trust_level(uint32, 0x10=same_account)`, `3: device_key_index(uint64)`, `4: service_name(string)`, `5: uid_feature_wire(bytes)`, `6: encrypted_credential(bytes)`, `7: unknown_7(uint32)`, `8: cached_inner_wire(bytes)`, `9: capacity_wire(bytes)`

### 4.4 Networking Sync Service (`"00150323"`)

Carried as user payload on an authenticated logical connection for service `"00150323"` (payload module `0`). `NetworkingEnvelope`: `1: kind(uint64)`, `5: sync(NetworkingSyncBody)`, `6: reply(NetworkingReplyBody)`.

`TrustedDeviceInfo` advertises:
- `1: device_name(string)`, `2: device_type(20)`, `3: did_encoded(base64url_nopad(device_digest), ASCII)`, `4: account_id(SHA256(uid)[:2] 4-byte uppercase ASCII hex)`, `8: state_version`
- `14: business_services`:
  - `DeviceService(name="DistributedFile", app="com.milink.service", status=1)`
  - `DeviceService(name="DistributedFileServer", app="com.milink.service", status=1)`
- `15: trusted_group_info`: `Outer(1=1, 3=Inner(1=3, 4=DeviceCredential(1=rand32, 2=cert3_der, 3=ecdsa_sha256_der(rand32))))`
- `18: mtu(1400)`, `20: market_name`, `21: medium_types(8192)`, `23: device_id_short(8-byte uppercase ASCII hex)`, `24: model_name("HyperVault")`, `25: kcp_port`, `29: lyra_switch(1)`, `32: uni_did`, `34: os_version("1.0")`, `35: ip`, `39: origin_account_id(ASCII account uid)`, `40: trusted_types(1)`.

One-way `cmd=3` change notifications update cached peer `model_name`, `market_name`, `os_version`, and `device_id`.

---

## Layer 5: AccountPair Mutual Auth & Connection Encryption

### 5.1 Constants & AEAD Format

- `SESSION_SALT = 329bfc53393655d75ab08398ca9191effaa337f2e0beb573b1f9a3d015576480`
- `TICKET_SALT  = 7a83e2dc8e9a9337c78ec135fc399dc3705696e3949e4977ddb2d167feb00811`
- Every AES-256-GCM record uses: `nonce(12B) || ciphertext || tag(16B)` with **empty AAD**.

### 5.2 UidFeature

Protobuf `{1: nonce_8b, 2: SHA256(nonce_8b || SHA256(user_id.encode("utf-8")))}`.

### 5.3 Four-Step `AccountPair` Handshake (`AuthEnvelope.family=1, pair=field 6`)

1. **`PairClientNotify` (`kind=1`)**: Receives `client_random(32B)`, `client_eph_pub(65B uncompressed P-256)`, and optional `ticket_capability`.
2. **`PairServerNotify` (`kind=2`)**: Generates ephemeral P-256 keypair and `server_random(32B)`. Computes `ecdh_secret = ECDH(server_eph_priv, client_eph_pub)`. Signs `server_eph_pub || client_eph_pub` with local `Cert3` private key (`ECDSA-SHA256-DER`). Encodes `Credential{1: cert3_der, 2: signature}`, encrypts with `AES-256-GCM(ecdh_secret)`, and sends.
3. **`PairClientFinished` (`kind=3`)**: Decrypts peer `Credential` with `AES-256-GCM(ecdh_secret)`. Verifies:
   - X.509 validity period, CA signature chain to `cert2`/pinned root, leaf non-CA, P-256 public key.
   - Leaf CN format `lyra.<hash>.<peer_did>.<peer_type>[.<ability>]` with `hash == base64url_nopad(SHA256(peer_did + local_user_id))`.
   - `peer_sig` over `client_eph_pub || server_eph_pub`.
4. **`PairServerFinished` (`kind=4`)**:
   - `session_key = HKDF-SHA256(salt=SESSION_SALT, ikm=ecdh_secret, info=client_random || server_random, len=32)`
   - Optional `ticket_key = HKDF-SHA256(salt=TICKET_SALT, ikm=ecdh_secret, info=client_random || server_random, len=32)`
   - `proof = AES-256-GCM(session_key, ecdh_secret || server_eph_pub)`
   - Installs `session_key` as `ConnectionCipher` for control frame types `{1, 2, 3, 7}` and user payload types `4` / `5`.

### 5.4 Cached-Key Quick Re-Auth

Maintain a bounded in-memory cache (TTL 900s, max 32 entries) keyed by peer short ID. When `SyncInfo` contains `cached_inner_wire`, decrypt and verify against the cached `ticket_key` and non-replay counter. On miss/failure, request a fresh full `AccountPair` handshake (never grant trust implicitly).

---

## Layer 6: Smart Storage DFS & JSON-RPC 2.0

Logical service identifiers:
- `com.milink.service:DistributedFile`
- `com.milink.service:DistributedFileServer`

### 6.1 Channel Control Frame (16 bytes)

```
Bytes 0-3:  0x10, 0x00, protocol_type, 0x10
Bytes 4-5:  BE16(len(payload) + 16)
Byte 6:     0x00 (no message_id) | 0x12 (message_id present)
Bytes 7-8:  BE16(message_id) if byte 6 == 0x12 else 0x00, 0x00
Bytes 9-15: 0x00 * 7
```

`protocol_type`: `1=external_data` (`BE32(dest_channel_id) || packet_wire`), `2=request_of_peer_port`, `3=response_of_peer_port`.

### 6.2 Channel Protobuf Messages

- `UserInfo`: `1: unknown_1(uint32)`, `2: app_id(string)`, `3: signature(string)`, `4: user_data(string JSON)`, `5: system_data(bytes)`, `6: unknown_6(uint32)`, `10: quick_peer_port_wire(bytes)`, `11: quick_proxy_wire(bytes)`
- `RequestOfPeerPort`: `1: client_channel_id(int32)`, `2: unknown_2(int32)`, `3: connection_id(int32)`, `4: trans_key(bytes 32B)`, `5: user_security_key(bytes)`
- `ResponseOfPeerPort`: `1: client_channel_id(int32)`, `2: server_channel_id(int32)`, `3: port(int32)`, `4: unknown_4(int32)`, `5: unknown_5(int32)`, `6: status(int32=0)`, `7: user_security_key(bytes)`

### 6.3 Dynamic UDP Data Socket (`DataSocketServer`)

1. Bind ephemeral UDP socket (`port=0`) on the NAS LAN IP; send bound port in `ResponseOfPeerPort` immediately.
2. Run KCP (`conv=0x12345678`) with the peer IP.
3. TLV header: `BE16(node_type) || BE16(tag) || BE32(length)`.
4. **Bootstrap Negotiation (plaintext)**:
   - Both negotiation messages use outer `BE16(0)` and group `(0x100, 0)` (avoiding collision with `NPacket` data frames, which use outer `BE16(1)` / `BE16(5)`):
   - `CLIENT_INFO` (3 fields): root `(0x101, 0xffff)` → `BE16(0)` + group `(0x100, 0)` → `(3, 0, BE32(server_channel_id))`, `(3, 1, BE32(version=1))`, `(3, 2, BE32(mtu))`.
   - `SERVER_INFO` (2 fields): root `(0x101, 0xffff)` → `BE16(0)` + group `(0x100, 0)` → `(3, 0, BE32(server_channel_id))`, `(3, 1, BE32(mtu=0))`. Setting `mtu=0` disables fragment mode.
5. **Encrypted Data Packet (post-negotiation)**:
   ```
   b"\x81\x04" || BE16(total_len) || nonce(12B) || AES-256-GCM(trans_key, nonce, aad="", npacket)
   ```
6. **`NPacket` TLV**:
   - Root `(0x101, 0xffff)` → `BE16(kind)` + group `(0x100, kind)` (`kind=1` standard, `kind=5` with `message_id`).
   - Child `(5, 0, utf8_json_bytes)`.
   - If `kind=5`: child `(7, 1, BE16(message_id))`.

### 6.4 DistributedFile JSON-RPC 2.0 Methods

Strict JSON-RPC 2.0 (`"jsonrpc": "2.0"`), compact UTF-8 JSON, no duplicate keys or non-finite numbers.

| Method | Params | Response Behavior |
|---|---|---|
| `distributedfile.init` | `[peer_did, ServiceRef]` (`handleName` matches `serverstatuslistener@-?\d+`) | Send two packets: (1) `result: null` for `req_id`; (2) callback request `<handleName>.onInitResult` with `[server_did_short, 0, SambaUserInfo]` |
| `distributedfile.getPathInfo` | `[peer_did]` | In flat `/storage` layout, ensure `backups/AllBackup`, `backups/AppBackup`, and allowlisted internal relative symlinks `.AllBackup`/`.AppBackup`, returning `mAbsolutePath: "/XiaomiStorage"` (or legacy `/XiaomiStorage/backups/devices/<MarketName>--<device_id>/` when legacy device dirs exist, or active FUSE restore mount). Return `[{"mType":0,"mDiskName":"XiaomiStorage","mAbsolutePath":"...","mTotalSize":total,"mAvailableSize":free,"mShowPathInfo":false,"mSubPaths":[]}]` |
| `distributedfile.isExist` | `[peer_did, dfs_abs_path]` | Strictly confine to account/device root (allowing only `.AllBackup`/`.AppBackup` symlinks pointing inside `backups/`); return boolean |
| `distributedfile.removeDirectory` | `[peer_did, dfs_abs_path]` | Refuse root/device directories, `backups/`/`.AllBackup`/`.AppBackup` containers, finalized backups (`end` present on snapshot or any descendant), root-level hidden system entries, and read-only `.restore` mounts; move regular user folders/files atomically (O(1)) into unified `.hypervault-trash/` with `meta.json`; permit removing incomplete backup metadata; return `0` or error `-32603` |
| `distributedfile.getFileMd5Async` | `[peer_did, dfs_abs_path, req_id]` | Return error `{"code": -32601, "message": "Use getFileMd5"}` (triggers client fallback to sync MD5) |
| `distributedfile.getFileMd5` | `[peer_did, dfs_abs_path]` | Worker pool (`max_workers=2`), `O_NOFOLLOW`, stream 1 MiB chunks; compare `(st_size, st_mtime_ns)` before & after; retry up to 3 times with 300ms settle delay if actively flushing via SMB; return 32-char lowercase hex MD5 |
| `distributedfile.sendCustomRequest` | `[peer_did, "android_type_monitor_folder", arg]` | Return success `-1` (declines folder monitoring) |
| Any other method | `*` | Return error `-32601` (`Method not found`) |

`SambaUserInfo` payload:
```json
{
  "mUserName": "<account_smb_user>",
  "mPassword": "<ephemeral_32char_password>",
  "mPort": 1446,
  "mSambaRoot": "XiaomiStorage",
  "mSambaRootList": ["XiaomiStorage"]
}
```

---

## Layer 7: Private `smbd` Isolation, Backup Format & FUSE Restore

### 7.1 Synology ACL-Immune Private `smbd`

Every active Xiaomi account receives an isolated runtime directory strictly inside container-local `/run/hypervault/samba/<account_id>/`:
- `private/` (`0700`)
- `lock/` (`0755`)
- `lock/msg.sock/` (`0700`)
- `state/`, `cache/`, `run/`, `ncalrpc/` (`0755`)
- `smbpasswd` (`0600`) — generated directly with NT hash `MD4(UTF-16LE(password))`
- `smb.conf` (`0600`) — binds `127.0.0.1:<24460 + slot>`, SMB2_02–SMB3, `follow symlinks = yes`, `wide links = no`, `disable netbios = yes`, `veto files = /.hypervault-managed/.hypervault-trash/`, plus `vfs_recycle` routing single-file deletions into `.hypervault-trash/.smb-recycle` (auto-ingested into the unified Web Recycle Bin)
- `smbd.log` — never written to `/var/log/samba`

A Go TCP proxy listens on `0.0.0.0:<SMB_PORT_BASE + slot>` and forwards bidirectionally to `127.0.0.1:<24460 + slot>`, metering atomic RX/TX bytes and rolling throughput.

### 7.2 Backup Directory Layout & Native Chunks

```
<BACKUP_DIR>/<account_dir>/backups/
  devices/<SanitizedMarketName>--<device_id>/
    .AllBackup/<YYYYMMDD_HHMMSS>/
      descript.xml
      end
      AppName(com.example.app).bak
      LargeApp(com.example.large).bak.000
      LargeApp(com.example.large).bak.001
      backup_wechat.zip.000
      AppName(com.example.app).split
    .AppBackup/...
    DCIM/... / Gallery/...
  .restore/
    active.json
    <target_device_id>/   (read-only go-fuse/v2 mount when armed)
```

Snapshot states:
- `complete`: Both `descript.xml` and `end` exist.
- `descriptor_only`: `descript.xml` exists without `end`.
- `in_progress`: Directory exists without `descript.xml`.

Native chunk verification accepts either the exact declared filename `X` or contiguous 3-digit zero-padded slices `X.000 .. X.NNN` without gaps, verifying total size and optional streaming MD5 across chunks **without** duplicating or merging files on disk.

### 7.3 Cross-Device Read-Only FUSE Restore

When `/dev/fuse` is available and a restore task is armed for `(account_id, source_snapshot_path, target_device_id)`:
1. Mount a read-only `go-fuse/v2` view at `<account_dir>/backups/.restore/<target_device_id>` mapping the DFS restore hierarchy read-only to the source snapshot.
2. Atomically write `<account_dir>/backups/.restore/active.json`.
3. `distributedfile.getPathInfo` redirects `target_device_id` to `/XiaomiStorage/backups/.restore/<target_device_id>` while all mutating syscalls return `EROFS`.
4. Unmount cleanly on completion, cancellation, or `SIGTERM`.

If `/dev/fuse` is unavailable, `fuseAvailable=false` is reported cleanly and all non-cross-device features remain fully operational.

---

## Security & Clean-Room Compliance Notes

- Strict canonical path confinement rejecting `..`, backslashes, NUL bytes, and symlinks escaping storage roots.
- Zero copied third-party code, proprietary binaries, or branding assets.
- All HyperVault source code, Web UI, and icons are original and released under the MIT License.
