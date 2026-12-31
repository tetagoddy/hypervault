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
        flat_layout=False,
    )
    info = adapter.path_info("54efc73974a2", "Xiaomi 17 Pro Max")[0]
    assert info.disk_name == "XiaomiStorage"
    assert "Xiaomi 17 Pro Max--54efc73974a2" in info.absolute_path

    # Create finalized backup with 'end' marker -> deletion must be refused
    snap = acct_root / "backups/devices/Xiaomi 17 Pro Max--54efc73974a2/.AllBackup/20261230_100000"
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


def test_storage_adapter_extra_shares(tmp_path):
    acct_root = tmp_path / "acct"
    adapter = StorageAdapter(
        account_root=acct_root,
        smb_user="hv",
        smb_password="pw",
        smb_port=1446,
        extra_shares=["XiaomiStorage", "Shared", "Shared", "  "],
    )
    info = adapter.samba_info()
    assert info.samba_root == "XiaomiStorage"
    assert info.samba_root_list == ("XiaomiStorage", "Shared")


def test_legacy_dot_devices_auto_migrates_to_devices(tmp_path):
    acct_root = tmp_path / "acct"
    legacy_snap = acct_root / "backups/.devices/Xiaomi 17 Pro Max--aabbccddeeff/.AllBackup/20261230_100000"
    legacy_snap.mkdir(parents=True)
    (legacy_snap / "descript.xml").write_text("<MIUI-backup/>", encoding="utf-8")
    (legacy_snap / "end").write_text("", encoding="utf-8")

    adapter = StorageAdapter(
        account_root=acct_root,
        smb_user="hv",
        smb_password="pw",
        smb_port=1446,
    )
    assert not (acct_root / "backups/.devices").exists()
    migrated = acct_root / "backups/devices/Xiaomi 17 Pro Max--aabbccddeeff/.AllBackup/20261230_100000/end"
    assert migrated.is_file()
    info = adapter.path_info("aabbccddeeff", "Xiaomi 17 Pro Max")[0]
    assert info.absolute_path.startswith("/XiaomiStorage/backups/devices/")


def test_legacy_dot_devices_migrates_when_devices_is_empty(tmp_path):
    acct_root = tmp_path / "acct"
    legacy_snap = acct_root / "backups/.devices/Phone--aabbccddeeff/.AllBackup/snap1"
    legacy_snap.mkdir(parents=True)
    (legacy_snap / "end").write_text("", encoding="utf-8")
    empty_devices = acct_root / "backups/devices"
    empty_devices.mkdir(parents=True)

    StorageAdapter(account_root=acct_root, smb_user="hv", smb_password="pw", smb_port=1446)
    assert not (acct_root / "backups/.devices").exists()
    assert (acct_root / "backups/devices/Phone--aabbccddeeff/.AllBackup/snap1/end").is_file()


def test_remove_metadata_user_folders_files_and_container_guards(tmp_path):
    acct_root = tmp_path / "acct"
    outside = tmp_path / "outside"
    outside.mkdir()
    (outside / "keep.txt").write_text("secret", encoding="utf-8")

    adapter = StorageAdapter(account_root=acct_root, smb_user="hv", smb_password="pw", smb_port=1446)
    dev_rel = "backups/devices/Xiaomi 17 Pro Max--54efc73974a2"
    dev_dir = acct_root / dev_rel
    dev_dir.mkdir(parents=True)

    # Empty user folder delete -> moved to unified .hypervault-trash/ + idempotent retry
    empty_dir = dev_dir / "test"
    empty_dir.mkdir()
    assert adapter.remove_metadata("AAAA0001", f"/XiaomiStorage/{dev_rel}/test") == 0
    assert not empty_dir.exists()
    assert adapter.remove_metadata("AAAA0001", f"/XiaomiStorage/{dev_rel}/test") == 0
    trash_metas = list((acct_root / ".hypervault-trash").glob("*/meta.json"))
    assert len(trash_metas) == 1
    meta = json.loads(trash_metas[0].read_text(encoding="utf-8"))
    assert meta["kind"] == "drive" and meta["source"] == "phone" and meta["snapshotName"] == "test" and meta["isDir"] is True

    # Non-empty nested user folder containing read-only file -> moved to trash cleanly
    nested = dev_dir / "文档" / "sub"
    nested.mkdir(parents=True)
    ro_file = nested / "file.txt"
    ro_file.write_text("hello", encoding="utf-8")
    os.chmod(ro_file, 0o444)
    assert adapter.remove_metadata("AAAA0001", f"/XiaomiStorage/{dev_rel}/文档") == 0
    assert not (dev_dir / "文档").exists()

    # Direct user file delete -> moved to trash
    note = dev_dir / "note.txt"
    note.write_text("note", encoding="utf-8")
    assert adapter.remove_metadata("AAAA0001", f"/XiaomiStorage/{dev_rel}/note.txt") == 0
    assert not note.exists()
    assert len(list((acct_root / ".hypervault-trash").glob("*/meta.json"))) == 3

    # Setup finished backup snapshot (with nested subdir) + incomplete snapshot + hidden entry
    snap = dev_dir / ".AllBackup" / "20261230_100000"
    (snap / "sub").mkdir(parents=True)
    (snap / "end").write_text("", encoding="utf-8")
    (snap / "descript.xml").write_text("<MIUI-backup/>", encoding="utf-8")
    app_bk = dev_dir / ".AppBackup"
    app_bk.mkdir(parents=True)
    incomplete = dev_dir / ".AllBackup" / "20261230_incomplete"
    incomplete.mkdir(parents=True)
    (incomplete / "partial.bak").write_bytes(b"abc")
    hidden = dev_dir / ".hv-upload-x.tmp"
    hidden.write_text("tmp", encoding="utf-8")

    # Refuse roots, containers, hidden entries, finished snapshots and nested subdirs inside them
    for refused in (
        "/XiaomiStorage/backups",
        "/XiaomiStorage/backups/devices",
        f"/XiaomiStorage/{dev_rel}",
        f"/XiaomiStorage/{dev_rel}/.AllBackup",
        f"/XiaomiStorage/{dev_rel}/.AppBackup",
        f"/XiaomiStorage/{dev_rel}/.hv-upload-x.tmp",
        f"/XiaomiStorage/{dev_rel}/.AllBackup/20261230_100000",
        f"/XiaomiStorage/{dev_rel}/.AllBackup/20261230_100000/sub",
    ):
        with pytest.raises(ValueError):
            adapter.remove_metadata("AAAA0001", refused)
    assert (snap / "end").is_file()
    assert (snap / "sub").is_dir()
    assert hidden.is_file()

    # Permit removing incomplete snapshot directory (no 'end')
    assert adapter.remove_metadata("AAAA0001", f"/XiaomiStorage/{dev_rel}/.AllBackup/20261230_incomplete") == 0
    assert not incomplete.exists()

    # Refuse symlink inside user folder pointing to .AllBackup or outside account root
    sym_ab = dev_dir / "link_ab"
    sym_ab.symlink_to(dev_dir / ".AllBackup")
    sym_out = dev_dir / "link_out"
    sym_out.symlink_to(outside)
    with pytest.raises(ValueError, match="symlink"):
        adapter.remove_metadata("AAAA0001", f"/XiaomiStorage/{dev_rel}/link_ab")
    with pytest.raises(ValueError, match="symlink"):
        adapter.remove_metadata("AAAA0001", f"/XiaomiStorage/{dev_rel}/link_out")
    assert (outside / "keep.txt").is_file()
    assert (snap / "end").is_file()


