"""Layer 6a: DFS Channel control frames, PeerPort protobufs, DataSocketServer, and UDP endpoint."""

from __future__ import annotations

import json
import secrets
import select
import socket
import struct
import threading
import time
from dataclasses import dataclass
from typing import Callable, List, Optional, Tuple

from cryptography.hazmat.primitives.ciphers.aead import AESGCM

from . import protobuf_wire as pb
from .kcp import KCP_CONV, KcpSession

DFS_PACKAGE = "com.milink.service"
DFS_SERVICE = "DistributedFile"
DFS_LOGICAL_SERVICE = f"{DFS_PACKAGE}:{DFS_SERVICE}"
FILE_LOGICAL_SERVICE = f"{DFS_PACKAGE}:DistributedFileServer"

PROTO_NONE = 0
PROTO_EXTERNAL_DATA = 1
PROTO_REQUEST_PEER_PORT = 2
PROTO_RESPONSE_PEER_PORT = 3
PROTO_CREATE_PROXY = 5
PROTO_RESPONSE_PROXY = 6
PROTO_RELEASE_PROXY = 7

TLV_HEADER = struct.Struct(">HHI")
ENCRYPTED_HEADER = b"\x81\x04"
MAX_PACKET_BYTES = 65535
MAX_MTU = 0xFF00


class DfsTransportError(ValueError):
    """Raised on malformed ChannelFrame, PeerPort protobuf, or DataSocket TLV."""


# ---------------------------------------------------------------------------
# Channel Control Frame (16 bytes)
# ---------------------------------------------------------------------------


@dataclass(frozen=True)
class ChannelFrame:
    protocol_type: int
    payload: bytes
    message_id: int = 0
    has_message_id: bool = False


def encode_channel_frame(protocol_type: int, payload: bytes, message_id: Optional[int] = None) -> bytes:
    if not 0 <= protocol_type <= 7:
        raise DfsTransportError("unsupported channel protocol type")
    total = len(payload) + 16
    if total > 0xFFFF:
        raise DfsTransportError("channel frame exceeds uint16 length")
    header = bytearray(16)
    header[0:4] = bytes((0x10, 0x00, protocol_type, 0x10))
    struct.pack_into(">H", header, 4, total)
    if message_id is not None:
        if not 0 <= message_id <= 0xFFFF:
            raise DfsTransportError("channel message_id must be uint16")
        header[6] = 0x12
        struct.pack_into(">H", header, 7, message_id)
    return bytes(header) + payload


def decode_channel_frame(data: bytes) -> ChannelFrame:
    if len(data) < 16:
        raise DfsTransportError("truncated channel frame header")
    if data[0:2] != b"\x10\x00" or data[3] != 16:
        raise DfsTransportError("unsupported channel header version or size")
    ptype = data[2]
    if not 0 <= ptype <= 7:
        raise DfsTransportError("unsupported channel protocol type")
    total = struct.unpack_from(">H", data, 4)[0]
    if total != len(data):
        raise DfsTransportError("channel frame length mismatch")
    flag = data[6]
    if flag not in (0x00, 0x12) or any(data[9:16]):
        raise DfsTransportError("unsupported channel header flags")
    has_mid = flag == 0x12
    mid = struct.unpack_from(">H", data, 7)[0] if has_mid else 0
    if not has_mid and mid != 0:
        raise DfsTransportError("unexpected message_id bytes")
    return ChannelFrame(protocol_type=ptype, payload=data[16:], message_id=mid, has_message_id=has_mid)


def encode_external_data(dest_channel_id: int, packet_wire: bytes) -> bytes:
    if not 0 < dest_channel_id <= 0x7FFFFFFF:
        raise DfsTransportError("invalid destination channel id")
    if not packet_wire:
        raise DfsTransportError("empty external_data packet")
    return struct.pack(">I", dest_channel_id) + packet_wire


def decode_external_data(payload: bytes) -> Tuple[int, bytes]:
    if len(payload) < 5:
        raise DfsTransportError("truncated external_data")
    dest_id = struct.unpack_from(">I", payload, 0)[0]
    return dest_id, payload[4:]


# ---------------------------------------------------------------------------
# Channel Protobufs
# ---------------------------------------------------------------------------


