"""Unit tests for Layer 3 mDNS DNS framing and AppData TLV codec."""

from __future__ import annotations

import base64
import hashlib
import struct

from hypervault_engine.mdns import (
    MDNS_PORT,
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
        display_name="HyperVault 群晖",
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
    assert parsed.display_name == "HyperVault 群晖"
    tlv0 = next(t for t in parsed.tlvs if t.tag == 0x00)
    assert tlv0.value == bytes((0x01, 0x04))


def test_app_data_txt_fits_255_bytes_even_with_long_name():
    digest = b"\xAA" * 32
    raw = build_app_data(
        digest,
        kcp_port=49522,
        display_name="超级无敌特别长的群晖备份服务器名称" * 4,
        account_uid="100001234",
    )
    assert len(b"AppData=" + base64.b64encode(raw)) <= 255
    parsed = parse_app_data(raw)
    assert parsed.kcp_port == 49522


def test_build_lyra_answer_and_parse_query():
    digest = bytes.fromhex("11223344" + "00" * 28)
    pkt = build_lyra_answer(
        device_digest=digest,
        ip="192.168.8.234",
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
    targets = normalize_directed_targets(["192.168.8.10", "invalid", "192.168.8.10", "10.0.0.5", ""])
    assert targets == ["192.168.8.10", "10.0.0.5"]
