"""Unit tests for Layer 3 mDNS DNS framing and AppData TLV codec."""

from __future__ import annotations

import base64
import hashlib
import struct

from hypervault_engine.mdns import (
    MDNS_PORT,
    MdnsAdvertiser,
    NAS_DEVICE_TYPE,
    SERVICE_TYPE,
    TYPE_PTR,
    build_app_data,
    build_lyra_answer,
    decode_dns_name,
    encode_dns_name,
    normalize_directed_targets,
    parse_app_data,
    parse_questions,
)


def test_app_data_roundtrip():
    digest = bytes(range(32))
    uid = "100001234"
    raw = build_app_data(
        digest,
        kcp_port=49521,
        display_name="HyperVault 备份",
        account_uid=uid,
        state_version=7,
    )
    parsed = parse_app_data(raw)
    assert parsed.flags == 0x0041
    assert parsed.device_type == NAS_DEVICE_TYPE
    assert parsed.short_id == digest[:4]
    assert parsed.account_digest_prefix == hashlib.sha256(uid.encode("utf-8")).digest()[:2]
    assert parsed.kcp_port == 49521
    assert parsed.state_version == 7
    assert parsed.display_name == "HyperVault 备份"
    tlv0 = next(t for t in parsed.tlvs if t.tag == 0x00)
    assert tlv0.value == bytes((0x01, 0x04))


def test_app_data_txt_fits_255_bytes_even_with_long_name():
    digest = b"\xAA" * 32
    raw = build_app_data(
        digest,
        kcp_port=49522,
        display_name="超级无敌特别长的家用备份服务器名称" * 4,
        account_uid="100001234",
    )
    assert len(b"AppData=" + base64.b64encode(raw)) <= 255
    parsed = parse_app_data(raw)
    assert parsed.kcp_port == 49522


def test_build_lyra_answer_and_parse_query():
    digest = bytes.fromhex("11223344" + "00" * 28)
    pkt = build_lyra_answer(
        device_digest=digest,
        ip="192.168.1.100",
        kcp_port=49521,
        display_name="HV-NAS",
        account_uid="12345",
    )
    _txid, flags, qd, an, ns, ar = struct.unpack_from(">HHHHHH", pkt, 0)
    assert flags == 0x8400
    assert qd == 0 and an == 1 and ns == 0 and ar == 3
    assert b"AppData=" in pkt
    assert b"MediumType=8192" in pkt
    assert struct.pack(">H", MDNS_PORT) in pkt

    # Construct a PTR query for _lyra-mdns._udp.local.
    q = struct.pack(">HHHHHH", 1, 0, 1, 0, 0, 0) + encode_dns_name(SERVICE_TYPE) + struct.pack(">HH", TYPE_PTR, 1)
    qs = parse_questions(q)
    assert len(qs) == 1
    assert qs[0].name == SERVICE_TYPE.lower()
    assert qs[0].qtype == TYPE_PTR

    # Verify DNS name roundtrip
    name, off = decode_dns_name(encode_dns_name("11223344.local."), 0)
    assert name == "11223344.local."
    assert off > 0


def test_normalize_directed_targets():
    targets = normalize_directed_targets(["192.168.1.10", "invalid", "192.168.1.10", "10.0.0.5", ""])
    assert targets == ["192.168.1.10", "10.0.0.5"]


def _extract_rr_ttls(pkt: bytes) -> list[int]:
    _txid, _flags, qd, an, ns, ar = struct.unpack_from(">HHHHHH", pkt, 0)
    assert qd == 0
    off = 12
    ttls: list[int] = []
    for _ in range(an + ns + ar):
        _name, off = decode_dns_name(pkt, off)
        _rtype, _rclass, ttl, rdlen = struct.unpack_from(">HHIH", pkt, off)
        ttls.append(ttl)
        off += 10 + rdlen
    return ttls


def test_build_lyra_answer_ttl_zero_goodbye():
    digest = bytes.fromhex("aabbccdd" + "00" * 28)
    pkt = build_lyra_answer(
        device_digest=digest,
        ip="192.168.1.100",
        kcp_port=49521,
        display_name="HV-NAS",
        account_uid="12345",
        ttl=0,
    )
    ttls = _extract_rr_ttls(pkt)
    assert len(ttls) == 4
    assert all(t == 0 for t in ttls)


def test_mdns_advertiser_stop_sends_goodbye():
    sent_mcast: list[bytes] = []
    sent_ucast: list[tuple[bytes, tuple[str, int]]] = []
    events: list[tuple[str, dict]] = []

    class FakeSock:
        def __init__(self, sink):
            self._sink = sink
            self.closed = False

        def sendto(self, data, addr):
            self._sink.append((data, addr))

        def close(self):
            self.closed = True

    adv = MdnsAdvertiser(
        device_digest=bytes.fromhex("deadbeef" + "00" * 28),
        host_ip="192.168.1.100",
        kcp_port=49521,
        display_name="HV-NAS",
        account_uid="12345",
        directed_targets=["192.168.1.50"],
        on_event=lambda ev, data: events.append((ev, data)),
    )
    m_sink: list[tuple[bytes, tuple[str, int]]] = []
    u_sink: list[tuple[bytes, tuple[str, int]]] = []
    msock = FakeSock(m_sink)
    usock = FakeSock(u_sink)
    adv._mcast_sock = msock  # type: ignore[assignment]
    adv._ucast_sock = usock  # type: ignore[assignment]

    adv.stop()
    sent_mcast = [pkt for pkt, _ in m_sink]
    sent_ucast = list(u_sink)
    assert len(sent_mcast) == 2
    assert len(sent_ucast) == 2
    assert all(addr == ("192.168.1.50", MDNS_PORT) for _, addr in sent_ucast)
    for pkt in sent_mcast:
        assert _extract_rr_ttls(pkt) == [0, 0, 0, 0]
    assert msock.closed and usock.closed
    assert any(ev == "mdns_goodbye_sent" for ev, _ in events)
    assert adv._mcast_sock is None and adv._ucast_sock is None