@dataclass
class PeerPortRequest:
    client_channel_id: int
    unknown_2: int = 0
    connection_id: int = 0
    trans_key: bytes = b""
    user_security_key: bytes = b""

    def encode(self) -> bytes:
        return b"".join(
            (
                pb.encode_int32(1, self.client_channel_id),
                pb.encode_int32(2, self.unknown_2),
                pb.encode_int32(3, self.connection_id),
                pb.encode_bytes(4, self.trans_key),
                pb.encode_bytes(5, self.user_security_key),
            )
        )

    @classmethod
    def decode(cls, data: bytes) -> "PeerPortRequest":
        m = pb.decode_map(data, max_bytes=65519)
        return cls(
            client_channel_id=pb.first_int32(m, 1),
            unknown_2=pb.first_int32(m, 2),
            connection_id=pb.first_int32(m, 3),
            trans_key=pb.first_bytes(m, 4),
            user_security_key=pb.first_bytes(m, 5),
        )


@dataclass
class PeerPortResponse:
    client_channel_id: int
    server_channel_id: int
    port: int
    unknown_4: int = 0
    unknown_5: int = 0
    status: int = 0
    user_security_key: bytes = b""

    def encode(self) -> bytes:
        return b"".join(
            (
                pb.encode_int32(1, self.client_channel_id),
                pb.encode_int32(2, self.server_channel_id),
                pb.encode_int32(3, self.port),
                pb.encode_int32(4, self.unknown_4),
                pb.encode_int32(5, self.unknown_5),
                pb.encode_int32(6, self.status),
                pb.encode_bytes(7, self.user_security_key),
            )
        )

    @classmethod
    def decode(cls, data: bytes) -> "PeerPortResponse":
        m = pb.decode_map(data, max_bytes=65519)
        return cls(
            client_channel_id=pb.first_int32(m, 1),
            server_channel_id=pb.first_int32(m, 2),
            port=pb.first_int32(m, 3),
            unknown_4=pb.first_int32(m, 4),
            unknown_5=pb.first_int32(m, 5),
            status=pb.first_int32(m, 6),
            user_security_key=pb.first_bytes(m, 7),
        )


@dataclass
class UserInfo:
    unknown_1: int = 0
    app_id: str = ""
    signature: str = ""
    user_data: str = ""
    system_data: bytes = b""
    unknown_6: int = 0
    quick_peer_port_wire: bytes = b""
    quick_proxy_wire: bytes = b""

    def encode(self) -> bytes:
        return b"".join(
            (
                pb.encode_uint(1, self.unknown_1),
                pb.encode_string(2, self.app_id),
                pb.encode_string(3, self.signature),
                pb.encode_string(4, self.user_data),
                pb.encode_bytes(5, self.system_data),
                pb.encode_uint(6, self.unknown_6),
                pb.encode_bytes(10, self.quick_peer_port_wire),
                pb.encode_bytes(11, self.quick_proxy_wire),
            )
        )

    @classmethod
    def decode(cls, data: bytes) -> "UserInfo":
        m = pb.decode_map(data, max_bytes=65519)
        return cls(
            unknown_1=pb.first_uint(m, 1),
            app_id=pb.first_string(m, 2),
            signature=pb.first_string(m, 3),
            user_data=pb.first_string(m, 4),
            system_data=pb.first_bytes(m, 5),
            unknown_6=pb.first_uint(m, 6),
            quick_peer_port_wire=pb.first_bytes(m, 10),
            quick_proxy_wire=pb.first_bytes(m, 11),
        )


def encode_rpc_user_info(service_version: str = "1.0", user_data: Optional[str] = None) -> bytes:
    meta = {"serviceVersion": service_version}
    if user_data is not None:
        meta["userData"] = user_data
    return UserInfo(
        app_id=DFS_PACKAGE,
        user_data=json.dumps(meta, separators=(",", ":")),
    ).encode()


# ---------------------------------------------------------------------------
# TLV Helpers & DataSocketServer
# ---------------------------------------------------------------------------


def encode_tlv(node_type: int, tag: int, payload: bytes) -> bytes:
    return TLV_HEADER.pack(node_type, tag, len(payload)) + payload


