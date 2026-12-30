"""Layer 4b: Mesh framing, Netbus protobuf frames, LogicalPayload, and 00150323 NetworkingSync."""

from __future__ import annotations

import base64
import hashlib
import secrets
import struct
from dataclasses import dataclass, field
from typing import Dict, List, Optional, Tuple

from cryptography.hazmat.primitives import hashes, serialization
from cryptography.hazmat.primitives.asymmetric import ec

from . import protobuf_wire as pb

DATA_TYPE_PHYSICAL = 1
DATA_TYPE_LOGICAL = 2
DATA_TYPE_CONTROL = DATA_TYPE_LOGICAL
DATA_TYPE_ENCRYPTED_PAYLOAD = 4
DATA_TYPE_FLAGGED_PAYLOAD = 5

NETWORKING_SERVICE_NAME = "00150323"
PAYLOAD_MODULE_NETWORKING = 0
NAS_DEVICE_TYPE = 20
SAME_ACCOUNT_TRUST_LEVEL = 0x10

# PhysConnFrame.frame_type
PHYS_SYNC_REQ = 1
PHYS_SYNC_RESP = 2
PHYS_UPDATE_DEVICE = 3
PHYS_KEEPALIVE_REQ = 4
PHYS_KEEPALIVE_RESP = 5
PHYS_DISCONNECT_REQ = 6
PHYS_DISCONNECT_RESP = 7
PHYS_UPDATE_NET = 8

# LogiConnInnerFrame.frame_type
LOGI_REQUEST = 1
LOGI_RESPONSE = 2
LOGI_RESPONSE_ACK = 3
LOGI_DISCONNECT = 4
LOGI_SYNC_INFO = 5
LOGI_AUTH_HANDSHAKE = 6

ENCRYPTED_CONTROL_TYPES = frozenset({LOGI_REQUEST, LOGI_RESPONSE, LOGI_RESPONSE_ACK, 7})


class FramingError(ValueError):
    """Raised when a Mesh, Netbus, or NetworkingSync frame is malformed."""


@dataclass(frozen=True)
class MeshFrame:
    data_type: int
    payload: bytes
    raw_control: int = 0


def encode_mesh(data_type: int, payload: bytes, *, raw_control: Optional[int] = None) -> bytes:
    if raw_control is None:
        if not 0 <= data_type <= 31:
            raise FramingError("mesh data_type must fit in 5 bits")
        control = 1 | (data_type << 3)
    else:
        control = raw_control & 0xFF
    total = len(payload) + 4
    if total > 0xFFFF:
        raise FramingError("mesh frame exceeds uint16 length limit")
    header = bytes((control, 4)) + struct.pack(">H", total)
    return header + payload


class MeshDecoder:
    def __init__(self, max_buffer: int = 262144) -> None:
        self._buf = bytearray()
        self._max_buffer = max_buffer
        self._closed = False

    def feed(self, data: bytes) -> List[MeshFrame]:
        if self._closed:
            raise FramingError("mesh decoder closed after invalid frame")
        if len(self._buf) + len(data) > self._max_buffer:
            self._closed = True
            raise FramingError("mesh receive buffer exceeded")
        self._buf += data
        frames: List[MeshFrame] = []
        while len(self._buf) >= 4:
            control = self._buf[0]
            header_meta = self._buf[1]
            version = control & 0x07
            if version != 1:
                self._closed = True
                raise FramingError(f"unsupported mesh frame version: {version}")
            header_len = header_meta & 0x0F
            if (header_meta & 0xF0) or not 4 <= header_len <= 15:
                self._closed = True
                raise FramingError("invalid mesh header length or flags")
            total = struct.unpack_from(">H", self._buf, 2)[0]
            if total < header_len:
                self._closed = True
                raise FramingError("mesh total length smaller than header")
            if len(self._buf) < total:
                break
            payload = bytes(self._buf[header_len:total])
            del self._buf[:total]
            frames.append(MeshFrame(data_type=control >> 3, payload=payload, raw_control=control))
        return frames


# ---------------------------------------------------------------------------
# LogicalPayload (types 4 and 5)
# ---------------------------------------------------------------------------


