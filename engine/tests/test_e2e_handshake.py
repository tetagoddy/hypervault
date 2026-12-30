"""Full loopback E2E test simulating a HyperOS 4.0 phone backing up to HyperVault."""

from __future__ import annotations

import hashlib
import json
import socket
import time

from cryptography.hazmat.primitives import serialization

from hypervault_engine.auth import AccountPairClient, ConnectionCipher, build_uid_feature
from hypervault_engine.cloud_pki import DeviceIdentity
from hypervault_engine.dfs_rpc import decode_npacket, encode_npacket
from hypervault_engine.dfs_transport import (
    DFS_LOGICAL_SERVICE,
    PROTO_REQUEST_PEER_PORT,
    PROTO_RESPONSE_PEER_PORT,
    PeerPortRequest,
    PeerPortResponse,
    decode_channel_frame,
    decode_negotiation,
    decrypt_data_packet,
    encode_channel_frame,
    encode_client_info,
    encrypt_data_packet,
)
from hypervault_engine.framing import (
    DATA_TYPE_CONTROL,
    DATA_TYPE_ENCRYPTED_PAYLOAD,
    DATA_TYPE_LOGICAL,
    DATA_TYPE_PHYSICAL,
    LOGI_AUTH_HANDSHAKE,
    LOGI_REQUEST,
    LOGI_SYNC_INFO,
    NETWORKING_SERVICE_NAME,
    PHYS_SYNC_REQ,
    PHYS_SYNC_RESP,
    AuthHandshakeFrame,
    DeviceInfo,
    LogiConnFrame,
    LogiConnInnerFrame,
    LogiRequest,
    MeshDecoder,
    MiConnectFrame,
    PhysConnFrame,
    SyncInfo,
    SyncRequest,
    build_networking_sync,
    build_trusted_device_info,
    encode_mesh,
    pack_logical_payload,
    parse_networking_envelope,
    unpack_logical_payload,
)
from hypervault_engine.kcp import KCP_CONV, KcpSession
from hypervault_engine.storage_adapter import StorageAdapter
from hypervault_engine.udp_server import HyperVaultUdpServer
from test_auth import _make_shared_ca, make_leaf_with_ca


def _exchange(sock: socket.socket, kcp: KcpSession, dec: MeshDecoder, server_addr, send_bytes=None):
    if send_bytes is not None:
        kcp.send(send_bytes)
    frames = []
    start = int(time.monotonic() * 1000)
    deadline = time.monotonic() + 3.0
    while time.monotonic() < deadline:
        now = int(time.monotonic() * 1000) - start
        for dg in kcp.update(now):
            sock.sendto(dg, server_addr)
        try:
            data, _ = sock.recvfrom(65535)
            for msg in kcp.input(data):
                frames.extend(dec.feed(msg))
            if frames:
                return frames
        except BlockingIOError:
            time.sleep(0.005)
    raise AssertionError("timed out waiting for KCP/Mesh response")


