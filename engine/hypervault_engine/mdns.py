"""Layer 3: _lyra-mdns._udp.local. DNS wire encoding, binary AppData TLV, and advertiser."""

from __future__ import annotations

import base64
import hashlib
import ipaddress
import socket
import struct
import threading
import time
from dataclasses import dataclass
from typing import Callable, Iterable, List, Optional, Sequence, Tuple

SERVICE_TYPE = "_lyra-mdns._udp.local."
MDNS_MULTICAST_ADDR = "224.0.0.251"
MDNS_PORT = 5353
DEFAULT_TTL = 120
DEFAULT_MEDIUM_TYPE = 8192  # 0x2000 Ethernet/LAN
NAS_DEVICE_TYPE = 20
NETWORKING_BITMAP = 0x20
NETWORKING_TYPE_TAG = 0x23
MAX_DIRECTED_TARGETS = 32
MAX_TXT_STRING_LEN = 255

_MAIN_LAN_LINK_TYPES = frozenset(
    {0x40, 0x80, 0x100, 0x200, 0x2000, 0x4000, 0x8000, 0x100000}
)
_CONN_MEDIUM_MAP = (
    (0x02, 0x01),
    (0x20, 0x02),
    (0x80, 0x04),
    (0x01, 0x08),
    (0x1000, 0x10),
    (0x40000, 0x20),
)

TYPE_A = 1
TYPE_PTR = 12
TYPE_TXT = 16
TYPE_SRV = 33
TYPE_ANY = 255
CLASS_IN = 0x0001
CLASS_IN_FLUSH = 0x8001


class MdnsError(ValueError):
    """Raised on invalid mDNS packet or AppData TLV input."""


@dataclass(frozen=True)
class DnsQuestion:
    name: str
    qtype: int
    qclass: int


@dataclass(frozen=True)
class TlvRecord:
    tag: int
    value: bytes


@dataclass(frozen=True)
class ParsedAppData:
    flags: int
    device_type: int
    short_id: bytes
    account_digest_prefix: Optional[bytes]
    tlvs: List[TlvRecord]

    @property
    def kcp_port(self) -> Optional[int]:
        for t in self.tlvs:
            if t.tag == 0x0A and len(t.value) == 3 and t.value[0] == 0x01:
                return struct.unpack(">H", t.value[1:3])[0]
        return None

    @property
    def display_name(self) -> Optional[str]:
        for t in self.tlvs:
            if t.tag == 0x02:
                return t.value.decode("utf-8", errors="replace")
        return None

    @property
    def state_version(self) -> Optional[int]:
        for t in self.tlvs:
            if t.tag == NETWORKING_TYPE_TAG and len(t.value) == 2:
                return struct.unpack("<H", t.value)[0]
        return None


def normalize_connection_medium(link_medium: int) -> int:
    effective = 0x80 if link_medium in _MAIN_LAN_LINK_TYPES else link_medium
    out = 0
    for src_bit, dst_bit in _CONN_MEDIUM_MAP:
        if effective & src_bit:
            out |= dst_bit
    return out or 0x04


def instance_name(device_digest: bytes) -> str:
    return f"{device_digest[:4].hex().upper()}.{SERVICE_TYPE}"


def host_name(device_digest: bytes) -> str:
    return f"{device_digest[:4].hex().upper()}.local."


def encode_tlv(tag: int, value: bytes) -> bytes:
    if not 0 <= tag <= 0xFF:
        raise MdnsError("TLV tag out of range")
    if len(value) > 0xFF:
        raise MdnsError("TLV value exceeds 255 bytes")
    return bytes((tag, len(value))) + value