def pack_logical_payload(
    data_type: int,
    destination_id: int,
    payload: bytes,
    *,
    encrypt_fn=None,
    encrypted: bool = True,
) -> bytes:
    if not 0 <= destination_id <= 0xFF:
        raise FramingError("destination logical ID must be 0..255")
    if data_type == DATA_TYPE_ENCRYPTED_PAYLOAD:
        if not encrypted or encrypt_fn is None:
            raise FramingError("mesh type 4 requires encrypted payload")
        return bytes((destination_id,)) + encrypt_fn(payload)
    if data_type == DATA_TYPE_FLAGGED_PAYLOAD:
        body = encrypt_fn(payload) if encrypted and encrypt_fn is not None else payload
        return bytes((destination_id, 1 if encrypted else 0)) + body
    raise FramingError(f"unsupported user-payload mesh type: {data_type}")


def unpack_logical_payload(
    data_type: int,
    wire: bytes,
    *,
    expected_destination_id: Optional[int] = None,
    decrypt_fn=None,
    require_encrypted: bool = True,
) -> Tuple[int, bytes, bool]:
    if data_type == DATA_TYPE_ENCRYPTED_PAYLOAD:
        if len(wire) < 2:
            raise FramingError("truncated type 4 payload")
        dest_id = wire[0]
        is_enc = True
        body = wire[1:]
    elif data_type == DATA_TYPE_FLAGGED_PAYLOAD:
        if len(wire) < 3:
            raise FramingError("truncated type 5 payload")
        dest_id = wire[0]
        if wire[1] not in (0, 1):
            raise FramingError("invalid type 5 encryption flag")
        is_enc = bool(wire[1])
        body = wire[2:]
    else:
        raise FramingError(f"unsupported user-payload mesh type: {data_type}")

    if expected_destination_id is not None and dest_id != expected_destination_id:
        raise FramingError("logical payload destination mismatch")
    if require_encrypted and not is_enc:
        raise FramingError("unencrypted logical payload rejected")
    if is_enc:
        if decrypt_fn is None:
            raise FramingError("no cipher available to decrypt payload")
        body = decrypt_fn(body)
    return dest_id, body, is_enc


# ---------------------------------------------------------------------------
# Netbus Protobuf Frames
# ---------------------------------------------------------------------------


@dataclass
class DeviceInfo:
    unknown_1: int = 0
    device_id: bytes = b""
    has_account: bool = False
    account_id: bytes = b""
    device_type: int = NAS_DEVICE_TYPE
    name: str = ""
    unknown_7: int = 0
    os_version: str = "1.0"
    unknown_9: int = 0
    wifi_capabilities_wire: bytes = b""
    lyra_version: str = "1.0"
    detail_state_wire: bytes = b""

    def encode(self) -> bytes:
        return b"".join(
            (
                pb.encode_uint(1, self.unknown_1),
                pb.encode_bytes(2, self.device_id),
                pb.encode_bool(3, self.has_account),
                pb.encode_bytes(4, self.account_id),
                pb.encode_uint(5, self.device_type),
                pb.encode_string(6, self.name),
                pb.encode_int32(7, self.unknown_7),
                pb.encode_string(8, self.os_version),
                pb.encode_uint(9, self.unknown_9),
                pb.encode_bytes(10, self.wifi_capabilities_wire),
                pb.encode_string(11, self.lyra_version),
                pb.encode_bytes(12, self.detail_state_wire),
            )
        )

    @classmethod
    def decode(cls, data: bytes) -> "DeviceInfo":
        m = pb.decode_map(data)
        return cls(
            unknown_1=pb.first_uint(m, 1),
            device_id=pb.first_bytes(m, 2),
            has_account=pb.first_bool(m, 3),
            account_id=pb.first_bytes(m, 4),
            device_type=pb.first_uint(m, 5),
            name=pb.first_string(m, 6),
            unknown_7=pb.first_int32(m, 7),
            os_version=pb.first_string(m, 8),
            unknown_9=pb.first_uint(m, 9),
            wifi_capabilities_wire=pb.first_bytes(m, 10),
            lyra_version=pb.first_string(m, 11),
            detail_state_wire=pb.first_bytes(m, 12),
        )


