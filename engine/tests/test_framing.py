"""Unit tests for Layer 4b Mesh, Netbus Protobuf (incl. HyperOS 4.0 field 8), and 00150323."""

from __future__ import annotations

from cryptography.hazmat.primitives.asymmetric import ec

from hypervault_engine import protobuf_wire as pb
from hypervault_engine.framing import (
    DATA_TYPE_CONTROL,
    DATA_TYPE_ENCRYPTED_PAYLOAD,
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
    f1 = encode_mesh(DATA_TYPE_CONTROL, b"alpha")
    f2 = encode_mesh(DATA_TYPE_CONTROL, b"beta-payload")
    combined = f1 + f2
    dec = MeshDecoder()
    assert dec.feed(combined[:3]) == []
    out = dec.feed(combined[3:9])
    assert len(out) == 1 and out[0].payload == b"alpha"
    out2 = dec.feed(combined[9:])
    assert len(out2) == 1 and out2[0].payload == b"beta-payload"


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
    priv = ec.generate_private_key(ec.SECP256R1())
    proof = build_account_group_proof(priv, b"fake-cert3-der")
    info = build_trusted_device_info(
        device_name="HyperVault NAS",
        device_digest=b"\x11" * 32,
        account_uid="100001234",
        kcp_port=49521,
        host_ip="192.168.8.234",
        uni_did="uuid-1234",
        trusted_group_info=proof,
    )
    reply = build_networking_reply(info)
    kind, meta = parse_networking_envelope(reply)
    assert kind == 2
    assert meta is not None
    assert meta.device_name == "HyperVault NAS"
    assert meta.model_name == "HyperVault"
    assert meta.device_type == 20
