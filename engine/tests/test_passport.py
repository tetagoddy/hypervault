"""Unit tests for Layer 1 Xiaomi Passport helpers and session encryption."""

from __future__ import annotations

import base64
import hashlib
import threading
import time
from unittest.mock import patch

import pytest

from hypervault_engine.ipc import EngineController
from hypervault_engine.passport import (
    PassportCancelled,
    PassportError,
    PassportSession,
    QrLoginChallenge,
    build_refresh_cookie_header,
    build_sts_url,
    compute_client_sign,
    decrypt_session_blob,
    encrypt_session_blob,
    extract_service_token,
    generate_device_id,
    load_encrypted_session,
    load_or_create_master_key,
    parse_passport_json,
    save_encrypted_session,
    strip_json_prefix,
)


def test_strip_prefix_and_parse_json():
    raw = '&&&START&&&{"code":0,"location":"https://account.xiaomi.com/sts","nonce":123}'
    assert strip_json_prefix(raw).startswith("{")
    obj = parse_passport_json(raw)
    assert obj["code"] == 0
    assert obj["nonce"] == 123


def test_client_sign_and_sts_url():
    sign = compute_client_sign("999", "abc==")
    expected = base64.b64encode(hashlib.sha1(b"nonce=999&abc==").digest()).decode("ascii")
    assert sign == expected
    url = build_sts_url("https://sts-idm.api.io.mi.com/sts?foo=1", "999", "abc==")
    assert "clientSign=" in url
    assert "_userIdNeedEncrypt=true" in url
    assert "foo=1" in url


def test_refresh_cookie_header_contains_udev_id():
    hdr = build_refresh_cookie_header("123456", "cuser1", "ptok", "dev_0123456789abcdef")
    assert "passToken=ptok" in hdr
    assert "userId=123456" in hdr
    assert "uDevId=" in hdr
    assert "locale=zh_CN" in hdr


def test_extract_service_token_priority():
    cookies = [
        "serviceToken=fallback; Path=/",
        "miconnect_serviceToken=secondary; HttpOnly",
        "cuser_serviceToken=primary; Secure",
    ]
    assert extract_service_token(cookies, "cuser") == "primary"
    assert extract_service_token(cookies[:2], "cuser") == "secondary"
    assert extract_service_token(cookies[:1], "cuser") == "fallback"


def test_encrypted_session_roundtrip(tmp_path):
    key = load_or_create_master_key(tmp_path / "master.key")
    assert len(key) == 32
    sess = PassportSession(
        user_id="100009999",
        c_user_id="c_enc_id",
        pass_token="pt_secret",
        ssecurity=base64.b64encode(b"0123456789abcdef").decode(),
        service_token="svc_tok",
        device_id=generate_device_id(),
        obtained_at=int(time.time()),
    )
    blob = encrypt_session_blob(sess, key)
    assert b"pt_secret" not in blob
    restored = decrypt_session_blob(blob, key)
    assert restored == sess

    save_encrypted_session(tmp_path / "session.enc", sess, key)
    assert load_encrypted_session(tmp_path / "session.enc", key) == sess

    tampered = bytearray(blob)
    tampered[-1] ^= 0xFF
    with pytest.raises(PassportError):
        decrypt_session_blob(bytes(tampered), key)


def test_qr_cancel_and_restart_not_blocked(tmp_path):
    ctrl = EngineController(
        {
            "account_id": "acct-test",
            "data_dir": str(tmp_path / "data"),
            "backup_root": str(tmp_path / "backups"),
            "host_ip": "127.0.0.1",
        }
    )
    events = []
    ctrl.emit = lambda ev, data=None: events.append((ev, data or {}))

    gate = threading.Event()
    calls = {"n": 0}

    def fake_init(dev_id):
        calls["n"] += 1
        return QrLoginChallenge(
            qr_url=f"https://account.xiaomi.com/qr/{calls['n']}",
            login_url=f"https://account.xiaomi.com/login/{calls['n']}",
            long_poll_url="https://account.xiaomi.com/lp",
            timeout_seconds=60,
            device_id=dev_id,
        )

    def fake_wait(challenge, *, cancelled=None, **kwargs):
        gate.wait(timeout=1.0)
        if cancelled is not None and cancelled.is_set():
            raise PassportCancelled("QR login cancelled")
        raise PassportError("unexpected")

    with patch("hypervault_engine.ipc.init_qr_login", side_effect=fake_init), patch(
        "hypervault_engine.ipc.wait_for_qr_confirmation", side_effect=fake_wait
    ):
        ctrl.handle_command({"cmd": "qr_start"})
        time.sleep(0.05)
        ctrl.handle_command({"cmd": "qr_cancel"})
        ctrl.handle_command({"cmd": "qr_start"})
        time.sleep(0.05)
        ctrl.handle_command({"cmd": "qr_cancel"})
        gate.set()
        time.sleep(0.05)

    names = [e[0] for e in events]
    assert "qr_busy" not in names
    assert "qr_failed" not in names
    assert names.count("qr_challenge") == 2
    assert names.count("qr_cancelled") == 2