@dataclass
class SyncRequest:
    timestamp_ms: int = 0
    device: Optional[DeviceInfo] = None
    peer_connection_id: int = 0
    private_data: bytes = b""
    medium_type_group: int = 0
    network_info_wire: List[bytes] = field(default_factory=list)
    ext_options_wire: bytes = b""
    unknown_8_wire: bytes = b""  # HyperOS 4.0 extension field — preserved opaquely

    def encode(self) -> bytes:
        parts = [
            pb.encode_uint(1, self.timestamp_ms),
            pb.encode_message(2, self.device.encode()) if self.device else b"",
            pb.encode_uint(3, self.peer_connection_id),
            pb.encode_bytes(4, self.private_data),
            pb.encode_uint(5, self.medium_type_group),
        ]
        for nw in self.network_info_wire:
            parts.append(pb.encode_bytes(6, nw))
        parts.append(pb.encode_bytes(7, self.ext_options_wire))
        parts.append(pb.encode_bytes(8, self.unknown_8_wire))
        return b"".join(parts)

    @classmethod
    def decode(cls, data: bytes) -> "SyncRequest":
        m = pb.decode_map(data)
        dev_raw = pb.first_bytes(m, 2)
        return cls(
            timestamp_ms=pb.first_uint(m, 1),
            device=DeviceInfo.decode(dev_raw) if dev_raw else None,
            peer_connection_id=pb.first_uint(m, 3),
            private_data=pb.first_bytes(m, 4),
            medium_type_group=pb.first_uint(m, 5),
            network_info_wire=pb.all_bytes(m, 6),
            ext_options_wire=pb.first_bytes(m, 7),
            unknown_8_wire=pb.first_bytes(m, 8),
        )


@dataclass
class SyncResponse:
    timestamp_ms: int = 0
    device: Optional[DeviceInfo] = None
    peer_connection_id: int = 0
    private_data: bytes = b""
    status: int = 0
    network_info_wire: List[bytes] = field(default_factory=list)

    def encode(self) -> bytes:
        parts = [
            pb.encode_uint(1, self.timestamp_ms),
            pb.encode_message(2, self.device.encode()) if self.device else b"",
            pb.encode_uint(3, self.peer_connection_id),
            pb.encode_bytes(4, self.private_data),
            pb.encode_uint(5, self.status),
        ]
        for nw in self.network_info_wire:
            parts.append(pb.encode_bytes(6, nw))
        return b"".join(parts)

    @classmethod
    def decode(cls, data: bytes) -> "SyncResponse":
        m = pb.decode_map(data)
        dev_raw = pb.first_bytes(m, 2)
        return cls(
            timestamp_ms=pb.first_uint(m, 1),
            device=DeviceInfo.decode(dev_raw) if dev_raw else None,
            peer_connection_id=pb.first_uint(m, 3),
            private_data=pb.first_bytes(m, 4),
            status=pb.first_uint(m, 5),
            network_info_wire=pb.all_bytes(m, 6),
        )


@dataclass
class KeepAlive:
    timestamp_ms: int = 0
    flag: int = 0
    peer_timestamp_ms: int = 0
    unknown_4: int = 0

    def encode(self) -> bytes:
        return b"".join(
            (
                pb.encode_uint(1, self.timestamp_ms),
                pb.encode_uint(2, self.flag),
                pb.encode_uint(3, self.peer_timestamp_ms),
                pb.encode_uint(4, self.unknown_4),
            )
        )

    @classmethod
    def decode(cls, data: bytes) -> "KeepAlive":
        m = pb.decode_map(data)
        return cls(
            timestamp_ms=pb.first_uint(m, 1),
            flag=pb.first_uint(m, 2),
            peer_timestamp_ms=pb.first_uint(m, 3),
            unknown_4=pb.first_uint(m, 4),
        )


