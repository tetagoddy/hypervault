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
            PathInfo(0, "XiaomiStorage", "/XiaomiStorage/backups/.devices/Phone--1234", 1000, 500)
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