def test_flat_layout_bridge_and_trash_guards(tmp_path):
    acct_root = tmp_path / "storage"
    outside = tmp_path / "outside"
    outside.mkdir()
    (outside / "stay.txt").write_text("safe", encoding="utf-8")

    adapter = StorageAdapter(account_root=acct_root, smb_user="hv", smb_password="pw", smb_port=1446)
    info = adapter.path_info("54efc73974a2", "Xiaomi 17 Pro Max")[0]
    assert info.absolute_path == "/XiaomiStorage"
    assert (acct_root / "backups" / "AllBackup").is_dir()
    assert (acct_root / "backups" / "AppBackup").is_dir()
    assert (acct_root / ".AllBackup").is_symlink()
    assert (acct_root / ".AppBackup").is_symlink()

    # Allowlisted .AllBackup symlink resolves into backups/AllBackup
    snap = acct_root / "backups" / "AllBackup" / "20261231_120000"
    snap.mkdir(parents=True)
    (snap / "descript.xml").write_text("<MIUI-backup/>", encoding="utf-8")
    (snap / "end").write_text("", encoding="utf-8")
    assert adapter.exists("AAAA0001", "/XiaomiStorage/.AllBackup/20261231_120000/end") is True

    # Finished backup & container dirs refused via both .AllBackup and backups/AllBackup
    for refused in (
        "/XiaomiStorage/backups",
        "/XiaomiStorage/backups/AllBackup",
        "/XiaomiStorage/backups/AppBackup",
        "/XiaomiStorage/.AllBackup",
        "/XiaomiStorage/.AppBackup",
        "/XiaomiStorage/.AllBackup/20261231_120000",
        "/XiaomiStorage/backups/AllBackup/20261231_120000",
        "/XiaomiStorage/.hypervault-trash",
    ):
        with pytest.raises(ValueError):
            adapter.remove_metadata("AAAA0001", refused)
    assert (snap / "end").is_file()

    # Regular flat user folder moves O(1) into .hypervault-trash/
    docs = acct_root / "文档"
    docs.mkdir()
    (docs / "a.txt").write_text("hello", encoding="utf-8")
    assert adapter.remove_metadata("AAAA0001", "/XiaomiStorage/文档") == 0
    assert not docs.exists()
    metas = list((acct_root / ".hypervault-trash").glob("*/meta.json"))
    assert len(metas) == 1
    meta = json.loads(metas[0].read_text(encoding="utf-8"))
    assert meta["originalRelPath"] == "文档" and meta["sizeBytes"] == 5 and meta["isDir"] is True

    # Non-allowlisted symlink still rejected
    evil = acct_root / "evil_link"
    evil.symlink_to(outside)
    with pytest.raises(ValueError, match="symlink"):
        adapter.remove_metadata("AAAA0001", "/XiaomiStorage/evil_link")
    assert (outside / "stay.txt").is_file()