@dataclass
class PhysConnFrame:
    connection_id: int
    frame_type: int
    sync_request: Optional[SyncRequest] = None
    sync_response: Optional[SyncResponse] = None
    update_device_wire: bytes = b""
    keep_alive_request: Optional[KeepAlive] = None
    keep_alive_response: Optional[KeepAlive] = None
    disconnect_ts: Optional[int] = None
    update_network_wire: bytes = b""

    def encode(self) -> bytes:
        parts = [
            pb.encode_uint(1, self.connection_id),
            pb.encode_int32(2, self.frame_type),
        ]
        if self.sync_request is not None:
            parts.append(pb.encode_message(3, self.sync_request.encode()))
        elif self.sync_response is not None:
            parts.append(pb.encode_message(4, self.sync_response.encode()))
        elif self.update_device_wire:
            parts.append(pb.encode_bytes(5, self.update_device_wire))
        elif self.keep_alive_request is not None:
            parts.append(pb.encode_message(6, self.keep_alive_request.encode()))
        elif self.keep_alive_response is not None:
            parts.append(pb.encode_message(7, self.keep_alive_response.encode()))
        elif self.frame_type == PHYS_DISCONNECT_REQ:
            parts.append(pb.encode_message(8, pb.encode_uint(1, self.disconnect_ts or 0)))
        elif self.frame_type == PHYS_DISCONNECT_RESP:
            parts.append(pb.encode_message(9, pb.encode_uint(1, self.disconnect_ts or 0)))
        elif self.update_network_wire:
            parts.append(pb.encode_bytes(10, self.update_network_wire))
        return b"".join(parts)

    @classmethod
    def decode(cls, data: bytes) -> "PhysConnFrame":
        m = pb.decode_map(data)
        ftype = pb.first_int32(m, 2)
        sr = pb.first_bytes(m, 3)
        sp = pb.first_bytes(m, 4)
        ka_req = pb.first_bytes(m, 6)
        ka_resp = pb.first_bytes(m, 7)
        dc_req = pb.first_bytes(m, 8)
        dc_resp = pb.first_bytes(m, 9)
        dc_ts: Optional[int] = None
        if dc_req:
            dc_ts = pb.first_uint(pb.decode_map(dc_req), 1)
        elif dc_resp:
            dc_ts = pb.first_uint(pb.decode_map(dc_resp), 1)
        return cls(
            connection_id=pb.first_uint(m, 1),
            frame_type=ftype,
            sync_request=SyncRequest.decode(sr) if sr else None,
            sync_response=SyncResponse.decode(sp) if sp else None,
            update_device_wire=pb.first_bytes(m, 5),
            keep_alive_request=KeepAlive.decode(ka_req) if ka_req else None,
            keep_alive_response=KeepAlive.decode(ka_resp) if ka_resp else None,
            disconnect_ts=dc_ts,
            update_network_wire=pb.first_bytes(m, 10),
        )


@dataclass
class LogiRequest:
    peer_confirm: bool = False
    service_name: str = ""
    private_data: bytes = b""
    trust_level: int = 0
    unknown_5: int = 0
    user_medium_type: int = 0
    support_no_security: bool = False
    options_wire: bytes = b""

    def encode(self) -> bytes:
        return b"".join(
            (
                pb.encode_bool(1, self.peer_confirm),
                pb.encode_string(2, self.service_name),
                pb.encode_bytes(3, self.private_data),
                pb.encode_uint(4, self.trust_level),
                pb.encode_uint(5, self.unknown_5),
                pb.encode_uint(6, self.user_medium_type),
                pb.encode_bool(7, self.support_no_security),
                pb.encode_bytes(10, self.options_wire),
            )
        )

    @classmethod
    def decode(cls, data: bytes) -> "LogiRequest":
        m = pb.decode_map(data)
        return cls(
            peer_confirm=pb.first_bool(m, 1),
            service_name=pb.first_string(m, 2),
            private_data=pb.first_bytes(m, 3),
            trust_level=pb.first_uint(m, 4),
            unknown_5=pb.first_uint(m, 5),
            user_medium_type=pb.first_uint(m, 6),
            support_no_security=pb.first_bool(m, 7),
            options_wire=pb.first_bytes(m, 10),
        )