def test_full_hyperos4_loopback_handshake_and_dfs_rpc(tmp_path):
    uid = "100007777"
    ca_cert, ca_key = _make_shared_ca()
    ca_pem = ca_cert.public_bytes(serialization.Encoding.PEM)

    nas_digest = b"\x11" * 32
    nas_der, nas_key = make_leaf_with_ca(ca_cert, ca_key, uid, nas_digest, 20)
    from cryptography import x509

    nas_pem = x509.load_der_x509_certificate(nas_der).public_bytes(serialization.Encoding.PEM)
    ident = DeviceIdentity(
        root=tmp_path / "id",
        device_digest=nas_digest,
        uni_did="uni-nas-001",
        private_key=nas_key,
        cert2_pem=ca_pem,
        cert3_pem=nas_pem,
    )
    storage = StorageAdapter(
        account_root=tmp_path / "backup_acct",
        smb_user="hv_acct1",
        smb_password="TestPassword123456",
        smb_port=1446,
    )

    server = HyperVaultUdpServer(
        host_ip="127.0.0.1",
        kcp_port=0,
        user_id=uid,
        identity=ident,
        display_name="HyperVault Test",
        storage=storage,
    )
    server.start()
    sock = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
    sock.setblocking(False)
    server_addr = ("127.0.0.1", server.kcp_port)

    try:
        kcp = KcpSession(conv=KCP_CONV)
        dec = MeshDecoder()

        # 1. Physical Sync with HyperOS 4.0 unknown_8_wire
        sync_mc = MiConnectFrame(
            version=0,
            physical=PhysConnFrame(
                connection_id=10,
                frame_type=PHYS_SYNC_REQ,
                sync_request=SyncRequest(
                    timestamp_ms=int(time.time() * 1000),
                    device=DeviceInfo(
                        device_id=bytes.fromhex("54efc73974a2") + b"\x00" * 26,
                        has_account=True,
                        device_type=1,
                        name="Xiaomi 17 Pro Max",
                        os_version="OS4.0",
                    ),
                    peer_connection_id=10,
                    unknown_8_wire=b"hyperos4-ext",
                ),
            ),
        )
        replies = _exchange(sock, kcp, dec, server_addr, encode_mesh(DATA_TYPE_PHYSICAL, sync_mc.encode()))
        assert replies[0].raw_control == 0x09 and replies[0].data_type == DATA_TYPE_PHYSICAL
        mc_resp = MiConnectFrame.decode(replies[0].payload)
        assert mc_resp.physical is not None and mc_resp.physical.sync_response is not None
        assert mc_resp.physical.sync_response.status == 0
        assert mc_resp.physical.sync_response.device is not None
        assert mc_resp.physical.sync_response.device.device_id == ident.did_short.encode("ascii")
        expected_acct_prefix = hashlib.sha256(uid.encode("utf-8")).digest()[:2].hex().upper().encode("ascii")
        assert mc_resp.physical.sync_response.device.account_id == expected_acct_prefix

        # 2. Logical SyncInfo + 4-step AccountPair mutual auth
        phone_digest = bytes.fromhex("54efc73974a2") + b"\x22" * 26
        phone_der, phone_key = make_leaf_with_ca(ca_cert, ca_key, uid, phone_digest, 1)
        ap_client = AccountPairClient(
            user_id=uid, cert3_der=phone_der, private_key=phone_key, intermediates=[ca_cert]
        )

        sync_info = SyncInfo(
            service_name=NETWORKING_SERVICE_NAME,
            uid_feature_wire=build_uid_feature(uid),
        )
        lf_sync = LogiConnFrame(
            local_id=1,
            remote_id=0,
            logical_connection_id=1,
            encrypted=False,
            inner_wire=LogiConnInnerFrame(frame_type=LOGI_SYNC_INFO, sync_info_wire=sync_info.encode()).encode(),
        )
        replies = _exchange(
            sock, kcp, dec, server_addr, encode_mesh(DATA_TYPE_LOGICAL, MiConnectFrame(logical=[lf_sync]).encode())
        )
        assert replies[0].raw_control == 0x11 and replies[0].data_type == DATA_TYPE_LOGICAL
        nas_lid = MiConnectFrame.decode(replies[0].payload).logical[0].local_id

        # Step 1 -> 2
        m1 = ap_client.start()
        lf1 = LogiConnFrame(
            local_id=1,
            remote_id=nas_lid,
            logical_connection_id=1,
            encrypted=False,
            inner_wire=LogiConnInnerFrame(
                frame_type=LOGI_AUTH_HANDSHAKE, auth_handshake=AuthHandshakeFrame(key_index=0, data=m1)
            ).encode(),
        )
        r2 = _exchange(sock, kcp, dec, server_addr, encode_mesh(DATA_TYPE_CONTROL, MiConnectFrame(logical=[lf1]).encode()))
        m2 = LogiConnInnerFrame.decode(MiConnectFrame.decode(r2[0].payload).logical[0].inner_wire).auth_handshake.data

        # Step 3 -> 4
        m3 = ap_client.handle_server_notify(m2)
        lf3 = LogiConnFrame(
            local_id=1,
            remote_id=nas_lid,
            logical_connection_id=1,
            encrypted=False,
            inner_wire=LogiConnInnerFrame(
                frame_type=LOGI_AUTH_HANDSHAKE, auth_handshake=AuthHandshakeFrame(key_index=0, data=m3)
            ).encode(),
        )
        r4 = _exchange(sock, kcp, dec, server_addr, encode_mesh(DATA_TYPE_CONTROL, MiConnectFrame(logical=[lf3]).encode()))
        m4 = LogiConnInnerFrame.decode(MiConnectFrame.decode(r4[0].payload).logical[0].inner_wire).auth_handshake.data
        auth_res = ap_client.handle_server_finished(m4)
        cipher = ConnectionCipher(auth_res.session_key)

        # 3. NetworkingSync (00150323)
        phone_info = build_trusted_device_info(
            device_name="Xiaomi 17 Pro Max",
            device_digest=phone_digest,
            account_uid=uid,
            kcp_port=50000,
            host_ip="127.0.0.1",
            uni_did="uni-phone-1",
            model_name="Xiaomi 17 Pro Max",
            os_version="OS4.0",
        )
        net_payload = pack_logical_payload(
            DATA_TYPE_ENCRYPTED_PAYLOAD, nas_lid, build_networking_sync(phone_info), encrypt_fn=cipher.encrypt
        )
        rnet = _exchange(sock, kcp, dec, server_addr, encode_mesh(DATA_TYPE_ENCRYPTED_PAYLOAD, net_payload))
        _, net_body, _ = unpack_logical_payload(
            DATA_TYPE_ENCRYPTED_PAYLOAD, rnet[0].payload, expected_destination_id=1, decrypt_fn=cipher.decrypt
        )
        kind, nas_meta = parse_networking_envelope(net_body)
        assert kind == 2 and nas_meta is not None and nas_meta.device_name == "HyperVault Test"

        # 4. Open DFS logical service & request dynamic UDP DataSocket port
        dfs_req = LogiConnInnerFrame(frame_type=LOGI_REQUEST, request=LogiRequest(service_name=DFS_LOGICAL_SERVICE))
        lf_dfs = LogiConnFrame(
            local_id=1,
            remote_id=nas_lid,
            logical_connection_id=1,
            encrypted=True,
            inner_wire=cipher.encrypt(dfs_req.encode()),
        )
        _exchange(sock, kcp, dec, server_addr, encode_mesh(DATA_TYPE_CONTROL, MiConnectFrame(logical=[lf_dfs]).encode()))

        trans_key = bytes(range(32))
        ppr = PeerPortRequest(client_channel_id=7, connection_id=1, trans_key=trans_key)
        cf_req = encode_channel_frame(PROTO_REQUEST_PEER_PORT, ppr.encode(), message_id=9)
        dfs_wire = pack_logical_payload(DATA_TYPE_ENCRYPTED_PAYLOAD, nas_lid, cf_req, encrypt_fn=cipher.encrypt)
        rport = _exchange(sock, kcp, dec, server_addr, encode_mesh(DATA_TYPE_ENCRYPTED_PAYLOAD, dfs_wire))
        _, port_body, _ = unpack_logical_payload(
            DATA_TYPE_ENCRYPTED_PAYLOAD, rport[0].payload, expected_destination_id=1, decrypt_fn=cipher.decrypt
        )
        cf_resp = decode_channel_frame(port_body)
        assert cf_resp.protocol_type == PROTO_RESPONSE_PEER_PORT
        ppr_resp = PeerPortResponse.decode(cf_resp.payload)
        assert ppr_resp.status == 0 and ppr_resp.port > 0

        # 5. Connect to dynamic UDP DataSocket & run DistributedFile JSON-RPC 2.0
        dsock = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
        dsock.setblocking(False)
        dkcp = KcpSession(conv=KCP_CONV)
        daddr = ("127.0.0.1", ppr_resp.port)
        try:
            dkcp.send(encode_client_info(ppr_resp.server_channel_id))
            neg_msg = None
            t0 = int(time.monotonic() * 1000)
            while time.monotonic() < (t0 / 1000.0) + 3.0 and neg_msg is None:
                for dg in dkcp.update(int(time.monotonic() * 1000) - t0):
                    dsock.sendto(dg, daddr)
                try:
                    ddata, _ = dsock.recvfrom(65535)
                    msgs = dkcp.input(ddata)
                    if msgs:
                        neg_msg = msgs[0]
                except BlockingIOError:
                    time.sleep(0.005)
            assert neg_msg is not None
            assert neg_msg[8:14] == b"\x00\x00\x01\x00\x00\x00"
            srv_info = decode_negotiation(neg_msg)
            assert srv_info.kind == 1 and srv_info.mtu == 0

            # Helper to send an encrypted NPacket and receive N replies
            def send_rpc(obj, expect=1):
                npkt = encode_npacket(json.dumps(obj, separators=(",", ":")).encode("utf-8"))
                dkcp.send(encrypt_data_packet(trans_key, npkt))
                got = []
                deadline = time.monotonic() + 3.0
                while time.monotonic() < deadline and len(got) < expect:
                    for dg in dkcp.update(int(time.monotonic() * 1000) - t0):
                        dsock.sendto(dg, daddr)
                    try:
                        ddata, _ = dsock.recvfrom(65535)
                        for m in dkcp.input(ddata):
                            got.append(json.loads(decode_npacket(decrypt_data_packet(trans_key, m)).payload))
                    except BlockingIOError:
                        time.sleep(0.005)
                assert len(got) == expect
                return got

            # distributedfile.init -> returns null + onInitResult callback
            init_out = send_rpc(
                {
                    "jsonrpc": "2.0",
                    "id": 1,
                    "method": "distributedfile.init",
                    "params": [
                        "54efc73974a2",
                        {
                            "packageName": "com.milink.service",
                            "name": "DistributedFile",
                            "handleName": "serverstatuslistener@1",
                        },
                    ],
                },
                expect=2,
            )
            assert init_out[0]["result"] is None
            assert init_out[1]["method"] == "serverstatuslistener@1.onInitResult"
            assert init_out[1]["params"][2]["mPort"] == 1446

            # distributedfile.getPathInfo
            pinfo = send_rpc(
                {"jsonrpc": "2.0", "id": 2, "method": "distributedfile.getPathInfo", "params": ["54efc73974a2"]}
            )[0]
            dev_dfs = pinfo["result"][0]["mAbsolutePath"]
            assert dev_dfs.startswith("/XiaomiStorage/backups/.devices/")

            # Write a fake backup file, test isExist + getFileMd5
            sample_data = b"HyperOS4-Backup-Data" * 50
            local_file = tmp_path / "backup_acct" / dev_dfs.removeprefix("/XiaomiStorage/") / "sample.bak"
            local_file.write_bytes(sample_data)

            ex = send_rpc(
                {
                    "jsonrpc": "2.0",
                    "id": 3,
                    "method": "distributedfile.isExist",
                    "params": ["54efc73974a2", f"{dev_dfs}/sample.bak"],
                }
            )[0]
            assert ex["result"] is True

            md5 = send_rpc(
                {
                    "jsonrpc": "2.0",
                    "id": 4,
                    "method": "distributedfile.getFileMd5",
                    "params": ["54efc73974a2", f"{dev_dfs}/sample.bak"],
                }
            )[0]
            assert md5["result"] == hashlib.md5(sample_data).hexdigest()

            # 6. Send CachedKey SyncInfo -> server must always reply with fresh SyncInfo
            cached_sync = SyncInfo(
                service_name=NETWORKING_SERVICE_NAME,
                uid_feature_wire=build_uid_feature(uid),
                cached_inner_wire=b"\x00" * 32,
            )
            lf_cached = LogiConnFrame(
                local_id=2,
                remote_id=0,
                logical_connection_id=2,
                encrypted=False,
                inner_wire=LogiConnInnerFrame(frame_type=LOGI_SYNC_INFO, sync_info_wire=cached_sync.encode()).encode(),
            )
            cached_rep = _exchange(
                sock, kcp, dec, server_addr, encode_mesh(DATA_TYPE_CONTROL, MiConnectFrame(logical=[lf_cached]).encode())
            )
            assert MiConnectFrame.decode(cached_rep[0].payload).logical[0].inner_wire

            # 7. Physical disconnect removes peer from peer_summaries
            assert len(server.peer_summaries()) == 1
            dc_mc = MiConnectFrame(
                version=0,
                physical=PhysConnFrame(connection_id=101, frame_type=6, disconnect_ts=int(time.time() * 1000)),
            )
            _exchange(sock, kcp, dec, server_addr, encode_mesh(DATA_TYPE_PHYSICAL, dc_mc.encode()))
            assert server.peer_summaries() == []
        finally:
            dsock.close()
    finally:
        sock.close()
        server.stop()


