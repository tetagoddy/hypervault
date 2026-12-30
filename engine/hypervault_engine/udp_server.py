"""UDP KCP server tying Layers 3-6 together for one Xiaomi account."""

from __future__ import annotations

import hashlib
import secrets
import select
import socket
import threading
import time
from dataclasses import dataclass, field
from typing import Callable, Dict, List, Optional, Tuple

from cryptography import x509

from .auth import (
    AccountPairServer,
    AuthError,
    AuthFallbackNeeded,
    ConnectionCipher,
    VerifiedKeyCache,
    build_uid_feature,
    encode_auth_error,
    verify_uid_feature,
)
from .cloud_pki import DeviceIdentity
from .dfs_rpc import DfsRpcService
from .dfs_transport import (
    DFS_LOGICAL_SERVICE,
    FILE_LOGICAL_SERVICE,
    PROTO_EXTERNAL_DATA,
    PROTO_REQUEST_PEER_PORT,
    PROTO_RESPONSE_PEER_PORT,
    DfsDataEndpoint,
    PeerPortRequest,
    PeerPortResponse,
    UserInfo,
    decode_channel_frame,
    decode_external_data,
    encode_channel_frame,
    encode_external_data,
    encode_rpc_user_info,
)
from .framing import (
    DATA_TYPE_CONTROL,
    DATA_TYPE_ENCRYPTED_PAYLOAD,
    DATA_TYPE_FLAGGED_PAYLOAD,
    DATA_TYPE_LOGICAL,
    DATA_TYPE_PHYSICAL,
    ENCRYPTED_CONTROL_TYPES,
    LOGI_AUTH_HANDSHAKE,
    LOGI_DISCONNECT,
    LOGI_REQUEST,
    LOGI_RESPONSE,
    LOGI_RESPONSE_ACK,
    LOGI_SYNC_INFO,
    NETWORKING_SERVICE_NAME,
    PHYS_DISCONNECT_REQ,
    PHYS_DISCONNECT_RESP,
    PHYS_KEEPALIVE_REQ,
    PHYS_KEEPALIVE_RESP,
    PHYS_SYNC_REQ,
    PHYS_SYNC_RESP,
    PHYS_UPDATE_DEVICE,
    PHYS_UPDATE_NET,
    AuthHandshakeFrame,
    DeviceInfo,
    KeepAlive,
    LogiConnFrame,
    LogiConnInnerFrame,
    LogiResponse,
    MeshDecoder,
    MiConnectFrame,
    PeerMetadata,
    PhysConnFrame,
    SyncInfo,
    SyncResponse,
    build_account_group_proof,
    build_networking_reply,
    build_trusted_device_info,
    encode_mesh,
    pack_logical_payload,
    parse_networking_envelope,
    unpack_logical_payload,
    unwrap_networking_payload,
    wrap_networking_payload,
)
from .kcp import CMD_ACK, CMD_PUSH, CMD_WASK, CMD_WINS, KCP_CONV, KCP_HEADER, KcpSession
from .protobuf_wire import describe_protobuf_shape
from .storage_adapter import StorageAdapter


@dataclass
class LogicalSession:
    local_id: int
    remote_id: int
    logical_conn_id: int
    service_name: str = ""
    auth_server: Optional[AccountPairServer] = None
    cipher: Optional[ConnectionCipher] = None
    authenticated: bool = False
    peer_channel_id: int = 0
    server_channel_id: int = 0
    dfs_endpoint: Optional[DfsDataEndpoint] = None
    rpc_service: Optional[DfsRpcService] = None
    user_mesh_control: Optional[int] = None
    user_mesh_type: int = DATA_TYPE_ENCRYPTED_PAYLOAD
    user_payload_traced: bool = False


@dataclass
class PeerState:
    addr: Tuple[str, int]
    peer_conn_id: int = 0
    local_conn_id: int = 1
    kcp: KcpSession = field(default_factory=lambda: KcpSession(conv=KCP_CONV))
    decoder: MeshDecoder = field(default_factory=MeshDecoder)
    logical: Dict[int, LogicalSession] = field(default_factory=dict)
    metadata: PeerMetadata = field(default_factory=PeerMetadata)
    last_seen: float = field(default_factory=time.time)
    authenticated: bool = False
    kcp_conv_adopted: bool = False
    trace_count: int = 0