@dataclass
class LogiResponse:
    status: int = 0
    private_data: bytes = b""
    unknown_3: bool = False
    options_wire: bytes = b""

    def encode(self) -> bytes:
        return b"".join(
            (
                pb.encode_uint(1, self.status),
                pb.encode_bytes(2, self.private_data),
                pb.encode_bool(3, self.unknown_3),
                pb.encode_bytes(4, self.options_wire),
            )
        )

    @classmethod
    def decode(cls, data: bytes) -> "LogiResponse":
        m = pb.decode_map(data)
        return cls(
            status=pb.first_uint(m, 1),
            private_data=pb.first_bytes(m, 2),
            unknown_3=pb.first_bool(m, 3),
            options_wire=pb.first_bytes(m, 4),
        )


@dataclass
class LogiResponseAck:
    status: int = 0
    private_data: bytes = b""
    options_wire: bytes = b""

    def encode(self) -> bytes:
        return b"".join(
            (
                pb.encode_uint(1, self.status),
                pb.encode_bytes(2, self.private_data),
                pb.encode_bytes(3, self.options_wire),
            )
        )

    @classmethod
    def decode(cls, data: bytes) -> "LogiResponseAck":
        m = pb.decode_map(data)
        return cls(
            status=pb.first_uint(m, 1),
            private_data=pb.first_bytes(m, 2),
            options_wire=pb.first_bytes(m, 3),
        )


@dataclass
class AuthHandshakeFrame:
    key_index: int = 0
    data: bytes = b""

    def encode(self) -> bytes:
        return pb.encode_uint(1, self.key_index) + pb.encode_bytes(2, self.data)

    @classmethod
    def decode(cls, data: bytes) -> "AuthHandshakeFrame":
        m = pb.decode_map(data)
        return cls(key_index=pb.first_uint(m, 1), data=pb.first_bytes(m, 2))


@dataclass
class LogiConnInnerFrame:
    frame_type: int
    request: Optional[LogiRequest] = None
    response: Optional[LogiResponse] = None
    response_ack: Optional[LogiResponseAck] = None
    disconnect_status: Optional[int] = None
    sync_info_wire: bytes = b""
    auth_handshake: Optional[AuthHandshakeFrame] = None
    upgrade_wire: bytes = b""

    def encode(self) -> bytes:
        parts = [pb.encode_int32(1, self.frame_type)]
        if self.request is not None:
            parts.append(pb.encode_message(2, self.request.encode()))
        elif self.response is not None:
            parts.append(pb.encode_message(3, self.response.encode()))
        elif self.response_ack is not None:
            parts.append(pb.encode_message(4, self.response_ack.encode()))
        elif self.disconnect_status is not None:
            parts.append(pb.encode_message(5, pb.encode_uint(1, self.disconnect_status)))
        elif self.sync_info_wire:
            parts.append(pb.encode_bytes(6, self.sync_info_wire))
        elif self.auth_handshake is not None:
            parts.append(pb.encode_message(7, self.auth_handshake.encode()))
        if self.upgrade_wire:
            parts.append(pb.encode_bytes(8, self.upgrade_wire))
        return b"".join(parts)

    @classmethod
    def decode(cls, data: bytes) -> "LogiConnInnerFrame":
        m = pb.decode_map(data)
        dc = pb.first_bytes(m, 5)
        return cls(
            frame_type=pb.first_int32(m, 1),
            request=LogiRequest.decode(pb.first_bytes(m, 2)) if 2 in m else None,
            response=LogiResponse.decode(pb.first_bytes(m, 3)) if 3 in m else None,
            response_ack=LogiResponseAck.decode(pb.first_bytes(m, 4)) if 4 in m else None,
            disconnect_status=pb.first_uint(pb.decode_map(dc), 1) if dc else None,
            sync_info_wire=pb.first_bytes(m, 6),
            auth_handshake=AuthHandshakeFrame.decode(pb.first_bytes(m, 7)) if 7 in m else None,
            upgrade_wire=pb.first_bytes(m, 8),
        )