def read_tlv(data: bytes, offset: int = 0) -> Tuple[int, int, bytes, int]:
    if len(data) - offset < TLV_HEADER.size:
        raise DfsTransportError("truncated_tlv_header")
    node_type, tag, size = TLV_HEADER.unpack_from(data, offset)
    start = offset + TLV_HEADER.size
    end = start + size
    if end > len(data):
        raise DfsTransportError("truncated_tlv_payload")
    return node_type, tag, data[start:end], end


def _encode_negotiation(kind: int, values: Tuple[int, ...]) -> bytes:
    children = b"".join(encode_tlv(3, tag, struct.pack(">I", v)) for tag, v in enumerate(values))
    group = encode_tlv(0x100, kind, children)
    return encode_tlv(0x101, 0xFFFF, struct.pack(">H", kind) + group)


def encode_client_info(server_channel_id: int, *, version: int = 1, mtu: int = MAX_MTU) -> bytes:
    if not 0 < server_channel_id <= 0x7FFFFFFF:
        raise DfsTransportError("invalid_channel_id")
    if version != 1:
        raise DfsTransportError("unsupported_negotiation_version")
    return _encode_negotiation(0, (server_channel_id, version, mtu))


def encode_server_info(server_channel_id: int, *, mtu: int = 0) -> bytes:
    if not 0 < server_channel_id <= 0x7FFFFFFF:
        raise DfsTransportError("invalid_channel_id")
    if not 0 <= mtu <= MAX_MTU:
        raise DfsTransportError("invalid_mtu")
    # HyperOS 4.0 negotiation uses outer kind=0 and group (0x100, 0) for both
    # CLIENT_INFO (3 fields) and SERVER_INFO (2 fields), avoiding collision with
    # NPacket data frames (outer kind=1).
    return _encode_negotiation(0, (server_channel_id, mtu))


@dataclass(frozen=True)
class Negotiation:
    kind: int
    channel_id: int
    mtu: int
    version: Optional[int] = None


def decode_negotiation(data: bytes) -> Negotiation:
    node_type, tag, body, end = read_tlv(data)
    if (node_type, tag) != (0x101, 0xFFFF) or end != len(data) or len(body) < 2:
        raise DfsTransportError("invalid_negotiation_root")
    kind = struct.unpack_from(">H", body, 0)[0]
    if kind != 0:
        raise DfsTransportError("unsupported_negotiation_kind")
    gtype, gtag, children, gend = read_tlv(body, 2)
    if (gtype, gtag) != (0x100, 0) or gend != len(body):
        raise DfsTransportError("invalid_negotiation_group")
    values = {}
    off = 0
    while off < len(children):
        ctype, ctag, val, off = read_tlv(children, off)
        if ctype != 3 or len(val) != 4 or ctag in values:
            raise DfsTransportError("invalid_negotiation_field")
        values[ctag] = struct.unpack(">I", val)[0]
    if set(values) == {0, 1, 2}:
        if values[1] != 1:
            raise DfsTransportError("unsupported_negotiation_version")
        return Negotiation(kind=0, channel_id=values[0], mtu=values[2], version=values[1])
    if set(values) == {0, 1}:
        return Negotiation(kind=1, channel_id=values[0], mtu=values[1])
    raise DfsTransportError("missing_negotiation_field")


def encrypt_data_packet(trans_key: bytes, plaintext: bytes, *, nonce: Optional[bytes] = None) -> bytes:
    if len(trans_key) != 32:
        raise DfsTransportError("trans_key_must_be_32_bytes")
    if len(plaintext) > MAX_PACKET_BYTES - 32:
        raise DfsTransportError("data_packet_too_large")
    iv = nonce if nonce is not None else secrets.token_bytes(12)
    if len(iv) != 12:
        raise DfsTransportError("nonce_must_be_12_bytes")
    ct = AESGCM(trans_key).encrypt(iv, plaintext, None)
    total = 4 + 12 + len(ct)
    return ENCRYPTED_HEADER + struct.pack(">H", total) + iv + ct