class HyperVaultUdpServer:
    """Single-account KCP/Netbus/AccountPair/DFS listener."""

    def __init__(
        self,
        *,
        host_ip: str,
        kcp_port: int,
        user_id: str,
        identity: DeviceIdentity,
        display_name: str,
        storage: StorageAdapter,
        state_version: int = 1,
        on_event: Optional[Callable[[str, dict], None]] = None,
        auth_idle_timeout: float = 3600.0,
        unauth_idle_timeout: float = 15.0,
        async_remove_dir: bool = True,
    ) -> None:
        self.host_ip = host_ip
        self.kcp_port = kcp_port
        self.user_id = user_id
        self.identity = identity
        self.display_name = display_name
        self.storage = storage
        self.state_version = state_version
        self._on_event = on_event

        self._sock: Optional[socket.socket] = None
        self._stop = threading.Event()
        self._thread: Optional[threading.Thread] = None
        self._peers: Dict[Tuple[str, int], PeerState] = {}
        self._key_cache = VerifiedKeyCache()
        self._next_logical_id = 1
        self._next_channel_id = 100
        self._lock = threading.RLock()
        self._defer_depth = 0
        self._deferred_events: List[Tuple[str, dict]] = []
        self._rpc_out_lock = threading.Lock()
        self._pending_rpc_out: List[Tuple[Tuple[str, int], int, bytes]] = []
        self._last_drop_log: Dict[str, float] = {}
        self._auth_idle_timeout: float = 0.0 if auth_idle_timeout <= 0 else max(60.0, float(auth_idle_timeout))
        self._unauth_idle_timeout: float = max(5.0, float(unauth_idle_timeout))
        self._async_remove_dir: bool = bool(async_remove_dir)
        self._started_ms = int(time.monotonic() * 1000)

    def _emit(self, event: str, data: dict) -> None:
        if self._defer_depth > 0:
            self._deferred_events.append((event, data))
            return
        if self._on_event:
            try:
                self._on_event(event, data)
            except Exception:
                pass

    def _flush_deferred_events(self) -> None:
        while self._deferred_events:
            batch = self._deferred_events[:]
            self._deferred_events.clear()
            for ev, data in batch:
                if self._on_event:
                    try:
                        self._on_event(ev, data)
                    except Exception:
                        pass

    def update_identity_meta(self, *, display_name: Optional[str] = None, state_version: Optional[int] = None) -> None:
        with self._lock:
            if display_name is not None:
                self.display_name = display_name
            if state_version is not None:
                self.state_version = state_version

    def update_protocol_settings(
        self,
        *,
        auth_idle_timeout: Optional[float] = None,
        unauth_idle_timeout: Optional[float] = None,
        async_remove_dir: Optional[bool] = None,
    ) -> None:
        with self._lock:
            if auth_idle_timeout is not None:
                self._auth_idle_timeout = 0.0 if auth_idle_timeout <= 0 else max(60.0, float(auth_idle_timeout))
            if unauth_idle_timeout is not None:
                self._unauth_idle_timeout = max(5.0, float(unauth_idle_timeout))
            if async_remove_dir is not None:
                self._async_remove_dir = bool(async_remove_dir)
                for p in self._peers.values():
                    for ls in p.logical.values():
                        if ls.rpc_service is not None:
                            ls.rpc_service.set_async_remove_dir(self._async_remove_dir)

    def touch_peers_by_ip(self, ips: List[str]) -> int:
        if not ips:
            return 0
        ip_set = set(ips)
        now_ts = time.time()
        touched = 0
        with self._lock:
            for p in self._peers.values():
                if (p.authenticated or p.peer_conn_id != 0) and p.addr[0] in ip_set:
                    if now_ts > p.last_seen:
                        p.last_seen = now_ts
                    touched += 1
        return touched

    def _intermediates(self) -> List[x509.Certificate]:
        if self.identity.cert2_pem:
            return [x509.load_pem_x509_certificate(self.identity.cert2_pem)]
        return []

    def _own_device_info(self) -> DeviceInfo:
        acct_prefix = hashlib.sha256(self.user_id.encode("utf-8")).digest()[:2].hex().upper().encode("ascii")
        return DeviceInfo(
            device_id=self.identity.did_short.encode("ascii"),
            has_account=True,
            account_id=acct_prefix,
            device_type=self.identity.device_type,
            name=self.display_name,
            os_version="1.0",
            lyra_version="1.0",
        )

    def _own_trusted_info(self) -> bytes:
        group_proof = b""
        c3 = self.identity.cert3_der
        if c3:
            group_proof = build_account_group_proof(self.identity.private_key, c3)
        return build_trusted_device_info(
            device_name=self.display_name,
            device_digest=self.identity.device_digest,
            account_uid=self.user_id,
            kcp_port=self.kcp_port,
            host_ip=self.host_ip,
            uni_did=self.identity.uni_did,
            state_version=self.state_version,
            trusted_group_info=group_proof,
        )

    def peer_summaries(self) -> List[dict]:
        with self._lock:
            chosen: Dict[str, dict] = {}
            for p in self._peers.values():
                if not p.authenticated and p.peer_conn_id == 0:
                    continue
                did_short = (p.metadata.device_id_short or "").lower()
                key = did_short or f"ip:{p.addr[0]}"
                item = {
                    "ip": p.addr[0],
                    "port": p.addr[1],
                    "deviceId": did_short or f"{p.peer_conn_id:x}",
                    "deviceType": p.metadata.device_type,
                    "name": p.metadata.device_name or p.metadata.market_name or "HyperOS Phone",
                    "marketName": p.metadata.market_name,
                    "model": p.metadata.model_name,
                    "osVersion": p.metadata.os_version,
                    "authenticated": p.authenticated,
                    "lastSeen": int(p.last_seen),
                }
                prev = chosen.get(key)
                if prev is None:
                    chosen[key] = item
                    continue
                item_rank = (1 if item["authenticated"] else 0, item["lastSeen"])
                prev_rank = (1 if prev["authenticated"] else 0, prev["lastSeen"])
                winner, loser = (item, prev) if item_rank >= prev_rank else (prev, item)
                for field_name in ("marketName", "model", "osVersion"):
                    if not winner[field_name] and loser[field_name]:
                        winner[field_name] = loser[field_name]
                chosen[key] = winner
            return list(chosen.values())

    def start(self) -> None:
        sock = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
        sock.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
        sock.bind(("0.0.0.0", self.kcp_port))
        sock.setblocking(False)
        self._sock = sock
        self.kcp_port = sock.getsockname()[1]
        self._stop.clear()
        self._thread = threading.Thread(target=self._run, name=f"hv-kcp-{self.kcp_port}", daemon=True)
        self._thread.start()
        self._emit("listener_started", {"host": self.host_ip, "kcpPort": self.kcp_port})

    def stop(self) -> None:
        self._stop.set()
        if self._thread:
            self._thread.join(timeout=2.0)
            self._thread = None
        with self._lock:
            for p in self._peers.values():
                for ls in p.logical.values():
                    if ls.dfs_endpoint:
                        ls.dfs_endpoint.stop()
                    if ls.rpc_service:
                        ls.rpc_service.close()
            self._peers.clear()
        if self._sock:
            try:
                self._sock.close()
            except OSError:
                pass
            self._sock = None
        self._emit("listener_stopped", {"kcpPort": self.kcp_port})

    def _send_frame(self, peer: PeerState, frame: MiConnectFrame, *, data_type: Optional[int] = None) -> None:
        if data_type is None:
            data_type = DATA_TYPE_PHYSICAL if (frame.physical is not None and not frame.logical) else DATA_TYPE_LOGICAL
        peer.kcp.send(encode_mesh(data_type, frame.encode()))

    def _send_logical(self, peer: PeerState, ls: LogicalSession, inner: LogiConnInnerFrame) -> None:
        raw = inner.encode()
        encrypt = bool(ls.cipher and inner.frame_type in ENCRYPTED_CONTROL_TYPES)
        if encrypt:
            assert ls.cipher is not None
            raw = ls.cipher.encrypt(raw)
        lf = LogiConnFrame(
            local_id=ls.local_id,
            remote_id=ls.remote_id,
            logical_connection_id=ls.logical_conn_id,
            encrypted=encrypt,
            inner_wire=raw,
        )
        self._send_frame(peer, MiConnectFrame(version=0, logical=[lf]))

    def _send_user_payload(self, peer: PeerState, ls: LogicalSession, payload: bytes) -> None:
        assert ls.cipher is not None
        wire = pack_logical_payload(
            ls.user_mesh_type,
            ls.remote_id & 0xFF,
            payload,
            encrypt_fn=ls.cipher.encrypt,
            encrypted=True,
        )
        peer.kcp.send(encode_mesh(ls.user_mesh_type, wire, raw_control=ls.user_mesh_control))

    def _handle_physical(self, peer: PeerState, pf: PhysConnFrame) -> None:
        if pf.frame_type == PHYS_SYNC_REQ and pf.sync_request is not None:
            peer.peer_conn_id = pf.connection_id
            if pf.sync_request.device:
                dev = pf.sync_request.device
                if dev.name:
                    peer.metadata.device_name = dev.name
                if dev.os_version:
                    peer.metadata.os_version = dev.os_version
                if dev.device_type:
                    peer.metadata.device_type = dev.device_type
                if dev.device_id:
                    if len(dev.device_id) == 8 and all(c in b"0123456789abcdefABCDEF" for c in dev.device_id):
                        peer.metadata.device_id_short = dev.device_id.decode("ascii").lower()
                    else:
                        peer.metadata.device_id_short = dev.device_id[:4].hex().lower()
            # Evict stale idle sessions from the same device/IP when it reconnects on a new UDP port.
            for old_addr, old_peer in list(self._peers.items()):
                if old_addr == peer.addr or old_addr[0] != peer.addr[0]:
                    continue
                same_dev = (
                    not peer.metadata.device_id_short
                    or not old_peer.metadata.device_id_short
                    or old_peer.metadata.device_id_short == peer.metadata.device_id_short
                )
                if not same_dev:
                    continue
                if not peer.metadata.market_name and old_peer.metadata.market_name:
                    peer.metadata.market_name = old_peer.metadata.market_name
                if not peer.metadata.model_name and old_peer.metadata.model_name:
                    peer.metadata.model_name = old_peer.metadata.model_name
                if all(ls.dfs_endpoint is None for ls in old_peer.logical.values()):
                    for ls in old_peer.logical.values():
                        if ls.rpc_service:
                            ls.rpc_service.close()
                    old_peer.logical.clear()
                    self._peers.pop(old_addr, None)
            resp = SyncResponse(
                timestamp_ms=int(time.time() * 1000),
                device=self._own_device_info(),
                peer_connection_id=8192,
                status=0,
            )
            self._send_frame(
                peer,
                MiConnectFrame(
                    version=0,
                    physical=PhysConnFrame(
                        connection_id=peer.local_conn_id,
                        frame_type=PHYS_SYNC_RESP,
                        sync_response=resp,
                    ),
                ),
            )
            self._emit("peer_synced", {"ip": peer.addr[0], "osVersion": peer.metadata.os_version})
        elif pf.frame_type == PHYS_KEEPALIVE_REQ and pf.keep_alive_request is not None:
            ka = KeepAlive(
                timestamp_ms=int(time.time() * 1000),
                flag=pf.keep_alive_request.flag,
                peer_timestamp_ms=pf.keep_alive_request.timestamp_ms,
            )
            self._send_frame(
                peer,
                MiConnectFrame(
                    version=0,
                    physical=PhysConnFrame(
                        connection_id=peer.local_conn_id,
                        frame_type=PHYS_KEEPALIVE_RESP,
                        keep_alive_response=ka,
                    ),
                ),
            )
        elif pf.frame_type == PHYS_DISCONNECT_REQ:
            self._send_frame(
                peer,
                MiConnectFrame(
                    version=0,
                    physical=PhysConnFrame(
                        connection_id=peer.local_conn_id,
                        frame_type=PHYS_DISCONNECT_RESP,
                        disconnect_ts=int(time.time() * 1000),
                    ),
                ),
            )
            if self._sock is not None:
                for dg in peer.kcp.flush():
                    try:
                        self._sock.sendto(dg, peer.addr)
                    except OSError:
                        pass
            for ls in peer.logical.values():
                if ls.dfs_endpoint:
                    ls.dfs_endpoint.stop()
                if ls.rpc_service:
                    ls.rpc_service.close()
            peer.logical.clear()
            self._peers.pop(peer.addr, None)
            self._emit("peer_disconnected", {"ip": peer.addr[0]})
        elif pf.frame_type in (PHYS_UPDATE_DEVICE, PHYS_UPDATE_NET):
            return
        else:
            self._emit(
                "phys_unhandled",
                {
                    "ip": peer.addr[0],
                    "frameType": pf.frame_type,
                    "hasSyncReq": pf.sync_request is not None,
                },
            )

    def _get_or_create_logical(self, peer: PeerState, lf: LogiConnFrame) -> LogicalSession:
        for ls in peer.logical.values():
            if ls.remote_id == lf.local_id and ls.local_id == lf.remote_id:
                return ls
        if lf.remote_id in peer.logical:
            return peer.logical[lf.remote_id]
        lid = self._next_logical_id
        self._next_logical_id = 1 if self._next_logical_id >= 254 else self._next_logical_id + 1
        ls = LogicalSession(
            local_id=lid,
            remote_id=lf.local_id,
            logical_conn_id=lf.logical_connection_id,
        )
        peer.logical[lid] = ls
        return ls

    def _start_dfs_endpoint(self, peer: PeerState, ls: LogicalSession, req: PeerPortRequest) -> PeerPortResponse:
        if ls.dfs_endpoint is not None:
            ls.dfs_endpoint.stop()
        if ls.rpc_service is not None:
            ls.rpc_service.close()

        ls.peer_channel_id = req.client_channel_id
        self._next_channel_id += 1
        ls.server_channel_id = self._next_channel_id

        rpc = DfsRpcService(
            server_did_short=self.identity.did_short,
            smb_info_provider=self.storage.samba_info,
            path_info_provider=lambda pid: self.storage.path_info(pid, peer.metadata.market_name),
            exists_provider=self.storage.exists,
            remove_provider=self.storage.remove_metadata,
            checksum_provider=self.storage.file_md5,
            on_event=self._on_event,
            async_remove_dir=self._async_remove_dir,
        )
        ep = DfsDataEndpoint(
            host_ip=self.host_ip,
            peer_ip=peer.addr[0],
            server_channel_id=ls.server_channel_id,
            trans_key=req.trans_key,
            async_packet_handler=rpc.handle_npacket_async,
            on_event=self._on_event,
            on_activity=lambda p=peer: setattr(p, "last_seen", time.time()),
        )
        ep.start()
        ls.rpc_service = rpc
        ls.dfs_endpoint = ep
        return PeerPortResponse(
            client_channel_id=req.client_channel_id,
            server_channel_id=ls.server_channel_id,
            port=ep.port,
            status=0,
            user_security_key=req.user_security_key,
        )

    def _handle_logical(self, peer: PeerState, lf: LogiConnFrame) -> None:
        ls = self._get_or_create_logical(peer, lf)
        inner_wire = lf.inner_wire
        if lf.encrypted:
            if not ls.cipher:
                self._emit("logical_decrypt_error", {"reason": "no_cipher"})
                return
            try:
                inner_wire = ls.cipher.decrypt(inner_wire)
            except AuthError:
                self._emit("logical_decrypt_error", {"reason": "bad_tag"})
                return
        try:
            inner = LogiConnInnerFrame.decode(inner_wire)
        except Exception as exc:
            self._emit("logical_decode_error", {"ip": peer.addr[0], "error": str(exc)})
            return

        if inner.frame_type == LOGI_SYNC_INFO and inner.sync_info_wire:
            try:
                si = SyncInfo.decode(inner.sync_info_wire)
            except Exception as exc:
                self._emit("logical_decode_error", {"ip": peer.addr[0], "error": str(exc)})
                return
            if si.service_name:
                ls.service_name = si.service_name
            self._emit(
                "logical_sync_info",
                {
                    "ip": peer.addr[0],
                    "service": ls.service_name,
                    "trustLevel": si.trust_level,
                    "hasUidFeat": bool(si.uid_feature_wire),
                    "hasCached": bool(si.cached_inner_wire),
                },
            )
            if si.uid_feature_wire and not verify_uid_feature(si.uid_feature_wire, self.user_id):
                self._emit(
                    "account_mismatch_rejected",
                    {"ip": peer.addr[0], "uidFeatLen": len(si.uid_feature_wire)},
                )
                self._send_logical(peer, ls, LogiConnInnerFrame(frame_type=LOGI_DISCONNECT, disconnect_status=1))
                return
            # Always negotiate a fresh 4-step AccountPair handshake on reconnect so
            # cached tickets never stall the phone without a reply frame.
            if si.cached_inner_wire:
                self._emit("cached_key_fallback_fresh", {"service": ls.service_name})
            fresh = SyncInfo(
                trust_level=si.trust_level,
                service_name=ls.service_name,
                uid_feature_wire=build_uid_feature(self.user_id),
            )
            self._send_logical(peer, ls, LogiConnInnerFrame(frame_type=LOGI_SYNC_INFO, sync_info_wire=fresh.encode()))
            return

        if inner.frame_type == LOGI_AUTH_HANDSHAKE and inner.auth_handshake is not None:
            if ls.auth_server is None:
                c3 = self.identity.cert3_der
                if not c3:
                    self._emit("auth_error", {"reason": "missing_local_cert3"})
                    return
                ls.auth_server = AccountPairServer(
                    user_id=self.user_id,
                    cert3_der=c3,
                    private_key=self.identity.private_key,
                    intermediates=self._intermediates(),
                    issue_ticket=False,
                )
            try:
                reply_bytes = ls.auth_server.handle_frame(inner.auth_handshake.data)
            except AuthFallbackNeeded as exc:
                self._emit(
                    "auth_fallback_sent",
                    {
                        "ip": peer.addr[0],
                        "reason": str(exc),
                        "frameLen": len(inner.auth_handshake.data),
                        "shape": describe_protobuf_shape(inner.auth_handshake.data, max_depth=4),
                    },
                )
                ls.auth_server = None
                self._send_logical(
                    peer,
                    ls,
                    LogiConnInnerFrame(
                        frame_type=LOGI_AUTH_HANDSHAKE,
                        auth_handshake=AuthHandshakeFrame(
                            key_index=inner.auth_handshake.key_index,
                            data=encode_auth_error(3, "fallback_pair", family=exc.family or 2),
                        ),
                    ),
                )
                return
            except Exception as exc:
                self._emit(
                    "auth_failed",
                    {
                        "ip": peer.addr[0],
                        "reason": str(exc),
                        "frameLen": len(inner.auth_handshake.data),
                        "shape": describe_protobuf_shape(inner.auth_handshake.data, max_depth=4),
                    },
                )
                return
            self._send_logical(
                peer,
                ls,
                LogiConnInnerFrame(
                    frame_type=LOGI_AUTH_HANDSHAKE,
                    auth_handshake=AuthHandshakeFrame(key_index=inner.auth_handshake.key_index, data=reply_bytes),
                ),
            )
            step_ev = {
                "ip": peer.addr[0],
                "service": ls.service_name,
                "state": ls.auth_server._state,
                "family": ls.auth_server._family,
                "envType": ls.auth_server._env_type,
                "hasEnvType": ls.auth_server._has_env_type,
                "pairField": ls.auth_server._pair_field,
                "suiteId": ls.auth_server._suite_id,
                "kex": ls.auth_server._kex_algo,
                "cipher": ls.auth_server._cipher,
                "kpType": ls.auth_server._kp_type,
                "frameLen": len(inner.auth_handshake.data),
            }
            if ls.auth_server._state == "WAIT_CLIENT_FINISHED":
                step_ev["shape"] = describe_protobuf_shape(inner.auth_handshake.data, max_depth=4)
            self._emit("auth_step", step_ev)
            if ls.auth_server.complete and ls.auth_server.result is not None:
                res = ls.auth_server.result
                ls.cipher = ConnectionCipher(res.session_key)
                ls.authenticated = True
                peer.authenticated = True
                if res.ticket_key:
                    self._key_cache.remember(peer.metadata.device_id_short or res.peer_identity.peer_did, res.ticket_key)
                self._emit("account_pair_complete", {"ip": peer.addr[0], "service": ls.service_name})
            return

        if inner.frame_type == LOGI_REQUEST and inner.request is not None:
            ls.service_name = inner.request.service_name or ls.service_name
            self._emit(
                "logical_request",
                {"ip": peer.addr[0], "service": ls.service_name, "privLen": len(inner.request.private_data)},
            )
            resp_priv = b""
            if ls.service_name in (DFS_LOGICAL_SERVICE, FILE_LOGICAL_SERVICE):
                has_quick = False
                u_app = ""
                u_data_len = 0
                if inner.request.private_data:
                    try:
                        uinfo = UserInfo.decode(inner.request.private_data)
                        has_quick = bool(uinfo.quick_peer_port_wire)
                        u_app = uinfo.app_id
                        u_data_len = len(uinfo.user_data)
                    except Exception as exc:
                        self._emit("dfs_request_error", {"error": str(exc)})
                self._emit(
                    "dfs_user_info_rx",
                    {
                        "ip": peer.addr[0],
                        "service": ls.service_name,
                        "appId": u_app,
                        "userDataLen": u_data_len,
                        "hasQuickPeerPort": has_quick,
                    },
                )
                # Always reply with UserInfo(serviceVersion="1.0") so JsonRpc.ClientTransport
                # completes onChannelConfirmV2 cleanly and sends PROTO_REQUEST_PEER_PORT once.
                resp_priv = encode_rpc_user_info()
            self._send_logical(
                peer,
                ls,
                LogiConnInnerFrame(
                    frame_type=LOGI_RESPONSE,
                    response=LogiResponse(status=0, private_data=resp_priv),
                ),
            )
            return

        if inner.frame_type == LOGI_RESPONSE_ACK:
            self._emit("logical_ready", {"service": ls.service_name})
            return

        if inner.frame_type == LOGI_DISCONNECT:
            if ls.dfs_endpoint:
                ls.dfs_endpoint.stop()
            if ls.rpc_service:
                ls.rpc_service.close()
            peer.logical.pop(ls.local_id, None)

    def _handle_user_payload(
        self, peer: PeerState, data_type: int, wire: bytes, *, raw_control: int = 0
    ) -> None:
        if not wire:
            return
        effective_type = data_type
        dest_id = wire[0]
        ls = peer.logical.get(dest_id)
        if ls is None or ls.cipher is None:
            self._emit(
                "user_payload_error",
                {
                    "ip": peer.addr[0],
                    "reason": "no_session_or_cipher",
                    "destId": dest_id,
                    "rawControl": f"0x{raw_control:02x}",
                    "len": len(wire),
                },
            )
            return
        try:
            _dest, body, _is_enc = unpack_logical_payload(
                effective_type,
                wire,
                expected_destination_id=dest_id,
                decrypt_fn=ls.cipher.decrypt,
            )
        except Exception as exc:
            self._emit(
                "user_payload_error",
                {
                    "ip": peer.addr[0],
                    "service": ls.service_name,
                    "reason": str(exc),
                    "rawControl": f"0x{raw_control:02x}",
                    "len": len(wire),
                },
            )
            return

        ls.user_mesh_control = raw_control if raw_control else None
        ls.user_mesh_type = effective_type
        if not ls.user_payload_traced:
            ls.user_payload_traced = True
            self._emit(
                "mesh_user_payload_rx",
                {
                    "ip": peer.addr[0],
                    "service": ls.service_name,
                    "rawControl": f"0x{raw_control:02x}",
                    "dataType": data_type,
                    "len": len(wire),
                },
            )

        if ls.service_name == NETWORKING_SERVICE_NAME:
            try:
                prefix, pb_body = unwrap_networking_payload(body)
                if len(prefix) == 1 and prefix[0] != 0:
                    self._emit(
                        "networking_non_sync_ignored",
                        {
                            "ip": peer.addr[0],
                            "moduleId": prefix[0],
                            "bodyLen": len(body),
                        },
                    )
                    return
                _kind, meta = parse_networking_envelope(pb_body)
                if meta is not None:
                    if meta.device_name:
                        peer.metadata.device_name = meta.device_name
                    if meta.market_name:
                        peer.metadata.market_name = meta.market_name
                    if meta.model_name:
                        peer.metadata.model_name = meta.model_name
                    if meta.os_version:
                        peer.metadata.os_version = meta.os_version
                    if meta.device_id_short:
                        peer.metadata.device_id_short = meta.device_id_short
                self._emit(
                    "networking_sync_header",
                    {
                        "ip": peer.addr[0],
                        "bodyLen": len(body),
                        "prefixLen": len(prefix),
                        "prefixHex": prefix[:24].hex(),
                        "kind": _kind,
                        "hasMeta": meta is not None,
                        "envShape": describe_protobuf_shape(pb_body, max_depth=3),
                    },
                )
                reply_pb = build_networking_reply(self._own_trusted_info())
                reply_wire = wrap_networking_payload(prefix, reply_pb, orig_body_len=len(body))
                self._send_user_payload(peer, ls, reply_wire)
                reply_ev = {
                    "ip": peer.addr[0],
                    "marketName": peer.metadata.market_name,
                    "model": peer.metadata.model_name,
                    "deviceId": peer.metadata.device_id_short,
                    "replyLen": len(reply_wire),
                }
                if meta is None:
                    reply_ev["shape"] = describe_protobuf_shape(pb_body, max_depth=2)
                self._emit("networking_sync_replied", reply_ev)
            except Exception as exc:
                self._emit(
                    "networking_sync_error",
                    {
                        "ip": peer.addr[0],
                        "error": str(exc),
                        "bodyLen": len(body),
                        "headHex": body[:24].hex(),
                    },
                )
            return

        if ls.service_name in (DFS_LOGICAL_SERVICE, FILE_LOGICAL_SERVICE):
            try:
                cf = decode_channel_frame(body)
                self._emit(
                    "dfs_channel_rx",
                    {
                        "ip": peer.addr[0],
                        "service": ls.service_name,
                        "protoType": cf.protocol_type,
                        "payloadLen": len(cf.payload),
                        "hasMsgId": cf.has_message_id,
                    },
                )
                if cf.protocol_type == PROTO_REQUEST_PEER_PORT:
                    req = PeerPortRequest.decode(cf.payload)
                    resp = self._start_dfs_endpoint(peer, ls, req)
                    out = encode_channel_frame(
                        PROTO_RESPONSE_PEER_PORT,
                        resp.encode(),
                        message_id=cf.message_id if cf.has_message_id else None,
                    )
                    self._send_user_payload(peer, ls, out)
                elif cf.protocol_type == PROTO_EXTERNAL_DATA and ls.rpc_service is not None:
                    _dst, npkt = decode_external_data(cf.payload)
                    peer_addr = peer.addr
                    local_id = ls.local_id

                    def _enqueue_rpc_reply(rep_pkt: bytes) -> None:
                        with self._rpc_out_lock:
                            self._pending_rpc_out.append((peer_addr, local_id, rep_pkt))

                    for rep in ls.rpc_service.handle_npacket_async(npkt, _enqueue_rpc_reply):
                        ext = encode_external_data(ls.peer_channel_id or 1, rep)
                        out = encode_channel_frame(PROTO_EXTERNAL_DATA, ext)
                        self._send_user_payload(peer, ls, out)
            except Exception as exc:
                self._emit("dfs_channel_error", {"error": str(exc)})
            return

        self._emit("user_payload_unhandled_service", {"ip": peer.addr[0], "service": ls.service_name})

    def _process_datagram(self, addr: Tuple[str, int], data: bytes) -> None:
        try:
            with self._lock:
                self._defer_depth += 1
                try:
                    self._process_datagram_locked(addr, data)
                finally:
                    self._defer_depth -= 1
        finally:
            self._flush_deferred_events()

    def _process_datagram_locked(self, addr: Tuple[str, int], data: bytes) -> None:
        peer = self._peers.get(addr)
        now_ts = time.time()
        if peer is None:
            if len(data) >= KCP_HEADER.size:
                init_conv, init_cmd, _ifrg, _iwnd, _its, init_sn, _iuna, init_len = KCP_HEADER.unpack_from(data, 0)
                if len(data) == KCP_HEADER.size and init_cmd == CMD_ACK:
                    return
                if (
                    init_conv == KCP_CONV
                    and init_cmd == CMD_PUSH
                    and KCP_HEADER.size + init_len <= len(data)
                    and init_sn > 0
                ):
                    prev_drop = self._last_drop_log.get(f"stale:{addr[0]}", 0.0)
                    if now_ts - prev_drop >= 10.0:
                        self._last_drop_log[f"stale:{addr[0]}"] = now_ts
                        self._emit("kcp_stale_session_dropped", {"ip": addr[0], "port": addr[1], "sn": init_sn})
                    return
            stale_same_ip = [
                a
                for a, p in self._peers.items()
                if a[0] == addr[0] and not p.authenticated and p.peer_conn_id == 0
            ]
            for old_a in stale_same_ip:
                self._peers.pop(old_a, None)
            peer = PeerState(addr=addr)
            self._peers[addr] = peer
            self._emit("peer_started", {"ip": addr[0], "port": addr[1]})
        peer.last_seen = now_ts
        if not peer.kcp_conv_adopted and len(data) >= KCP_HEADER.size:
            conv, cmd, _frg, _wnd, _ts, sn, _una, length = KCP_HEADER.unpack_from(data, 0)
            if cmd in (CMD_PUSH, CMD_ACK, CMD_WASK, CMD_WINS) and KCP_HEADER.size + length <= len(data):
                peer.kcp_conv_adopted = True
                if conv != peer.kcp.conv:
                    peer.kcp.conv = conv
                    self._emit(
                        "kcp_conv_adopted",
                        {"ip": addr[0], "conv": f"0x{conv:08x}", "cmd": cmd, "sn": sn, "len": length},
                    )
                if cmd == CMD_PUSH and peer.kcp.rcv_nxt == 0 and sn != 0:
                    self._emit(
                        "kcp_nonzero_initial_sn",
                        {"ip": addr[0], "sn": sn, "conv": f"0x{conv:08x}"},
                    )
        if peer.kcp.rcv_nxt == 0 and peer.peer_conn_id == 0 and not peer.authenticated and len(data) >= KCP_HEADER.size:
            s_conv, s_cmd, _s_frg, _s_wnd, _s_ts, s_sn, _s_una, s_len = KCP_HEADER.unpack_from(data, 0)
            if s_conv == peer.kcp.conv and s_cmd == CMD_PUSH and KCP_HEADER.size + s_len <= len(data) and s_sn > 0:
                self._peers.pop(addr, None)
                prev_drop = self._last_drop_log.get(f"stale:{addr[0]}", 0.0)
                if now_ts - prev_drop >= 10.0:
                    self._last_drop_log[f"stale:{addr[0]}"] = now_ts
                    self._emit("kcp_stale_session_dropped", {"ip": addr[0], "port": addr[1], "sn": s_sn})
                return
        ack_before = len(peer.kcp._acklist)
        msgs = peer.kcp.input(data)
        ack_after = len(peer.kcp._acklist)
        do_trace = not peer.authenticated and peer.peer_conn_id == 0 and peer.trace_count < 3
        if do_trace:
            peer.trace_count += 1
            trace_ev: dict = {
                "ip": addr[0],
                "port": addr[1],
                "dgramLen": len(data),
                "ackAdded": ack_after - ack_before,
                "msgCount": len(msgs),
                "rcvNxt": peer.kcp.rcv_nxt,
                "rcvBufLen": len(peer.kcp._rcv_buf),
                "rcvQ": len(peer.kcp._rcv_queue),
            }
            if len(data) >= KCP_HEADER.size:
                t_conv, t_cmd, t_frg, t_wnd, t_ts, t_sn, t_una, t_len = KCP_HEADER.unpack_from(data, 0)
                trace_ev.update(
                    {
                        "conv": f"0x{t_conv:08x}",
                        "cmd": t_cmd,
                        "frg": t_frg,
                        "sn": t_sn,
                        "kcpLen": t_len,
                    }
                )
            else:
                trace_ev["headHex"] = data[:48].hex()
            if msgs:
                trace_ev["msg0Len"] = len(msgs[0])
                trace_ev["msg0Head"] = msgs[0][:80].hex()
            self._emit("kcp_rx_trace", trace_ev)
        is_valid_kcp_ctrl = False
        if len(data) >= KCP_HEADER.size:
            c_conv, c_cmd, _c_frg, _c_wnd, _c_ts, _c_sn, _c_una, c_len = KCP_HEADER.unpack_from(data, 0)
            if (
                c_conv == peer.kcp.conv
                and c_cmd in (CMD_ACK, CMD_WASK, CMD_WINS)
                and KCP_HEADER.size + c_len <= len(data)
            ):
                is_valid_kcp_ctrl = True
        if not msgs and ack_after == ack_before and not is_valid_kcp_ctrl and not peer.authenticated:
            prev_drop = self._last_drop_log.get(addr[0], 0.0)
            if now_ts - prev_drop >= 10.0:
                self._last_drop_log[addr[0]] = now_ts
                self._emit(
                    "udp_datagram_ignored",
                    {
                        "ip": addr[0],
                        "port": addr[1],
                        "len": len(data),
                        "headHex": data[:48].hex(),
                    },
                )
        for msg in msgs:
            try:
                frames = peer.decoder.feed(msg)
            except Exception as exc:
                self._emit("mesh_error", {"error": str(exc)})
                continue
            if not frames and len(peer.decoder._buf) > 0 and peer.trace_count <= 3:
                self._emit(
                    "mesh_buffered",
                    {
                        "ip": addr[0],
                        "bufLen": len(peer.decoder._buf),
                        "bufHead": bytes(peer.decoder._buf[:16]).hex(),
                    },
                )
            for mf in frames:
                if mf.data_type in (DATA_TYPE_PHYSICAL, DATA_TYPE_LOGICAL):
                    try:
                        mc = MiConnectFrame.decode(mf.payload)
                    except Exception as exc:
                        self._emit("netbus_decode_error", {"error": str(exc)})
                        continue
                    if mc.physical is None and not mc.logical:
                        self._emit(
                            "netbus_empty_frame",
                            {
                                "ip": addr[0],
                                "payloadLen": len(mf.payload),
                                "payloadHead": mf.payload[:64].hex(),
                            },
                        )
                    if mc.physical is not None:
                        self._handle_physical(peer, mc.physical)
                    for lf in mc.logical:
                        self._handle_logical(peer, lf)
                elif mf.data_type in (DATA_TYPE_ENCRYPTED_PAYLOAD, DATA_TYPE_FLAGGED_PAYLOAD):
                    self._handle_user_payload(peer, mf.data_type, mf.payload, raw_control=mf.raw_control)
                else:
                    self._emit(
                        "mesh_unhandled_type",
                        {
                            "ip": addr[0],
                            "rawControl": f"0x{mf.raw_control:02x}",
                            "dataType": mf.data_type,
                            "payloadLen": len(mf.payload),
                            "payloadHead": mf.payload[:64].hex(),
                        },
                    )

    def _prune_stale_peers_locked(self, now_wall: float) -> List[str]:
        expired_ips: List[str] = []
        stale: List[Tuple[str, int]] = []
        for a, p in self._peers.items():
            is_auth = p.authenticated or p.peer_conn_id != 0
            if is_auth and self._auth_idle_timeout <= 0:
                continue
            effective_last = p.last_seen
            for ls in p.logical.values():
                if ls.dfs_endpoint is not None and ls.dfs_endpoint.last_activity > effective_last:
                    effective_last = ls.dfs_endpoint.last_activity
            limit = self._auth_idle_timeout if is_auth else self._unauth_idle_timeout
            if now_wall - effective_last > limit:
                stale.append(a)
        for a in stale:
            p = self._peers.pop(a)
            for ls in p.logical.values():
                if ls.dfs_endpoint:
                    ls.dfs_endpoint.stop()
                if ls.rpc_service:
                    ls.rpc_service.close()
            p.logical.clear()
            expired_ips.append(a[0])
        return expired_ips

    def _run(self) -> None:
        assert self._sock is not None
        last_prune = time.time()
        while not self._stop.is_set():
            now_wall = time.time()
            now_ms = int(time.monotonic() * 1000) - self._started_ms
            while True:
                try:
                    data, addr = self._sock.recvfrom(65535)
                except BlockingIOError:
                    break
                except OSError:
                    return
                self._process_datagram(addr, data)

            with self._rpc_out_lock:
                rpc_replies = self._pending_rpc_out[:]
                self._pending_rpc_out.clear()

            expired_ips: List[str] = []
            send_errors: List[dict] = []
            with self._lock:
                for p_addr, lid, rep_pkt in rpc_replies:
                    peer = self._peers.get(p_addr)
                    if peer is not None:
                        ls = peer.logical.get(lid)
                        if ls is not None and ls.cipher is not None:
                            ext = encode_external_data(ls.peer_channel_id or 1, rep_pkt)
                            out = encode_channel_frame(PROTO_EXTERNAL_DATA, ext)
                            self._send_user_payload(peer, ls, out)
                if now_wall - last_prune >= 5.0:
                    last_prune = now_wall
                    expired_ips = self._prune_stale_peers_locked(now_wall)

                for peer in list(self._peers.values()):
                    for dg in peer.kcp.update(now_ms):
                        try:
                            self._sock.sendto(dg, peer.addr)
                        except OSError as exc:
                            send_errors.append({"ip": peer.addr[0], "port": peer.addr[1], "error": str(exc)})
                has_peers = bool(self._peers)

            for ip in expired_ips:
                self._emit("peer_expired", {"ip": ip})
            for err in send_errors:
                self._emit("udp_send_error", err)

            timeout = 0.005 if has_peers else 0.05
            try:
                select.select([self._sock], [], [], timeout)
            except (OSError, ValueError):
                return