def test_engine_controller_udp_no_deadlock_and_live_rename(tmp_path, monkeypatch) -> None:
    """First UDP packet via EngineController._on_udp_event must NOT deadlock on peer_summaries()."""
    from cryptography import x509
    from hypervault_engine import ipc as ipc_mod
    from hypervault_engine.passport import PassportSession, save_encrypted_session

    ca_cert, ca_key = _make_shared_ca()
    ca_pem = ca_cert.public_bytes(serialization.Encoding.PEM)

    ctrl = ipc_mod.EngineController(
        {
            "account_id": "acct-nodeadlock",
            "data_dir": str(tmp_path / "data"),
            "backup_root": str(tmp_path / "backups"),
            "kcp_port": 0,
            "host_ip": "127.0.0.1",
            "display_name": "Initial NAS",
            "smb_user": "hypervault",
            "smb_password": "pw",
            "smb_port": 1446,
        }
    )
    uid = "99887766"
    nas_der, nas_key = make_leaf_with_ca(ca_cert, ca_key, uid, ctrl._identity.device_digest, 20)
    ctrl._identity.private_key = nas_key
    ctrl._identity.cert2_pem = ca_pem
    ctrl._identity.cert3_pem = x509.load_der_x509_certificate(nas_der).public_bytes(serialization.Encoding.PEM)
    sess = PassportSession(
        user_id=uid,
        c_user_id="c9988",
        pass_token="pt",
        ssecurity="c3NlYw==",
        service_token="st",
        device_id="dev1234567890abcdef",
        obtained_at=int(time.time()),
    )
    save_encrypted_session(ctrl.session_path, sess, ctrl._master_key)
    ctrl._session = sess

    events: list[tuple[str, dict]] = []
    monkeypatch.setattr(ctrl, "emit", lambda ev, data=None: events.append((ev, data or {})))
    monkeypatch.setattr(ipc_mod.MdnsAdvertiser, "start", lambda self: None)
    monkeypatch.setattr(ipc_mod.MdnsAdvertiser, "stop", lambda self: None)
    monkeypatch.setattr(ipc_mod.MdnsAdvertiser, "update", lambda self, **kw: None)

    ctrl._start_network()
    assert ctrl._udp is not None
    addr = ("127.0.0.1", ctrl._udp.kcp_port)

    sock = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
    sock.setblocking(False)
    try:
        kcp = KcpSession(conv=KCP_CONV)
        dec = MeshDecoder()
        phone_did = b"\x22" * 32
        sync_req = MiConnectFrame(
            version=0,
            physical=PhysConnFrame(
                connection_id=77,
                frame_type=PHYS_SYNC_REQ,
                sync_request=SyncRequest(
                    timestamp_ms=int(time.time() * 1000),
                    device=DeviceInfo(device_id=phone_did, name="Xiaomi 17 Pro Max", os_version="OS4.0"),
                    peer_connection_id=77,
                ),
            ),
        )
        frames = _exchange(sock, kcp, dec, addr, encode_mesh(DATA_TYPE_PHYSICAL, sync_req.encode()))
        assert frames[0].raw_control == 0x09 and frames[0].data_type == DATA_TYPE_PHYSICAL
        resp_mc = MiConnectFrame.decode(frames[0].payload)
        assert resp_mc.physical is not None and resp_mc.physical.frame_type == PHYS_SYNC_RESP
        assert any(ev == "status" and len(d.get("peers", [])) == 1 for ev, d in events)

        ctrl.handle_command({"cmd": "update_settings", "display_name": "Renamed NAS"})
        assert ctrl._udp.display_name == "Renamed NAS"
    finally:
        sock.close()
        ctrl._stop_network()