def decrypt_data_packet(trans_key: bytes, wire: bytes) -> bytes:
    if len(trans_key) != 32:
        raise DfsTransportError("trans_key_must_be_32_bytes")
    if len(wire) < 32 or wire[:2] != ENCRYPTED_HEADER:
        raise DfsTransportError("invalid_encrypted_packet_header")
    total = struct.unpack_from(">H", wire, 2)[0]
    if total != len(wire):
        raise DfsTransportError("invalid_encrypted_packet_length")
    try:
        return AESGCM(trans_key).decrypt(wire[4:16], wire[16:], None)
    except Exception as exc:
        raise DfsTransportError("data_packet_authentication_failed") from exc


class DataSocketServer:
    """State machine for the dynamic UDP DataSocket stream carried over KCP."""

    def __init__(self, server_channel_id: int, trans_key: bytes, *, mtu: int = 0) -> None:
        if not 0 < server_channel_id <= 0x7FFFFFFF:
            raise DfsTransportError("invalid_channel_id")
        if len(trans_key) != 32:
            raise DfsTransportError("trans_key_must_be_32_bytes")
        self.server_channel_id = server_channel_id
        self._trans_key = trans_key
        self.mtu = mtu
        self.state = "WAIT_CLIENT_INFO"
        self._buf = bytearray()

    def feed(self, data: bytes) -> Tuple[List[bytes], List[bytes]]:
        """Returns (outbound_control_or_reply_bytes, inbound_decrypted_npackets)."""
        if self.state == "FAILED":
            raise DfsTransportError("data_socket_failed")
        if len(self._buf) + len(data) > MAX_PACKET_BYTES * 4:
            self.state = "FAILED"
            raise DfsTransportError("data_socket_buffer_limit")
        self._buf += data
        outbound: List[bytes] = []
        packets: List[bytes] = []

        while self._buf:
            if self.state == "WAIT_CLIENT_INFO":
                if len(self._buf) < TLV_HEADER.size:
                    break
                node_type, tag, size = TLV_HEADER.unpack_from(self._buf, 0)
                if (node_type, tag) != (0x101, 0xFFFF) or size > MAX_PACKET_BYTES - 8:
                    self.state = "FAILED"
                    raise DfsTransportError("invalid_bootstrap_header")
                total = TLV_HEADER.size + size
                if len(self._buf) < total:
                    break
                frame = bytes(self._buf[:total])
                del self._buf[:total]
                neg = decode_negotiation(frame)
                if neg.kind != 0 or neg.channel_id != self.server_channel_id:
                    self.state = "FAILED"
                    raise DfsTransportError("unexpected_client_channel")
                outbound.append(encode_server_info(self.server_channel_id, mtu=self.mtu))
                self.state = "ESTABLISHED"
            else:
                if len(self._buf) < 4:
                    break
                if self._buf[:2] != ENCRYPTED_HEADER:
                    self.state = "FAILED"
                    raise DfsTransportError("expected_encrypted_data_packet")
                total = struct.unpack_from(">H", self._buf, 2)[0]
                if total < 32 or total > MAX_PACKET_BYTES:
                    self.state = "FAILED"
                    raise DfsTransportError("invalid_encrypted_packet_length")
                if len(self._buf) < total:
                    break
                wire = bytes(self._buf[:total])
                del self._buf[:total]
                packets.append(decrypt_data_packet(self._trans_key, wire))

        return outbound, packets

    def seal(self, npacket: bytes) -> bytes:
        if self.state != "ESTABLISHED":
            raise DfsTransportError("data_socket_not_established")
        return encrypt_data_packet(self._trans_key, npacket)