@dataclass
class LogiConnFrame:
    local_id: int
    remote_id: int
    logical_connection_id: int
    encrypted: bool
    inner_wire: bytes

    def encode(self) -> bytes:
        return b"".join(
            (
                pb.encode_uint(1, self.local_id),
                pb.encode_uint(2, self.remote_id),
                pb.encode_uint(3, self.logical_connection_id),
                pb.encode_bool(4, self.encrypted),
                pb.encode_bytes(5, self.inner_wire),
            )
        )

    @classmethod
    def decode(cls, data: bytes) -> "LogiConnFrame":
        m = pb.decode_map(data)
        return cls(
            local_id=pb.first_uint(m, 1),
            remote_id=pb.first_uint(m, 2),
            logical_connection_id=pb.first_uint(m, 3),
            encrypted=pb.first_bool(m, 4),
            inner_wire=pb.first_bytes(m, 5),
        )


@dataclass
class MiConnectFrame:
    version: int = 0
    physical: Optional[PhysConnFrame] = None
    logical: List[LogiConnFrame] = field(default_factory=list)

    def encode(self) -> bytes:
        v0_parts = [pb.encode_message(1, lf.encode()) for lf in self.logical]
        if self.physical is not None:
            v0_parts.append(pb.encode_message(2, self.physical.encode()))
        return pb.encode_int32(1, self.version) + pb.encode_message(2, b"".join(v0_parts), omit_empty=True)

    @classmethod
    def decode(cls, data: bytes) -> "MiConnectFrame":
        m = pb.decode_map(data)
        version = pb.first_int32(m, 1)
        if version != 0:
            raise FramingError(f"unsupported MiConnectFrame version: {version}")
        v0_raw = pb.first_bytes(m, 2)
        if not v0_raw:
            return cls(version=version)
        v0 = pb.decode_map(v0_raw)
        logical = [LogiConnFrame.decode(raw) for raw in pb.all_bytes(v0, 1)]
        phys_raw = pb.first_bytes(v0, 2)
        physical = PhysConnFrame.decode(phys_raw) if phys_raw else None
        return cls(version=version, physical=physical, logical=logical)


@dataclass
class SyncInfo:
    timeout_ms: int = 10000
    trust_level: int = SAME_ACCOUNT_TRUST_LEVEL
    device_key_index: int = 0
    service_name: str = ""
    uid_feature_wire: bytes = b""
    encrypted_credential: bytes = b""
    unknown_7: int = 0
    cached_inner_wire: bytes = b""
    capacity_wire: bytes = b""

    def encode(self) -> bytes:
        return b"".join(
            (
                pb.encode_uint(1, self.timeout_ms),
                pb.encode_uint(2, self.trust_level),
                pb.encode_uint(3, self.device_key_index),
                pb.encode_string(4, self.service_name),
                pb.encode_bytes(5, self.uid_feature_wire),
                pb.encode_bytes(6, self.encrypted_credential),
                pb.encode_uint(7, self.unknown_7),
                pb.encode_bytes(8, self.cached_inner_wire),
                pb.encode_bytes(9, self.capacity_wire),
            )
        )

    @classmethod
    def decode(cls, data: bytes) -> "SyncInfo":
        m = pb.decode_map(data)
        return cls(
            timeout_ms=pb.first_uint(m, 1),
            trust_level=pb.first_uint(m, 2),
            device_key_index=pb.first_uint(m, 3),
            service_name=pb.first_string(m, 4),
            uid_feature_wire=pb.first_bytes(m, 5),
            encrypted_credential=pb.first_bytes(m, 6),
            unknown_7=pb.first_uint(m, 7),
            cached_inner_wire=pb.first_bytes(m, 8),
            capacity_wire=pb.first_bytes(m, 9),
        )


# ---------------------------------------------------------------------------
# Networking Sync (00150323) & TrustedDeviceInfo
# ---------------------------------------------------------------------------