def test_udp_server_adopts_dynamic_kcp_conv_and_hides_unsynced_peers(tmp_path) -> None:
    """Server must adopt a valid non-default KCP conv on first packet and hide unsynced probes."""
    from cryptography import x509

    uid = "100008888"
    ca_cert, ca_key = _make_shared_ca()
    ca_pem = ca_cert.public_bytes(serialization.Encoding.PEM)
    nas_digest = b"\x33" * 32
    nas_der, nas_key = make_leaf_with_ca(ca_cert, ca_key, uid, nas_digest, 20)
    ident = DeviceIdentity(
        root=tmp_path / "id_conv",
        device_digest=nas_digest,
        uni_did="uni-nas-conv",
        private_key=nas_key,
        cert2_pem=ca_pem,
        cert3_pem=x509.load_der_x509_certificate(nas_der).public_bytes(serialization.Encoding.PEM),
    )
    storage = StorageAdapter(account_root=tmp_path / "bk_conv", smb_user="hv", smb_password="pw", smb_port=1446)
    events = []
    server = HyperVaultUdpServer(
        host_ip="127.0.0.1",
        kcp_port=0,
        user_id=uid,
        identity=ident,
        display_name="HV-Conv",
        storage=storage,
        on_event=lambda ev, data: events.append((ev, data)),
    )
    server.start()
    sock = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
    sock.setblocking(False)
    try:
        addr = ("127.0.0.1", server.kcp_port)
        # Send garbage probe -> ignored, logged, and hidden from peer_summaries()
        sock.sendto(b"\xde\xad\xbe\xef" * 4, addr)
        # Send trailing 24-byte CMD_ACK from a separate unknown port -> must NOT create a ghost peer_started
        from hypervault_engine.kcp import CMD_ACK, KCP_HEADER
        ack_sock = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
        try:
            ack_pkt = KCP_HEADER.pack(KCP_CONV, CMD_ACK, 0, 16, 1, 7, 8, 0)
            ack_sock.sendto(ack_pkt, addr)
        finally:
            ack_sock.close()
        time.sleep(0.05)
        assert server.peer_summaries() == []
        assert any(ev == "udp_datagram_ignored" for ev, _ in events)
        assert sum(1 for ev, _ in events if ev == "peer_started") == 1

        # Send valid PHYS_SYNC_REQ with non-default conv=0x00000001
        alt_conv = 0x00000001
        kcp = KcpSession(conv=alt_conv)
        dec = MeshDecoder()
        sync_req = MiConnectFrame(
            version=0,
            physical=PhysConnFrame(
                connection_id=55,
                frame_type=PHYS_SYNC_REQ,
                sync_request=SyncRequest(
                    timestamp_ms=int(time.time() * 1000),
                    device=DeviceInfo(device_id=b"\x44" * 32, name="Mi17", os_version="OS4.0"),
                    peer_connection_id=55,
                ),
            ),
        )
        frames = _exchange(sock, kcp, dec, addr, encode_mesh(DATA_TYPE_PHYSICAL, sync_req.encode()))
        mc = MiConnectFrame.decode(frames[0].payload)
        assert mc.physical is not None and mc.physical.frame_type == PHYS_SYNC_RESP
        assert any(ev == "kcp_conv_adopted" and d.get("conv") == "0x00000001" for ev, d in events)
        assert len(server.peer_summaries()) == 1
    finally:
        sock.close()
        server.stop()