class DfsDataEndpoint:
    """Ephemeral UDP listener running KCP + DataSocketServer for a single DFS channel."""

    def __init__(
        self,
        *,
        host_ip: str,
        peer_ip: str,
        server_channel_id: int,
        trans_key: bytes,
        packet_handler: Optional[Callable[[bytes], List[bytes]]] = None,
        async_packet_handler: Optional[Callable[[bytes, Callable[[bytes], None]], List[bytes]]] = None,
        on_event: Optional[Callable[[str, dict], None]] = None,
        on_activity: Optional[Callable[[], None]] = None,
        conv: int = KCP_CONV,
    ) -> None:
        self._peer_ip = peer_ip
        self._packet_handler = packet_handler
        self._async_packet_handler = async_packet_handler
        self._on_event = on_event
        self._on_activity = on_activity
        self.last_activity: float = time.time()
        self._socket = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
        self._socket.bind(("0.0.0.0", 0))
        self._socket.setblocking(False)
        self.port: int = self._socket.getsockname()[1]

        self._kcp = KcpSession(conv=conv)
        self._data_sock = DataSocketServer(server_channel_id, trans_key)
        self._peer_addr: Optional[Tuple[str, int]] = None
        self._stop = threading.Event()
        self._thread: Optional[threading.Thread] = None
        self._pending_lock = threading.Lock()
        self._pending_out: List[bytes] = []

    def queue_packet(self, npacket: bytes) -> None:
        with self._pending_lock:
            self._pending_out.append(npacket)

    def start(self) -> None:
        self._stop.clear()
        self._thread = threading.Thread(target=self._run, name=f"hv-dfs-{self.port}", daemon=True)
        self._thread.start()
        if self._on_event:
            self._on_event("dfs_data_endpoint_ready", {"port": self.port})

    def stop(self) -> None:
        self._stop.set()
        if self._thread:
            self._thread.join(timeout=2.0)
            self._thread = None
        try:
            self._socket.close()
        except OSError:
            pass

    def _run(self) -> None:
        started_ms = int(time.monotonic() * 1000)
        while not self._stop.is_set():
            now_ms = int(time.monotonic() * 1000) - started_ms
            while True:
                try:
                    data, addr = self._socket.recvfrom(65535)
                except BlockingIOError:
                    break
                except OSError:
                    return
                if self._peer_ip and addr[0] != self._peer_ip:
                    continue
                self.last_activity = time.time()
                if self._on_activity is not None:
                    try:
                        self._on_activity()
                    except Exception:
                        pass
                if self._peer_addr is None:
                    self._peer_addr = addr
                msgs = self._kcp.input(data)
                for msg in msgs:
                    prev_state = self._data_sock.state
                    try:
                        ctrl_out, npackets = self._data_sock.feed(msg)
                    except DfsTransportError as exc:
                        if self._on_event:
                            self._on_event(
                                "dfs_data_error",
                                {
                                    "port": self.port,
                                    "state": prev_state,
                                    "msgLen": len(msg),
                                    "msgHead": msg[:24].hex(),
                                    "error": str(exc),
                                },
                            )
                        return
                    if prev_state == "WAIT_CLIENT_INFO" and self._on_event:
                        self._on_event(
                            "dfs_data_neg_rx",
                            {
                                "port": self.port,
                                "state": self._data_sock.state,
                                "msgLen": len(msg),
                                "msgHead": msg[:32].hex(),
                                "outLen": len(ctrl_out[0]) if ctrl_out else 0,
                                "outHead": ctrl_out[0][:32].hex() if ctrl_out else "",
                            },
                        )
                    for raw in ctrl_out:
                        self._kcp.send(raw)
                    for npkt in npackets:
                        try:
                            if self._async_packet_handler is not None:
                                replies = self._async_packet_handler(npkt, self.queue_packet)
                            elif self._packet_handler is not None:
                                replies = self._packet_handler(npkt)
                            else:
                                replies = []
                        except Exception as exc:
                            if self._on_event:
                                self._on_event("dfs_data_error", {"port": self.port, "error": str(exc)})
                            replies = []
                        if self._on_event:
                            self._on_event(
                                "dfs_data_npacket_rx",
                                {"port": self.port, "len": len(npkt), "replyCount": len(replies)},
                            )
                        for rep in replies:
                            self._kcp.send(self._data_sock.seal(rep))

            if self._data_sock.state == "ESTABLISHED":
                with self._pending_lock:
                    queued = self._pending_out[:]
                    self._pending_out.clear()
                for npkt in queued:
                    self._kcp.send(self._data_sock.seal(npkt))

            out_dgrams = self._kcp.update(now_ms)
            if self._peer_addr is not None:
                for dg in out_dgrams:
                    try:
                        self._socket.sendto(dg, self._peer_addr)
                    except OSError:
                        pass
            try:
                select.select([self._socket], [], [], 0.005)
            except (OSError, ValueError):
                return