def build_account_group_proof(private_key: ec.EllipticCurvePrivateKey, cert3_der: bytes) -> bytes:
    """TrustedGroupInfoFrame: Outer(1=1, 3=Inner(1=3, 4=DeviceCredential(rand32, cert3_der, sig)))."""
    rand32 = secrets.token_bytes(32)
    sig = private_key.sign(rand32, ec.ECDSA(hashes.SHA256()))
    cred = pb.encode_bytes(1, rand32) + pb.encode_bytes(2, cert3_der) + pb.encode_bytes(3, sig)
    inner = pb.encode_uint(1, 3) + pb.encode_bytes(4, cred)
    return pb.encode_uint(1, 1) + pb.encode_bytes(3, inner)


def encode_device_service(name: str, app_name: str, status: int = 1) -> bytes:
    return (
        pb.encode_string(1, name)
        + pb.encode_string(2, app_name)
        + pb.encode_uint(4, status)
    )


def build_trusted_device_info(
    *,
    device_name: str,
    device_digest: bytes,
    account_uid: str,
    kcp_port: int,
    host_ip: str,
    uni_did: str,
    state_version: int = 1,
    model_name: str = "HyperVault",
    os_version: str = "1.0",
    medium_types: int = 8192,
    mtu: int = 1400,
    trusted_group_info: bytes = b"",
    services: Tuple[Tuple[str, str, int], ...] = (
        ("DistributedFile", "com.milink.service", 1),
        ("DistributedFileServer", "com.milink.service", 1),
    ),
) -> bytes:
    acct_prefix_ascii = (
        hashlib.sha256(account_uid.encode("utf-8")).digest()[:2].hex().upper().encode("ascii")
    )
    did_short_ascii = device_digest[:4].hex().upper().encode("ascii")
    did_encoded_ascii = base64.urlsafe_b64encode(device_digest).decode("ascii").rstrip("=").encode("ascii")
    origin_acct_ascii = account_uid.encode("utf-8")
    parts = [
        pb.encode_string(1, device_name),
        pb.encode_uint(2, NAS_DEVICE_TYPE),
        pb.encode_bytes(3, did_encoded_ascii),
        pb.encode_bytes(4, acct_prefix_ascii),
        pb.encode_uint(8, state_version),
    ]
    for sname, app, status in services:
        parts.append(pb.encode_message(14, encode_device_service(sname, app, status)))
    if trusted_group_info:
        parts.append(pb.encode_bytes(15, trusted_group_info))
    parts.extend(
        (
            pb.encode_uint(18, mtu),
            pb.encode_string(20, device_name),
            pb.encode_uint(21, medium_types),
            pb.encode_bytes(23, did_short_ascii),
            pb.encode_string(24, model_name),
            pb.encode_uint(25, kcp_port),
            pb.encode_uint(29, 1),  # lyra_switch
            pb.encode_string(32, uni_did),
            pb.encode_string(34, os_version),
            pb.encode_string(35, host_ip),
            pb.encode_bytes(39, origin_acct_ascii),
            pb.encode_uint(40, 1),  # trusted_types
        )
    )
    return b"".join(parts)


@dataclass
class PeerMetadata:
    device_name: str = ""
    market_name: str = ""
    model_name: str = ""
    os_version: str = ""
    device_id_short: str = ""
    device_type: int = 0


def parse_trusted_device_info(data: bytes) -> PeerMetadata:
    m = pb.decode_map(data)
    short_raw = pb.first_bytes(m, 23)
    full_raw = pb.first_bytes(m, 3)
    if short_raw:
        short_id = short_raw.hex().lower() if len(short_raw) <= 6 else short_raw.decode("utf-8", "ignore").lower()
    elif full_raw:
        short_id = full_raw[:4].hex().lower()
    else:
        short_id = ""
    return PeerMetadata(
        device_name=pb.first_string(m, 1),
        market_name=pb.first_string(m, 20),
        model_name=pb.first_string(m, 24),
        os_version=pb.first_string(m, 34),
        device_id_short=short_id,
        device_type=pb.first_uint(m, 2),
    )


