"""Unit tests for Layer 4b Mesh, Netbus Protobuf (incl. HyperOS 4.0 field 8), and 00150323."""

from __future__ import annotations

from cryptography.hazmat.primitives.asymmetric import ec

from hypervault_engine import protobuf_wire as pb
from hypervault_engine.framing import (
    DATA_TYPE_CONTROL,
    DATA_TYPE_ENCRYPTED_PAYLOAD,
    DATA_TYPE_FLAGGED_PAYLOAD,
    DATA_TYPE_LOGICAL,
    DATA_TYPE_PHYSICAL,
    PHYS_SYNC_REQ,
    DeviceInfo,
    MeshDecoder,
    MiConnectFrame,
    PhysConnFrame,
    SyncRequest,
    build_account_group_proof,
    build_networking_reply,
    build_trusted_device_info,
    encode_mesh,
    pack_logical_payload,
    parse_networking_envelope,
    unpack_logical_payload,
)


def test_mesh_streaming_reassembly():
    f1 = encode_mesh(DATA_TYPE_PHYSICAL, b"alpha")
    f2 = encode_mesh(DATA_TYPE_LOGICAL, b"beta-payload")
    assert f1[0] == 0x09
    assert f2[0] == 0x11
    assert encode_mesh(DATA_TYPE_ENCRYPTED_PAYLOAD, b"x")[0] == 0x21
    assert encode_mesh(DATA_TYPE_FLAGGED_PAYLOAD, b"x")[0] == 0x29
    combined = f1 + f2
    dec = MeshDecoder()
    assert dec.feed(combined[:3]) == []
    out = dec.feed(combined[3:9])
    assert len(out) == 1 and out[0].payload == b"alpha" and out[0].raw_control == 0x09 and out[0].data_type == DATA_TYPE_PHYSICAL
    out2 = dec.feed(combined[9:])
    assert len(out2) == 1 and out2[0].payload == b"beta-payload" and out2[0].raw_control == 0x11 and out2[0].data_type == DATA_TYPE_LOGICAL


def test_mesh_0x09_real_hyperos4_ascii_device_info():
    mc = MiConnectFrame(
        version=0,
        physical=PhysConnFrame(
            connection_id=3965551484,
            frame_type=PHYS_SYNC_REQ,
            sync_request=SyncRequest(
                timestamp_ms=1798612775524,
                device=DeviceInfo(
                    device_id=b"E76B6C32",
                    has_account=True,
                    account_id=b"61D5",
                    device_type=1,
                    name="tetaphone",
                    os_version="OS4.0",
                ),
                peer_connection_id=3965551484,
            ),
        ),
    )
    wire = encode_mesh(DATA_TYPE_PHYSICAL, mc.encode())
    assert wire[:2] == b"\x09\x04"
    frames = MeshDecoder().feed(wire)
    assert len(frames) == 1 and frames[0].data_type == DATA_TYPE_PHYSICAL and frames[0].raw_control == 0x09
    decoded = MiConnectFrame.decode(frames[0].payload)
    assert decoded.physical is not None and decoded.physical.sync_request is not None
    dev = decoded.physical.sync_request.device
    assert dev is not None
    assert dev.device_id == b"E76B6C32"
    assert dev.account_id == b"61D5"
    assert dev.name == "tetaphone"
    assert dev.os_version == "OS4.0"


def test_hyperos4_sync_request_field8_and_unknown_fields_preserved():
    sync_req = SyncRequest(
        timestamp_ms=1798559000000,
        device=DeviceInfo(
            device_id=b"\x01\x02\x03\x04",
            has_account=True,
            device_type=1,
            name="Xiaomi 17 Pro Max",
            os_version="OS4.0",
        ),
        peer_connection_id=7,
        unknown_8_wire=b"\xde\xad\xbe\xef",
    )
    mc = MiConnectFrame(
        version=0,
        physical=PhysConnFrame(
            connection_id=7,
            frame_type=PHYS_SYNC_REQ,
            sync_request=sync_req,
        ),
    )
    encoded = mc.encode() + pb.encode_bytes(99, b"future-field")
    decoded = MiConnectFrame.decode(encoded)
    assert decoded.physical is not None
    assert decoded.physical.sync_request is not None
    assert decoded.physical.sync_request.unknown_8_wire == b"\xde\xad\xbe\xef"
    assert decoded.physical.sync_request.device is not None
    assert decoded.physical.sync_request.device.os_version == "OS4.0"