def build_app_data(
    device_digest: bytes,
    *,
    kcp_port: int,
    display_name: str = "HyperVault NAS",
    account_uid: Optional[str] = None,
    device_type: int = NAS_DEVICE_TYPE,
    state_version: int = 1,
    link_medium: int = DEFAULT_MEDIUM_TYPE,
    advertisement_index: int = 0,
    capability_flags: int = 0,
) -> bytes:
    if len(device_digest) < 4:
        raise MdnsError("device_digest must contain at least 4 bytes")
    if not 1 <= kcp_port <= 65535:
        raise MdnsError("kcp_port must be 1..65535")

    if account_uid:
        flags = 0x0041
        acct_prefix = hashlib.sha256(account_uid.encode("utf-8")).digest()[:2]
    else:
        flags = 0x0040
        acct_prefix = b""

    out = bytearray()
    out += struct.pack(">HB", flags, device_type)
    out += device_digest[:4]
    out += acct_prefix

    conn_medium = normalize_connection_medium(link_medium)
    out += encode_tlv(0x00, bytes((0x01, conn_medium)))
    out += encode_tlv(0x0A, b"\x01" + struct.pack(">H", kcp_port))
    out += encode_tlv(0x01, bytes((NETWORKING_BITMAP,)))
    out += encode_tlv(NETWORKING_TYPE_TAG, b"")
    out += encode_tlv(NETWORKING_TYPE_TAG, struct.pack("<H", state_version & 0xFFFF))

    name_bytes = display_name.encode("utf-8")[:63]
    if name_bytes:
        out += encode_tlv(0x02, name_bytes)

    encoded = bytes(out)
    b64_len = len(base64.b64encode(encoded)) + len(b"AppData=")
    if b64_len > MAX_TXT_STRING_LEN:
        # Trim display name so AppData=<base64> stays inside one DNS TXT string.
        overflow = ((b64_len - MAX_TXT_STRING_LEN) * 3) // 4 + 4
        trimmed_name = display_name.encode("utf-8")[: max(0, len(name_bytes) - overflow)]
        # Avoid slicing mid UTF-8 sequence
        trimmed_name = trimmed_name.decode("utf-8", errors="ignore").encode("utf-8")
        out = out[: len(out) - (2 + len(name_bytes))]
        if trimmed_name:
            out += encode_tlv(0x02, trimmed_name)
        encoded = bytes(out)
    return encoded


def parse_app_data(raw: bytes) -> ParsedAppData:
    if len(raw) < 7:
        raise MdnsError("AppData too short")
    flags, device_type = struct.unpack_from(">HB", raw, 0)
    short_id = raw[3:7]
    offset = 7
    acct_prefix: Optional[bytes] = None
    if flags & 0x0001:
        if len(raw) < 9:
            raise MdnsError("AppData truncated before account digest")
        acct_prefix = raw[7:9]
        offset = 9

    tlvs: List[TlvRecord] = []
    while offset < len(raw):
        if offset + 2 > len(raw):
            raise MdnsError("truncated TLV header")
        tag = raw[offset]
        length = raw[offset + 1]
        offset += 2
        if offset + length > len(raw):
            raise MdnsError("truncated TLV value")
        if tag == 0 and length == 0:
            break
        tlvs.append(TlvRecord(tag=tag, value=raw[offset : offset + length]))
        offset += length

    return ParsedAppData(
        flags=flags,
        device_type=device_type,
        short_id=short_id,
        account_digest_prefix=acct_prefix,
        tlvs=tlvs,
    )


def encode_dns_name(name: str) -> bytes:
    cleaned = name.strip(".")
    if not cleaned:
        return b"\x00"
    out = bytearray()
    for label in cleaned.split("."):
        enc = label.encode("utf-8")
        if not 1 <= len(enc) <= 63:
            raise MdnsError(f"invalid DNS label length: {label}")
        out.append(len(enc))
        out += enc
    out.append(0)
    if len(out) > 255:
        raise MdnsError("DNS name exceeds 255 bytes")
    return bytes(out)


def decode_dns_name(data: bytes, offset: int) -> Tuple[str, int]:
    labels: List[str] = []
    cursor = offset
    jumped = False
    next_offset = offset
    seen_jumps = 0
    while True:
        if cursor >= len(data):
            raise MdnsError("truncated DNS name")
        length = data[cursor]
        if length == 0:
            if not jumped:
                next_offset = cursor + 1
            break
        if (length & 0xC0) == 0xC0:
            if cursor + 1 >= len(data):
                raise MdnsError("truncated DNS compression pointer")
            seen_jumps += 1
            if seen_jumps > 8:
                raise MdnsError("DNS compression pointer loop")
            ptr = ((length & 0x3F) << 8) | data[cursor + 1]
            if ptr >= len(data):
                raise MdnsError("DNS compression pointer out of bounds")
            if not jumped:
                next_offset = cursor + 2
                jumped = True
            cursor = ptr
            continue
        if length & 0xC0:
            raise MdnsError("unsupported DNS label type")
        cursor += 1
        if cursor + length > len(data):
            raise MdnsError("truncated DNS label")
        labels.append(data[cursor : cursor + length].decode("utf-8", errors="replace"))
        cursor += length
    return ".".join(labels) + ".", next_offset


def parse_questions(packet: bytes) -> List[DnsQuestion]:
    if len(packet) < 12 or len(packet) > 9000:
        return []
    _txid, flags, qdcount, _ancount, _nscount, _arcount = struct.unpack_from(">HHHHHH", packet, 0)
    if flags & 0x8000:  # ignore responses
        return []
    if qdcount > 64:
        return []
    questions: List[DnsQuestion] = []
    offset = 12
    for _ in range(qdcount):
        try:
            qname, offset = decode_dns_name(packet, offset)
            if offset + 4 > len(packet):
                break
            qtype, qclass = struct.unpack_from(">HH", packet, offset)
            offset += 4
            questions.append(DnsQuestion(name=qname.lower(), qtype=qtype, qclass=qclass & 0x7FFF))
        except MdnsError:
            break
    return questions


