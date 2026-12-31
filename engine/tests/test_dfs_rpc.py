"""Unit tests for Layer 6b NPacket TLV and strict JSON-RPC 2.0 dispatcher."""

from __future__ import annotations

import json

from hypervault_engine.dfs_rpc import (
    DfsRpcService,
    PathInfo,
    SambaUserInfo,
    decode_npacket,
    encode_npacket,
)


def _make_service():
    return DfsRpcService(
        server_did_short="AABBCCDD",
        smb_info_provider=lambda: SambaUserInfo("hv", "secretpw", 1446),
        path_info_provider=lambda peer: [
            PathInfo(0, "XiaomiStorage", "/XiaomiStorage/backups/devices/Phone--1234", 1000, 500)
        ],
        exists_provider=lambda peer, path: path.endswith("ok.bak"),
        remove_provider=lambda peer, path: 0,
        checksum_provider=lambda peer, path: "d41d8cd98f00b204e9800998ecf8427e",
    )


def test_npacket_kind1_and_kind5_roundtrip():
    p1 = encode_npacket(b'{"jsonrpc":"2.0"}')
    d1 = decode_npacket(p1)
    assert d1.kind == 1 and d1.message_id == 0 and d1.payload == b'{"jsonrpc":"2.0"}'

    p5 = encode_npacket(b"abc", message_id=77)
    d5 = decode_npacket(p5)
    assert d5.kind == 5 and d5.message_id == 77 and d5.payload == b"abc"


def test_rpc_init_get_path_info_md5_and_fallbacks():
    svc = _make_service()
    try:
        init_req = json.dumps(
            {
                "jsonrpc": "2.0",
                "id": 1,
                "method": "distributedfile.init",
                "params": [
                    "54efc73974a2",
                    {
                        "packageName": "com.milink.service",
                        "name": "DistributedFile",
                        "handleName": "serverstatuslistener@10",
                    },
                ],
            }
        ).encode("utf-8")
        replies = svc.handle_json(init_req)
        assert len(replies) == 2
        r0 = json.loads(replies[0])
        r1 = json.loads(replies[1])
        assert r0 == {"jsonrpc": "2.0", "id": 1, "result": None}
        assert r1["method"] == "serverstatuslistener@10.onInitResult"
        assert r1["params"][0] == "AABBCCDD"
        assert r1["params"][1] == 0
        assert r1["params"][2]["mPort"] == 1446
        assert r1["params"][2]["mSambaRoot"] == "XiaomiStorage"

        path_req = json.dumps(
            {
                "jsonrpc": "2.0",
                "id": 12,
                "method": "distributedfile.getPathInfo",
                "params": ["54efc73974a2"],
            }
        ).encode("utf-8")
        pr = json.loads(svc.handle_json(path_req)[0])
        assert pr["result"][0]["mShowPathInfo"] is False

        # getFileMd5Async must return -32601 to trigger sync fallback
        async_req = json.dumps(
            {
                "jsonrpc": "2.0",
                "id": 2,
                "method": "distributedfile.getFileMd5Async",
                "params": ["54efc73974a2", "/XiaomiStorage/backups/a.bak", "req1"],
            }
        ).encode("utf-8")
        ar = json.loads(svc.handle_json(async_req)[0])
        assert ar["error"]["code"] == -32601
        assert "getFileMd5" in ar["error"]["message"]

        # sync getFileMd5
        sync_req = json.dumps(
            {
                "jsonrpc": "2.0",
                "id": 3,
                "method": "distributedfile.getFileMd5",
                "params": ["54efc73974a2", "/XiaomiStorage/backups/a.bak"],
            }
        ).encode("utf-8")
        sr = json.loads(svc.handle_json(sync_req)[0])
        assert sr["result"] == "d41d8cd98f00b204e9800998ecf8427e"

        # folder monitor custom request declined gracefully with -1
        mon_req = json.dumps(
            {
                "jsonrpc": "2.0",
                "id": 4,
                "method": "distributedfile.sendCustomRequest",
                "params": ["54efc73974a2", "android_type_monitor_folder", "/XiaomiStorage"],
            }
        ).encode("utf-8")
        mr = json.loads(svc.handle_json(mon_req)[0])
        assert mr["result"] == -1
    finally:
        svc.close()