def test_udp_server_ascii_device_id_and_0x21_user_payload_mirror(tmp_path) -> None:
    """Server must parse ASCII 8-char device_id and accept/echo 0x21 fallback user payload byte."""
    from cryptography import x509

    uid = "100009999"
    ca_cert, ca_key = _make_shared_ca()
    ca_pem = ca_cert.public_bytes(serialization.Encoding.PEM)
    nas_digest = b"\x55" * 32
    nas_der, nas_key = make_leaf_with_ca(ca_cert, ca_key, uid, nas_digest, 20)
    ident = DeviceIdentity(
        root=tmp_path / "id_ascii",
        device_digest=nas_digest,
        uni_did="uni-nas-ascii",
        private_key=nas_key,
        cert2_pem=ca_pem,
        cert3_pem=x509.load_der_x509_certificate(nas_der).public_bytes(serialization.Encoding.PEM),
    )
    storage = StorageAdapter(account_root=tmp_path / "bk_ascii", smb_user="hv", smb_password="pw", smb_port=1446)
    server = HyperVaultUdpServer(
        host_ip="127.0.0.1",
        kcp_port=0,
        user_id=uid,
        identity=ident,
        display_name="HV-Ascii",
        storage=storage,
    )
    server.start()
    sock = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
    sock.setblocking(False)
    try:
        addr = ("127.0.0.1", server.kcp_port)
        kcp = KcpSession(conv=KCP_CONV)
        dec = MeshDecoder()

        sync_req = MiConnectFrame(
            version=0,
            physical=PhysConnFrame(
                connection_id=77,
                frame_type=PHYS_SYNC_REQ,
                sync_request=SyncRequest(
                    timestamp_ms=int(time.time() * 1000),
                    device=DeviceInfo(
                        device_id=b"E76B6C32",
                        has_account=True,
                        account_id=b"61D5",
                        device_type=1,
                        name="tetaphone",
                        os_version="OS4.0",
                    ),
                    peer_connection_id=77,
                ),
            ),
        )
        frames = _exchange(sock, kcp, dec, addr, encode_mesh(DATA_TYPE_PHYSICAL, sync_req.encode()))
        assert frames[0].raw_control == 0x09 and frames[0].data_type == DATA_TYPE_PHYSICAL
        summaries = server.peer_summaries()
        assert len(summaries) == 1 and summaries[0]["deviceId"] == "e76b6c32"

        # Establish authenticated logical session for 00150323
        phone_digest = b"\x66" * 32
        phone_der, phone_key = make_leaf_with_ca(ca_cert, ca_key, uid, phone_digest, 1)
        ap_client = AccountPairClient(
            user_id=uid, cert3_der=phone_der, private_key=phone_key, intermediates=[ca_cert]
        )
        sync_info = SyncInfo(service_name=NETWORKING_SERVICE_NAME, uid_feature_wire=build_uid_feature(uid))
        lf_sync = LogiConnFrame(
            local_id=1,
            remote_id=0,
            logical_connection_id=1,
            encrypted=False,
            inner_wire=LogiConnInnerFrame(frame_type=LOGI_SYNC_INFO, sync_info_wire=sync_info.encode()).encode(),
        )
        r = _exchange(sock, kcp, dec, addr, encode_mesh(DATA_TYPE_CONTROL, MiConnectFrame(logical=[lf_sync]).encode()))
        nas_lid = MiConnectFrame.decode(r[0].payload).logical[0].local_id

        # Send stale sn=26 CMD_PUSH from a separate unknown socket -> dropped without ACK
        from hypervault_engine.kcp import CMD_PUSH, KCP_HEADER
        stale_sock = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
        stale_sock.settimeout(0.08)
        try:
            stale_pkt = KCP_HEADER.pack(KCP_CONV, CMD_PUSH, 0, 16, 1, 26, 0, 4) + b"\x00\x01\x02\x03"
            stale_sock.sendto(stale_pkt, addr)
            try:
                stale_sock.recvfrom(1500)
                raise AssertionError("stale sn>0 packet must not be ACKed")
            except socket.timeout:
                pass
        finally:
            stale_sock.close()

        # Send non-f6 AccountAuth envelope first -> must return fallback error and NOT kill UDP thread
        from hypervault_engine import protobuf_wire as pb
        non_pair = pb.encode_uint(1, 2) + pb.encode_uint(2, 3) + pb.encode_message(5, pb.encode_uint(1, 1))
        lf_bad = LogiConnFrame(
            local_id=1,
            remote_id=nas_lid,
            logical_connection_id=1,
            encrypted=False,
            inner_wire=LogiConnInnerFrame(
                frame_type=LOGI_AUTH_HANDSHAKE, auth_handshake=AuthHandshakeFrame(key_index=0, data=non_pair)
            ).encode(),
        )
        rfb = _exchange(sock, kcp, dec, addr, encode_mesh(DATA_TYPE_LOGICAL, MiConnectFrame(logical=[lf_bad]).encode()))
        fb_data = LogiConnInnerFrame.decode(MiConnectFrame.decode(rfb[0].payload).logical[0].inner_wire).auth_handshake.data
        assert b"fallback_pair" in fb_data

        m1 = ap_client.start()
        lf1 = LogiConnFrame(
            local_id=1,
            remote_id=nas_lid,
            logical_connection_id=1,
            encrypted=False,
            inner_wire=LogiConnInnerFrame(
                frame_type=LOGI_AUTH_HANDSHAKE, auth_handshake=AuthHandshakeFrame(key_index=0, data=m1)
            ).encode(),
        )
        r2 = _exchange(sock, kcp, dec, addr, encode_mesh(DATA_TYPE_CONTROL, MiConnectFrame(logical=[lf1]).encode()))
        m2 = MiConnectFrame.decode(r2[0].payload).logical[0].inner_wire
        m3 = ap_client.handle_server_notify(LogiConnInnerFrame.decode(m2).auth_handshake.data)
        lf3 = LogiConnFrame(
            local_id=1,
            remote_id=nas_lid,
            logical_connection_id=1,
            encrypted=False,
            inner_wire=LogiConnInnerFrame(
                frame_type=LOGI_AUTH_HANDSHAKE, auth_handshake=AuthHandshakeFrame(key_index=0, data=m3)
            ).encode(),
        )
        r4 = _exchange(sock, kcp, dec, addr, encode_mesh(DATA_TYPE_CONTROL, MiConnectFrame(logical=[lf3]).encode()))
        m4 = MiConnectFrame.decode(r4[0].payload).logical[0].inner_wire
        auth_res = ap_client.handle_server_finished(LogiConnInnerFrame.decode(m4).auth_handshake.data)
        cipher = ConnectionCipher(auth_res.session_key)

        # Send NetworkingSync using standard DATA_TYPE_ENCRYPTED_PAYLOAD (0x21)
        net_env = build_networking_sync(
            build_trusted_device_info(
                device_name="tetaphone",
                device_digest=phone_digest,
                account_uid=uid,
                kcp_port=40000,
                host_ip="127.0.0.1",
                uni_did="uni-phone",
            )
        )
        wire = pack_logical_payload(DATA_TYPE_ENCRYPTED_PAYLOAD, nas_lid, b"\x00" + net_env, encrypt_fn=cipher.encrypt)
        replies = _exchange(sock, kcp, dec, addr, encode_mesh(DATA_TYPE_ENCRYPTED_PAYLOAD, wire))
        assert replies[0].raw_control == 0x21 and replies[0].data_type == DATA_TYPE_ENCRYPTED_PAYLOAD
        _dest, plain, enc = unpack_logical_payload(
            DATA_TYPE_ENCRYPTED_PAYLOAD,
            replies[0].payload,
            expected_destination_id=1,
            decrypt_fn=cipher.decrypt,
        )
        assert enc is True
        from hypervault_engine.framing import unwrap_networking_payload
        prefix, pb_reply = unwrap_networking_payload(plain)
        assert prefix == b"\x00"
        kind, meta = parse_networking_envelope(pb_reply)
        assert kind == 2 and meta is not None and meta.device_name == "HV-Ascii"
    finally:
        sock.close()
        server.stop()


