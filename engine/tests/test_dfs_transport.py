"""Unit tests for Layer 6a ChannelFrame, PeerPort protobufs, and DataSocketServer."""

from __future__ import annotations

import pytest

from hypervault_engine.dfs_transport import (
    PROTO_EXTERNAL_DATA,
    PROTO_REQUEST_PEER_PORT,
    DataSocketServer,
    DfsTransportError,
    PeerPortRequest,
    PeerPortResponse,
    decode_channel_frame,
    decode_external_data,
    decode_negotiation,
    encode_channel_frame,
    encode_client_info,
    encode_external_data,
    encrypt_data_packet,
)


def test_channel_frame_and_external_data_roundtrip():
    raw = encode_channel_frame(PROTO_REQUEST_PEER_PORT, b"payload", message_id=42)
    cf = decode_channel_frame(raw)
    assert cf.protocol_type == PROTO_REQUEST_PEER_PORT
    assert cf.payload == b"payload"
    assert cf.has_message_id and cf.message_id == 42

    ext = encode_external_data(101, b"npacket")
    dst, body = decode_external_data(ext)
    assert dst == 101 and body == b"npacket"


def test_peer_port_protobuf_roundtrip():
    key = bytes(range(32))
    req = PeerPortRequest(client_channel_id=5, connection_id=9, trans_key=key, user_security_key=b"sec")
    req2 = PeerPortRequest.decode(req.encode())
    assert req2 == req

    resp = PeerPortResponse(client_channel_id=5, server_channel_id=101, port=55123, status=0)
    assert PeerPortResponse.decode(resp.encode()) == resp


def test_data_socket_negotiation_and_encrypted_stream():
    key = bytes(range(32))
    srv = DataSocketServer(server_channel_id=101, trans_key=key)

    client_info = encode_client_info(101)
    out, pkts = srv.feed(client_info)
    assert srv.state == "ESTABLISHED"
    assert pkts == []
    assert len(out) == 1
    # Must use outer kind=0 and group (0x100, 0) so it does not collide with NPacket (kind=1).
    assert out[0].hex() == "0101ffff0000002200000100000000000018000300000000000400000065000300010000000400000000"
    srv_info = decode_negotiation(out[0])
    assert srv_info.kind == 1 and srv_info.channel_id == 101 and srv_info.mtu == 0

    sealed = encrypt_data_packet(key, b"hello-npacket")
    out2, pkts2 = srv.feed(sealed)
    assert out2 == []
    assert pkts2 == [b"hello-npacket"]

    # Wrong channel id must fail
    bad_srv = DataSocketServer(server_channel_id=202, trans_key=key)
    with pytest.raises(DfsTransportError):
        bad_srv.feed(encode_client_info(101))