def test_logical_payload_roundtrip():
    key = bytes(range(32))
    from hypervault_engine.auth import ConnectionCipher

    cipher = ConnectionCipher(key)
    wire = pack_logical_payload(
        DATA_TYPE_ENCRYPTED_PAYLOAD, 9, b"secret-rpc", encrypt_fn=cipher.encrypt
    )
    dest, plain, enc = unpack_logical_payload(
        DATA_TYPE_ENCRYPTED_PAYLOAD,
        wire,
        expected_destination_id=9,
        decrypt_fn=cipher.decrypt,
    )
    assert dest == 9 and plain == b"secret-rpc" and enc is True


def test_networking_sync_trusted_device_info():
    import base64
    import hashlib

    priv = ec.generate_private_key(ec.SECP256R1())
    proof = build_account_group_proof(priv, b"fake-cert3-der")
    digest = b"\x11" * 32
    info = build_trusted_device_info(
        device_name="HyperVault NAS",
        device_digest=digest,
        account_uid="100001234",
        kcp_port=49521,
        host_ip="192.168.8.234",
        uni_did="uuid-1234",
        trusted_group_info=proof,
    )
    raw_fields = pb.decode_map(info)
    assert pb.first_bytes(raw_fields, 3) == base64.urlsafe_b64encode(digest).decode("ascii").rstrip("=").encode("ascii")
    assert pb.first_bytes(raw_fields, 4) == hashlib.sha256(b"100001234").digest()[:2].hex().upper().encode("ascii")
    assert pb.first_bytes(raw_fields, 23) == b"11111111"
    assert pb.first_bytes(raw_fields, 39) == b"100001234"
    reply = build_networking_reply(info)
    kind, meta = parse_networking_envelope(reply)
    assert kind == 2
    assert meta is not None
    assert meta.device_name == "HyperVault NAS"
    assert meta.model_name == "HyperVault"
    assert meta.device_type == 20
    assert meta.device_id_short == "11111111"


def test_networking_payload_module_prefix_unwrap_and_wrap():
    import struct
    from hypervault_engine.framing import (
        build_networking_sync,
        unwrap_networking_payload,
        wrap_networking_payload,
    )

    info = build_trusted_device_info(
        device_name="HyperVault NAS",
        device_digest=b"\x11" * 32,
        account_uid="100001234",
        kcp_port=49521,
        host_ip="192.168.8.234",
        uni_did="uuid-1234",
    )
    sync_pb = build_networking_sync(info)
    reply_pb = build_networking_reply(info)

    # 1. Raw protobuf (0-byte prefix)
    p0, b0 = unwrap_networking_payload(sync_pb)
    assert p0 == b"" and b0 == sync_pb
    assert wrap_networking_payload(p0, reply_pb, orig_body_len=len(sync_pb)) == reply_pb

    # 2. 1-byte module prefix 0x00
    body1 = b"\x00" + sync_pb
    p1, b1 = unwrap_networking_payload(body1)
    assert p1 == b"\x00" and b1 == sync_pb
    assert wrap_networking_payload(p1, reply_pb, orig_body_len=len(body1)) == b"\x00" + reply_pb

    # 3. 4-byte prefix with BE16 total length
    body4 = b"\x00\x00" + struct.pack(">H", 4 + len(sync_pb)) + sync_pb
    p4, b4 = unwrap_networking_payload(body4)
    assert len(p4) == 4 and b4 == sync_pb
    wrapped4 = wrap_networking_payload(p4, reply_pb, orig_body_len=len(body4))
    assert wrapped4[:2] == b"\x00\x00"
    assert struct.unpack_from(">H", wrapped4, 2)[0] == 4 + len(reply_pb)
    assert wrapped4[4:] == reply_pb