def parse_networking_envelope(data: bytes) -> Tuple[int, Optional[PeerMetadata]]:
    """Parses NetworkingEnvelope (kind=1 sync=5 / reply=6 / change=3)."""
    m = pb.decode_map(data)
    kind = pb.first_uint(m, 1)
    sync_raw = pb.first_bytes(m, 5)
    if sync_raw:
        sm = pb.decode_map(sync_raw)
        dev = pb.first_bytes(sm, 2)
        return kind, (parse_trusted_device_info(dev) if dev else None)
    reply_raw = pb.first_bytes(m, 6)
    if reply_raw:
        rm = pb.decode_map(reply_raw)
        dev = pb.first_bytes(rm, 3)
        return kind, (parse_trusted_device_info(dev) if dev else None)
    # Fallback for one-way change notification carrying device wire at field 3/7
    for fn in (3, 7):
        raw = pb.first_bytes(m, fn)
        if raw:
            try:
                return kind, parse_trusted_device_info(raw)
            except pb.ProtobufError:
                pass
    return kind, None


def build_networking_reply(own_device_info: bytes, *, version: int = 1, status: int = 0) -> bytes:
    reply_body = (
        pb.encode_uint(1, status)
        + pb.encode_uint(2, version)
        + pb.encode_bytes(3, own_device_info)
    )
    return pb.encode_uint(1, 2) + pb.encode_message(6, reply_body)


def build_networking_sync(own_device_info: bytes, *, version: int = 1) -> bytes:
    sync_body = pb.encode_uint(1, version) + pb.encode_bytes(2, own_device_info)
    return pb.encode_uint(1, 1) + pb.encode_message(5, sync_body)


def unwrap_networking_payload(body: bytes) -> Tuple[bytes, bytes]:
    """Locate and strip an optional module header prefix (e.g. 0x00...) before NetworkingEnvelope."""
    if not body:
        raise FramingError("empty networking payload")
    limit = min(33, len(body))
    for offset in range(0, limit):
        try:
            m = pb.decode_map(body[offset:])
        except pb.ProtobufError:
            continue
        if not m:
            continue
        has_kind = 1 in m and m[1][-1].wire_type == pb.WIRE_VARINT and isinstance(m[1][-1].value, int) and m[1][-1].value <= 16
        has_sync = 5 in m and m[5][-1].wire_type == pb.WIRE_BYTES
        has_reply = 6 in m and m[6][-1].wire_type == pb.WIRE_BYTES
        if has_kind or has_sync or has_reply:
            return body[:offset], body[offset:]
    raise FramingError("unable to locate NetworkingEnvelope in payload")


def wrap_networking_payload(prefix: bytes, pb_reply: bytes, *, orig_body_len: int = 0) -> bytes:
    """Re-attach a captured networking module prefix and patch any matching length field."""
    if not prefix:
        return pb_reply
    if len(prefix) == 1:
        return prefix + pb_reply
    out = bytearray(prefix)
    if orig_body_len > 0:
        orig_pb_len = orig_body_len - len(prefix)
        new_total = len(prefix) + len(pb_reply)
        new_pb_len = len(pb_reply)
        patched = False
        for i in range(0, len(out) - 3):
            be = struct.unpack_from(">I", out, i)[0]
            if be == orig_body_len:
                struct.pack_into(">I", out, i, new_total)
                patched = True
                break
            if be == orig_pb_len:
                struct.pack_into(">I", out, i, new_pb_len)
                patched = True
                break
            le = struct.unpack_from("<I", out, i)[0]
            if le == orig_body_len:
                struct.pack_into("<I", out, i, new_total)
                patched = True
                break
            if le == orig_pb_len:
                struct.pack_into("<I", out, i, new_pb_len)
                patched = True
                break
        if not patched:
            for i in range(0, len(out) - 1):
                be = struct.unpack_from(">H", out, i)[0]
                if be == orig_body_len:
                    struct.pack_into(">H", out, i, new_total)
                    break
                if be == orig_pb_len:
                    struct.pack_into(">H", out, i, new_pb_len)
                    break
                le = struct.unpack_from("<H", out, i)[0]
                if le == orig_body_len:
                    struct.pack_into("<H", out, i, new_total)
                    break
                if le == orig_pb_len:
                    struct.pack_into("<H", out, i, new_pb_len)
                    break
    return bytes(out) + pb_reply