def _encode_rr(name: str, rtype: int, rclass: int, ttl: int, rdata: bytes) -> bytes:
    return (
        encode_dns_name(name)
        + struct.pack(">HHIH", rtype, rclass, ttl, len(rdata))
        + rdata
    )


def build_lyra_answer(
    *,
    device_digest: bytes,
    ip: str,
    kcp_port: int,
    display_name: str = "HyperVault NAS",
    account_uid: Optional[str] = None,
    state_version: int = 1,
    link_medium: int = DEFAULT_MEDIUM_TYPE,
    ttl: int = DEFAULT_TTL,
) -> bytes:
    ip_bytes = ipaddress.IPv4Address(ip).packed
    inst = instance_name(device_digest)
    host = host_name(device_digest)
    app_data = build_app_data(
        device_digest,
        kcp_port=kcp_port,
        display_name=display_name,
        account_uid=account_uid,
        state_version=state_version,
        link_medium=link_medium,
    )
    app_txt = b"AppData=" + base64.b64encode(app_data)
    if len(app_txt) > MAX_TXT_STRING_LEN:
        raise MdnsError("AppData TXT string exceeds 255 bytes")
    medium_txt = f"MediumType={link_medium}".encode("ascii")
    txt_rdata = bytes((len(app_txt),)) + app_txt + bytes((len(medium_txt),)) + medium_txt
    srv_rdata = struct.pack(">HHH", 0, 0, MDNS_PORT) + encode_dns_name(host)

    records = [
        _encode_rr(SERVICE_TYPE, TYPE_PTR, CLASS_IN, ttl, encode_dns_name(inst)),
        _encode_rr(inst, TYPE_SRV, CLASS_IN_FLUSH, ttl, srv_rdata),
        _encode_rr(inst, TYPE_TXT, CLASS_IN_FLUSH, ttl, txt_rdata),
        _encode_rr(host, TYPE_A, CLASS_IN_FLUSH, ttl, ip_bytes),
    ]
    header = struct.pack(">HHHHHH", 0, 0x8400, 0, 1, 0, len(records) - 1)
    return header + b"".join(records)


def normalize_directed_targets(values: Iterable[str]) -> List[str]:
    result: List[str] = []
    seen = set()
    for raw in values:
        text = str(raw).strip()
        if not text:
            continue
        try:
            addr = str(ipaddress.IPv4Address(text))
        except ipaddress.AddressValueError:
            continue
        if addr not in seen:
            seen.add(addr)
            result.append(addr)
            if len(result) >= MAX_DIRECTED_TARGETS:
                break
    return result