def test_dfs_data_endpoint_async_md5_non_blocking_and_wildcard_bind() -> None:
    import socket
    import time
    from hypervault_engine.dfs_transport import (
        DfsDataEndpoint,
        decode_negotiation,
        decrypt_data_packet,
        encode_client_info,
        encrypt_data_packet,
    )
    from hypervault_engine.kcp import KCP_CONV, KcpSession

    def slow_md5(_peer: str, _path: str) -> str:
        time.sleep(0.35)
        return "0123456789abcdef0123456789abcdef"

    svc = DfsRpcService(
        server_did_short="CAFEBABE",
        smb_info_provider=lambda: SambaUserInfo("hv", "pw", 1446),
        path_info_provider=lambda _p: [],
        exists_provider=lambda _p, _path: True,
        remove_provider=lambda _p, _path: 0,
        checksum_provider=slow_md5,
    )
    trans_key = b"\x44" * 32
    # Non-local host_ip proves 0.0.0.0 wildcard bind succeeds in NAT/bridge Docker containers
    ep = DfsDataEndpoint(
        host_ip="198.51.100.10",
        peer_ip="127.0.0.1",
        server_channel_id=101,
        trans_key=trans_key,
        async_packet_handler=svc.handle_npacket_async,
    )
    ep.start()
    sock = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
    sock.setblocking(False)
    try:
        addr = ("127.0.0.1", ep.port)
        kcp = KcpSession(conv=KCP_CONV)
        t0 = int(time.monotonic() * 1000)
        kcp.send(encode_client_info(101))
        neg_msg = None
        while time.monotonic() < (t0 / 1000.0) + 2.0 and neg_msg is None:
            for dg in kcp.update(int(time.monotonic() * 1000) - t0):
                sock.sendto(dg, addr)
            try:
                data, _ = sock.recvfrom(65535)
                msgs = kcp.input(data)
                if msgs:
                    neg_msg = msgs[0]
            except BlockingIOError:
                time.sleep(0.005)
        assert neg_msg is not None
        assert decode_negotiation(neg_msg).kind == 1

        # Send slow getFileMd5 first, then fast isExist immediately after
        md5_pkt = encode_npacket(
            json.dumps({"jsonrpc": "2.0", "id": 10, "method": "distributedfile.getFileMd5", "params": ["p1", "/f"]}).encode("utf-8")
        )
        exist_pkt = encode_npacket(
            json.dumps({"jsonrpc": "2.0", "id": 11, "method": "distributedfile.isExist", "params": ["p1", "/f"]}).encode("utf-8")
        )
        kcp.send(encrypt_data_packet(trans_key, md5_pkt))
        kcp.send(encrypt_data_packet(trans_key, exist_pkt))

        replies = []
        deadline = time.monotonic() + 3.0
        while time.monotonic() < deadline and len(replies) < 2:
            for dg in kcp.update(int(time.monotonic() * 1000) - t0):
                sock.sendto(dg, addr)
            try:
                data, _ = sock.recvfrom(65535)
                for m in kcp.input(data):
                    replies.append(json.loads(decode_npacket(decrypt_data_packet(trans_key, m)).payload))
            except BlockingIOError:
                time.sleep(0.005)

        assert len(replies) == 2
        # Fast isExist (id=11) MUST arrive before slow getFileMd5 (id=10)!
        assert replies[0]["id"] == 11 and replies[0]["result"] is True
        assert replies[1]["id"] == 10 and replies[1]["result"] == "0123456789abcdef0123456789abcdef"
    finally:
        sock.close()
        ep.stop()
        svc.close()


def test_dfs_data_endpoint_async_remove_directory_non_blocking() -> None:
    import socket
    import time
    from hypervault_engine.dfs_transport import (
        DfsDataEndpoint,
        decode_negotiation,
        decrypt_data_packet,
        encode_client_info,
        encrypt_data_packet,
    )
    from hypervault_engine.kcp import KCP_CONV, KcpSession

    def slow_remove(_peer: str, _path: str) -> int:
        time.sleep(0.35)
        return 0

    svc = DfsRpcService(
        server_did_short="CAFEBABE",
        smb_info_provider=lambda: SambaUserInfo("hv", "pw", 1446),
        path_info_provider=lambda _p: [],
        exists_provider=lambda _p, _path: True,
        remove_provider=slow_remove,
        checksum_provider=lambda _p, _path: "",
        async_remove_dir=True,
    )
    trans_key = b"\x55" * 32
    ep = DfsDataEndpoint(
        host_ip="127.0.0.1",
        peer_ip="127.0.0.1",
        server_channel_id=102,
        trans_key=trans_key,
        async_packet_handler=svc.handle_npacket_async,
    )
    ep.start()
    sock = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
    sock.setblocking(False)
    try:
        addr = ("127.0.0.1", ep.port)
        kcp = KcpSession(conv=KCP_CONV)
        t0 = int(time.monotonic() * 1000)
        kcp.send(encode_client_info(102))
        neg_msg = None
        while time.monotonic() < (t0 / 1000.0) + 2.0 and neg_msg is None:
            for dg in kcp.update(int(time.monotonic() * 1000) - t0):
                sock.sendto(dg, addr)
            try:
                data, _ = sock.recvfrom(65535)
                msgs = kcp.input(data)
                if msgs:
                    neg_msg = msgs[0]
            except BlockingIOError:
                time.sleep(0.005)
        assert neg_msg is not None
        assert decode_negotiation(neg_msg).kind == 1

        rm_pkt = encode_npacket(
            json.dumps(
                {"jsonrpc": "2.0", "id": 20, "method": "distributedfile.removeDirectory", "params": ["p1", "/d"]}
            ).encode("utf-8")
        )
        exist_pkt = encode_npacket(
            json.dumps({"jsonrpc": "2.0", "id": 21, "method": "distributedfile.isExist", "params": ["p1", "/f"]}).encode(
                "utf-8"
            )
        )
        kcp.send(encrypt_data_packet(trans_key, rm_pkt))
        kcp.send(encrypt_data_packet(trans_key, exist_pkt))

        replies = []
        deadline = time.monotonic() + 3.0
        while time.monotonic() < deadline and len(replies) < 2:
            for dg in kcp.update(int(time.monotonic() * 1000) - t0):
                sock.sendto(dg, addr)
            try:
                data, _ = sock.recvfrom(65535)
                for m in kcp.input(data):
                    replies.append(json.loads(decode_npacket(decrypt_data_packet(trans_key, m)).payload))
            except BlockingIOError:
                time.sleep(0.005)

        assert len(replies) == 2
        assert replies[0]["id"] == 21 and replies[0]["result"] is True
        assert replies[1]["id"] == 20 and replies[1]["result"] == 0
    finally:
        sock.close()
        ep.stop()
        svc.close()
