"""Unit tests for Layer 6c confined storage adapter, settle-retry MD5, and FUSE routing."""

from __future__ import annotations

import hashlib
import json
import os
from unittest import mock

import pytest

from hypervault_engine.storage_adapter import StorageAdapter, normalize_dfs_path


def test_path_confinement_blocks_traversal():
    with pytest.raises(ValueError):
        normalize_dfs_path("/XiaomiStorage/../secret")
    with pytest.raises(ValueError):
        normalize_dfs_path("/OtherShare/foo")
    with pytest.raises(ValueError):
        normalize_dfs_path("/XiaomiStorage/bad\\path")
    with pytest.raises(ValueError):
        normalize_dfs_path("/XiaomiStorage/bad\x00path")


def test_device_root_restore_route_and_remove_guard(tmp_path):
    acct_root = tmp_path / "acct"
    adapter = StorageAdapter(
        account_root=acct_root,
        smb_user="hv",
        smb_password="pw",
        smb_port=1446,
    )
    info = adapter.path_info("54efc73974a2", "Xiaomi 17 Pro Max")[0]
    assert info.disk_name == "XiaomiStorage"
    assert "Xiaomi 17 Pro Max--54efc73974a2" in info.absolute_path

    # Create finalized backup with 'end' marker -> deletion must be refused
    snap = acct_root / "backups/.devices/Xiaomi 17 Pro Max--54efc73974a2/.AllBackup/20261230_100000"
    snap.mkdir(parents=True)
    (snap / "descript.xml").write_text("<MIUI-backup/>", encoding="utf-8")
    (snap / "end").write_text("", encoding="utf-8")

    rel = snap.relative_to(acct_root).as_posix()
    with pytest.raises(ValueError):
        adapter.remove_metadata("54efc73974a2", f"/XiaomiStorage/{rel}")
    with pytest.raises(ValueError):
        adapter.remove_metadata("54efc73974a2", f"/XiaomiStorage/{rel}/descript.xml")

    # Temporary descriptor may be removed
    tmp_desc = snap / ".descript_tmp.xml"
    tmp_desc.write_text("<tmp/>", encoding="utf-8")
    assert adapter.remove_metadata("54efc73974a2", f"/XiaomiStorage/{rel}/.descript_tmp.xml") == 0
    assert not tmp_desc.exists()

    # Active restore mount redirects getPathInfo and blocks remove
    restore_dir = acct_root / "backups/.restore/54efc73974a2"
    restore_dir.mkdir(parents=True)
    (acct_root / "backups/.restore/active.json").write_text(
        json.dumps({"targetDeviceId": "54efc73974a2", "taskId": "t1"}), encoding="utf-8"
    )
    rinfo = adapter.path_info("54efc73974a2", "Xiaomi 17 Pro Max")[0]
    assert rinfo.absolute_path == "/XiaomiStorage/backups/.restore/54efc73974a2"
    with pytest.raises(ValueError, match="read-only restore"):
        adapter.remove_metadata("54efc73974a2", "/XiaomiStorage/backups/.restore/54efc73974a2/descript.xml")


def test_file_md5_settle_retry_succeeds_after_transient_mutation(tmp_path):
    acct_root = tmp_path / "acct"
    adapter = StorageAdapter(
        account_root=acct_root,
        smb_user="hv",
        smb_password="pw",
        smb_port=1446,
        md5_retries=3,
        md5_retry_delay=0.01,
    )
    data = b"backup-chunk-content" * 100
    f = acct_root / "backups" / "chunk.bak.000"
    f.write_bytes(data)

    real_fstat = os.fstat
    calls = {"count": 0}

    def flaky_fstat(fd):
        st = real_fstat(fd)
        calls["count"] += 1
        # Simulate file mtime changing during the first attempt's read
        if calls["count"] == 2:
            class FakeStat:
                st_mode = st.st_mode
                st_size = st.st_size
                st_mtime_ns = st.st_mtime_ns + 1000
            return FakeStat()
        return st

    with mock.patch("os.fstat", side_effect=flaky_fstat):
        digest = adapter.file_md5("54efc73974a2", "/XiaomiStorage/backups/chunk.bak.000")
    assert digest == hashlib.md5(data).hexdigest()
    assert calls["count"] == 4  # 2 calls on failed attempt + 2 calls on retry


def test_active_restore_mount_supports_multi_target_map(tmp_path):
    acct_root = tmp_path / "acct"
    adapter = StorageAdapter(
        account_root=acct_root, smb_user="hv", smb_password="pw", smb_port=1446
    )
    d1 = acct_root / "backups/.restore/aabbccddeeff"
    d2 = acct_root / "backups/.restore/112233445566"
    d1.mkdir(parents=True)
    d2.mkdir(parents=True)
    (acct_root / "backups/.restore/active.json").write_text(
        json.dumps({"targetDeviceId": "112233445566", "targets": {"aabbccddeeff": {"taskId": "t1"}, "112233445566": {"taskId": "t2"}}}),
        encoding="utf-8",
    )
    assert adapter.path_info("aabbccddeeff")[0].absolute_path == "/XiaomiStorage/backups/.restore/aabbccddeeff"
    assert adapter.path_info("112233445566")[0].absolute_path == "/XiaomiStorage/backups/.restore/112233445566"