def test_udp_server_deduplicates_same_device_on_reconnect_port(tmp_path) -> None:
    """Reconnecting from a new UDP port must evict the idle old session and keep 1 peer summary."""
    from cryptography import x509

    uid = "100009998"
    ca_cert, ca_key = _make_shared_ca()
    ca_pem = ca_cert.public_bytes(serialization.Encoding.PEM)
    nas_digest = b"\x77" * 32
    nas_der, nas_key = make_leaf_with_ca(ca_cert, ca_key, uid, nas_digest, 20)
    ident = DeviceIdentity(
        root=tmp_path / "id_dedup",
        device_digest=nas_digest,
        uni_did="uni-nas-dedup",
        private_key=nas_key,
        cert2_pem=ca_pem,
        cert3_pem=x509.load_der_x509_certificate(nas_der).public_bytes(serialization.Encoding.PEM),
    )
    storage = StorageAdapter(account_root=tmp_path / "bk_dedup", smb_user="hv", smb_password="pw", smb_port=1446)
    server = HyperVaultUdpServer(
        host_ip="127.0.0.1",
        kcp_port=0,
        user_id=uid,
        identity=ident,
        display_name="HV-Dedup",
        storage=storage,
    )
    server.start()
    sock1 = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
    sock2 = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
    sock1.bind(("127.0.0.1", 0))
    sock2.bind(("127.0.0.1", 0))
    sock1.setblocking(False)
    sock2.setblocking(False)
    try:
        addr = ("127.0.0.1", server.kcp_port)

        def _sync(s: socket.socket) -> tuple[KcpSession, MeshDecoder]:
            kcp = KcpSession(conv=KCP_CONV)
            dec = MeshDecoder()
            sync_req = MiConnectFrame(
                version=0,
                physical=PhysConnFrame(
                    connection_id=91,
                    frame_type=PHYS_SYNC_REQ,
                    sync_request=SyncRequest(
                        timestamp_ms=int(time.time() * 1000),
                        device=DeviceInfo(
                            device_id=b"E76B6C32",
                            has_account=True,
                            account_id=b"61D5",
                            device_type=1,
                            name="tetaphone",
                            os_version="OS4.0",
                        ),
                        peer_connection_id=91,
                    ),
                ),
            )
            frames = _exchange(s, kcp, dec, addr, encode_mesh(DATA_TYPE_PHYSICAL, sync_req.encode()))
            assert frames[0].raw_control == 0x09
            return kcp, dec

        kcp1, dec1 = _sync(sock1)
        phone_digest = b"\x88" * 32
        phone_der, phone_key = make_leaf_with_ca(ca_cert, ca_key, uid, phone_digest, 1)
        ap_client = AccountPairClient(
            user_id=uid, cert3_der=phone_der, private_key=phone_key, intermediates=[ca_cert]
        )
        sync_info = SyncInfo(service_name=NETWORKING_SERVICE_NAME, uid_feature_wire=build_uid_feature(uid))
        lf_sync = LogiConnFrame(
            local_id=1,
            remote_id=0,
            logical_connection_id=1,
            encrypted=False,
            inner_wire=LogiConnInnerFrame(frame_type=LOGI_SYNC_INFO, sync_info_wire=sync_info.encode()).encode(),
        )
        r = _exchange(sock1, kcp1, dec1, addr, encode_mesh(DATA_TYPE_LOGICAL, MiConnectFrame(logical=[lf_sync]).encode()))
        nas_lid = MiConnectFrame.decode(r[0].payload).logical[0].local_id
        m1 = ap_client.start()
        lf1 = LogiConnFrame(
            local_id=1,
            remote_id=nas_lid,
            logical_connection_id=1,
            encrypted=False,
            inner_wire=LogiConnInnerFrame(
                frame_type=LOGI_AUTH_HANDSHAKE, auth_handshake=AuthHandshakeFrame(key_index=0, data=m1)
            ).encode(),
        )
        r2 = _exchange(sock1, kcp1, dec1, addr, encode_mesh(DATA_TYPE_LOGICAL, MiConnectFrame(logical=[lf1]).encode()))
        m3 = ap_client.handle_server_notify(
            LogiConnInnerFrame.decode(MiConnectFrame.decode(r2[0].payload).logical[0].inner_wire).auth_handshake.data
        )
        lf3 = LogiConnFrame(
            local_id=1,
            remote_id=nas_lid,
            logical_connection_id=1,
            encrypted=False,
            inner_wire=LogiConnInnerFrame(
                frame_type=LOGI_AUTH_HANDSHAKE, auth_handshake=AuthHandshakeFrame(key_index=0, data=m3)
            ).encode(),
        )
        r4 = _exchange(sock1, kcp1, dec1, addr, encode_mesh(DATA_TYPE_LOGICAL, MiConnectFrame(logical=[lf3]).encode()))
        ap_client.handle_server_finished(
            LogiConnInnerFrame.decode(MiConnectFrame.decode(r4[0].payload).logical[0].inner_wire).auth_handshake.data
        )
        assert len(server.peer_summaries()) == 1 and server.peer_summaries()[0]["authenticated"] is True

        # Reconnect same device from sock2 without disconnecting sock1
        _sync(sock2)
        summaries = server.peer_summaries()
        assert len(summaries) == 1
        assert summaries[0]["port"] == sock2.getsockname()[1]
        assert summaries[0]["deviceId"] == "e76b6c32"
    finally:
        sock1.close()
        sock2.close()
        server.stop()