class MdnsAdvertiser:
    """Coexists across multiple Xiaomi accounts via SO_REUSEADDR + SO_REUSEPORT."""

    def __init__(
        self,
        *,
        device_digest: bytes,
        host_ip: str,
        kcp_port: int,
        display_name: str,
        account_uid: str,
        state_version: int = 1,
        link_medium: int = DEFAULT_MEDIUM_TYPE,
        directed_targets: Sequence[str] = (),
        on_event: Optional[Callable[[str, dict], None]] = None,
    ) -> None:
        self._device_digest = device_digest
        self._host_ip = host_ip
        self._kcp_port = kcp_port
        self._display_name = display_name
        self._account_uid = account_uid
        self._state_version = state_version
        self._link_medium = link_medium
        self._directed_targets = normalize_directed_targets(directed_targets)
        self._on_event = on_event
        self._stop = threading.Event()
        self._thread: Optional[threading.Thread] = None
        self._lock = threading.Lock()
        self._mcast_sock: Optional[socket.socket] = None
        self._ucast_sock: Optional[socket.socket] = None
        self._last_query_log: dict[str, float] = {}

    def update(
        self,
        *,
        display_name: Optional[str] = None,
        directed_targets: Optional[Sequence[str]] = None,
        state_version: Optional[int] = None,
    ) -> None:
        with self._lock:
            if display_name is not None:
                self._display_name = display_name
            if directed_targets is not None:
                self._directed_targets = normalize_directed_targets(directed_targets)
            if state_version is not None:
                self._state_version = state_version
        if self._mcast_sock is not None:
            self._broadcast(self._build_packet())

    def _build_packet(self, ttl: int = DEFAULT_TTL) -> bytes:
        with self._lock:
            return build_lyra_answer(
                device_digest=self._device_digest,
                ip=self._host_ip,
                kcp_port=self._kcp_port,
                display_name=self._display_name,
                account_uid=self._account_uid,
                state_version=self._state_version,
                link_medium=self._link_medium,
                ttl=ttl,
            )

    def _emit(self, event: str, data: dict) -> None:
        if self._on_event:
            try:
                self._on_event(event, data)
            except Exception:
                pass

    def start(self) -> None:
        if self._thread and self._thread.is_alive():
            return
        self._stop.clear()

        msock = socket.socket(socket.AF_INET, socket.SOCK_DGRAM, socket.IPPROTO_UDP)
        msock.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
        if hasattr(socket, "SO_REUSEPORT"):
            try:
                msock.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEPORT, 1)
            except OSError:
                pass
        msock.bind(("", MDNS_PORT))
        mreq = socket.inet_aton(MDNS_MULTICAST_ADDR) + socket.inet_aton(self._host_ip)
        try:
            msock.setsockopt(socket.IPPROTO_IP, socket.IP_ADD_MEMBERSHIP, mreq)
        except OSError:
            mreq = socket.inet_aton(MDNS_MULTICAST_ADDR) + socket.inet_aton("0.0.0.0")
            msock.setsockopt(socket.IPPROTO_IP, socket.IP_ADD_MEMBERSHIP, mreq)
        try:
            msock.setsockopt(
                socket.IPPROTO_IP, socket.IP_MULTICAST_IF, socket.inet_aton(self._host_ip)
            )
            msock.setsockopt(socket.IPPROTO_IP, socket.IP_MULTICAST_TTL, 255)
        except OSError:
            pass
        msock.settimeout(0.5)
        self._mcast_sock = msock

        usock = socket.socket(socket.AF_INET, socket.SOCK_DGRAM, socket.IPPROTO_UDP)
        try:
            usock.bind((self._host_ip, 0))
        except OSError:
            pass
        self._ucast_sock = usock

        self._thread = threading.Thread(target=self._run, name="hv-mdns", daemon=True)
        self._thread.start()
        self._emit(
            "mdns_started",
            {"host": self._host_ip, "kcpPort": self._kcp_port, "targets": list(self._directed_targets)},
        )

    def stop(self) -> None:
        self._stop.set()
        if self._thread:
            self._thread.join(timeout=2.0)
            self._thread = None
        if self._mcast_sock is not None:
            goodbye = self._build_packet(ttl=0)
            for idx in range(2):
                self._broadcast(goodbye)
                if idx == 0:
                    time.sleep(0.04)
            self._emit(
                "mdns_goodbye_sent",
                {"host": self._host_ip, "kcpPort": self._kcp_port},
            )
        for sock in (self._mcast_sock, self._ucast_sock):
            if sock is not None:
                try:
                    sock.close()
                except OSError:
                    pass
        self._mcast_sock = None
        self._ucast_sock = None

    def _broadcast(self, packet: bytes) -> None:
        if self._mcast_sock is None:
            return
        try:
            self._mcast_sock.sendto(packet, (MDNS_MULTICAST_ADDR, MDNS_PORT))
        except OSError:
            pass
        with self._lock:
            targets = list(self._directed_targets)
        if self._ucast_sock is not None and targets:
            for ip in targets:
                try:
                    self._ucast_sock.sendto(packet, (ip, MDNS_PORT))
                except OSError:
                    pass

    def _run(self) -> None:
        assert self._mcast_sock is not None
        started = time.monotonic()
        next_announce = 0.0
        target_service = SERVICE_TYPE.lower()
        target_inst = instance_name(self._device_digest).lower()

        while not self._stop.is_set():
            now = time.monotonic()
            if now >= next_announce:
                self._broadcast(self._build_packet())
                interval = 2.0 if (now - started) < 20.0 else 10.0
                next_announce = now + interval

            try:
                data, addr = self._mcast_sock.recvfrom(4096)
            except socket.timeout:
                continue
            except OSError:
                break

            questions = parse_questions(data)
            if any(
                q.name in (target_service, target_inst) and q.qtype in (TYPE_PTR, TYPE_SRV, TYPE_TXT, TYPE_ANY)
                for q in questions
            ):
                pkt = self._build_packet()
                try:
                    self._mcast_sock.sendto(pkt, (MDNS_MULTICAST_ADDR, MDNS_PORT))
                except OSError:
                    pass
                try:
                    self._mcast_sock.sendto(pkt, addr)
                except OSError:
                    pass
                if addr[0] != self._host_ip:
                    prev_ts = self._last_query_log.get(addr[0], 0.0)
                    if now - prev_ts >= 30.0:
                        self._last_query_log[addr[0]] = now
                        self._emit("mdns_query_replied", {"ip": addr[0], "port": addr[1]})