def test_peer_not_expired_during_active_dfs_and_screen_off_heartbeat(tmp_path) -> None:
    """Authenticated peers get >=3600s screen-off timeout, active DFS/SMB keepalive prevents expiry, and 0 disables expiry."""
    from types import SimpleNamespace
    from cryptography import x509
    from hypervault_engine.kcp import CMD_PUSH, KCP_HEADER
    from hypervault_engine.udp_server import LogicalSession, PeerState

    uid = "100009997"
    ca_cert, ca_key = _make_shared_ca()
    ca_pem = ca_cert.public_bytes(serialization.Encoding.PEM)
    nas_digest = b"\x99" * 32
    nas_der, nas_key = make_leaf_with_ca(ca_cert, ca_key, uid, nas_digest, 20)
    ident = DeviceIdentity(
        root=tmp_path / "id_timeout",
        device_digest=nas_digest,
        uni_did="uni-nas-timeout",
        private_key=nas_key,
        cert2_pem=ca_pem,
        cert3_pem=x509.load_der_x509_certificate(nas_der).public_bytes(serialization.Encoding.PEM),
    )
    storage = StorageAdapter(account_root=tmp_path / "bk_timeout", smb_user="hv", smb_password="pw", smb_port=1446)
    events = []
    server = HyperVaultUdpServer(
        host_ip="127.0.0.1",
        kcp_port=0,
        user_id=uid,
        identity=ident,
        display_name="HV-Timeout",
        storage=storage,
        on_event=lambda ev, data: events.append((ev, data)),
    )
    assert server._auth_idle_timeout >= 3600.0

    # 1. Stale sn>0 PUSH from unknown port must drop silently without emitting peer_started
    stale_pkt = KCP_HEADER.pack(KCP_CONV, CMD_PUSH, 0, 16, 1, 34, 0, 4) + b"\x01\x02\x03\x04"
    server._process_datagram(("192.168.8.184", 59834), stale_pkt)
    assert not any(ev == "peer_started" for ev, _ in events)
    assert any(ev == "kcp_stale_session_dropped" for ev, _ in events)
    assert server.peer_summaries() == []

    # 2. Active DFS endpoint keeps peer alive even if control channel last_seen exceeded _auth_idle_timeout
    now = time.time()
    stopped = []
    fake_ep = SimpleNamespace(last_activity=now - 5.0, stop=lambda: stopped.append(True))
    peer = PeerState(addr=("192.168.8.184", 40001), peer_conn_id=10, authenticated=True, last_seen=now - 3700.0)
    peer.logical[1] = LogicalSession(local_id=1, remote_id=1, logical_conn_id=1, dfs_endpoint=fake_ep)  # type: ignore[arg-type]
    server._peers[peer.addr] = peer
    with server._lock:
        expired = server._prune_stale_peers_locked(now)
    assert expired == []
    assert not stopped
    assert peer.addr in server._peers

    # 3. SMB keepalive touch_peers_by_ip renews last_seen and prevents expiry
    fake_ep.last_activity = now - 3700.0
    assert server.touch_peers_by_ip(["192.168.8.184"]) == 1
    with server._lock:
        expired = server._prune_stale_peers_locked(now)
    assert expired == []

    # 4. auth_idle_timeout=0 disables expiry for authenticated peers while unauthenticated still expire
    peer.last_seen = now - 100000.0
    fake_ep.last_activity = now - 100000.0
    unauth = PeerState(addr=("192.168.8.199", 40002), peer_conn_id=0, authenticated=False, last_seen=now - 30.0)
    server._peers[unauth.addr] = unauth
    server.update_protocol_settings(auth_idle_timeout=0.0)
    with server._lock:
        expired = server._prune_stale_peers_locked(now)
    assert expired == ["192.168.8.199"]
    assert peer.addr in server._peers
    assert unauth.addr not in server._peers

    # 5. Once timeout is restored and both control channel and DFS are idle past timeout, peer is pruned cleanly
    server.update_protocol_settings(auth_idle_timeout=3600.0)
    with server._lock:
        expired = server._prune_stale_peers_locked(now)
    assert expired == ["192.168.8.184"]
    assert stopped == [True]
    assert peer.addr not in server._peers
