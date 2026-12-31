"""Layer 6c: Confined storage adapter with active FUSE restore routing and settle-retry MD5."""

from __future__ import annotations

import hashlib
import json
import os
import re
import secrets
import shutil
import stat
import sys
import time
from pathlib import Path, PurePosixPath
from typing import Callable, List, Optional, Sequence, Tuple

from .dfs_rpc import PathInfo, SambaUserInfo

DEVICE_ROOTS = "devices"
LEGACY_DEVICE_ROOTS = ".devices"
RESTORE_ROOTS = ".restore"
TRASH_DIR_NAME = ".hypervault-trash"
FLAT_ALL_BACKUP = ("backups", "AllBackup")
FLAT_APP_BACKUP = ("backups", "AppBackup")
ALLOWED_BACKUP_ROOTS = (".AllBackup", ".AppBackup")
SHARE_NAME = "XiaomiStorage"
DEVICE_ID_RE = re.compile(r"^[0-9a-fA-F]{8,16}$")
SAFE_NAME_RE = re.compile(r"[^A-Za-z0-9_\u4e00-\u9fff-]+")
MD5_CHUNK_BYTES = 1024 * 1024  # 1 MiB


def sanitize_device_dir(market_name: str, device_id: str) -> str:
    clean_id = device_id.strip().lower()
    if not DEVICE_ID_RE.match(clean_id):
        raise ValueError("Invalid device ID")
    prefix = SAFE_NAME_RE.sub(" ", (market_name or "").strip()).strip(" -_")[:32]
    if prefix:
        return f"{prefix}--{clean_id}"
    return clean_id


def normalize_dfs_path(dfs_path: str, share_name: str = SHARE_NAME) -> Tuple[str, ...]:
    """Validates and normalizes a canonical DFS path like /XiaomiStorage/backups/..."""
    if not dfs_path or "\x00" in dfs_path or "\\" in dfs_path:
        raise ValueError("Invalid storage path")
    if not dfs_path.startswith("/"):
        raise ValueError("Expected absolute DFS path")
    parts = PurePosixPath(dfs_path).parts
    if len(parts) < 2 or parts[0] != "/" or parts[1] != share_name:
        raise ValueError("Path outside share root")
    rel = parts[2:]
    for seg in rel:
        if seg in ("", ".", ".."):
            raise ValueError("Noncanonical storage path")
    return rel


class StorageAdapter:
    """Maps DFS virtual paths strictly inside an account's isolated backup directory."""

    def __init__(
        self,
        *,
        account_root: Path,
        smb_user: str,
        smb_password: str,
        smb_port: int,
        share_name: str = SHARE_NAME,
        extra_shares: Sequence[str] = (),
        md5_retries: int = 3,
        md5_retry_delay: float = 0.3,
        flat_layout: Optional[bool] = None,
    ) -> None:
        self.account_root = account_root.resolve()
        self.backups_dir = self.account_root / "backups"
        self.share_name = share_name
        dedup_extra: List[str] = []
        seen = {self.share_name}
        for s in extra_shares:
            cleaned = str(s).strip()
            if cleaned and cleaned not in seen:
                seen.add(cleaned)
                dedup_extra.append(cleaned)
        self._extra_shares = tuple(dedup_extra)
        self._smb_user = smb_user
        self._smb_password = smb_password
        self._smb_port = smb_port
        self._md5_retries = max(1, md5_retries)
        self._md5_retry_delay = max(0.0, md5_retry_delay)
        self.backups_dir.mkdir(parents=True, exist_ok=True)
        legacy_dir = self.backups_dir / LEGACY_DEVICE_ROOTS
        devices_dir = self.backups_dir / DEVICE_ROOTS
        if legacy_dir.is_dir() and not legacy_dir.is_symlink():
            if devices_dir.is_dir() and not devices_dir.is_symlink():
                try:
                    if not any(devices_dir.iterdir()):
                        devices_dir.rmdir()
                except OSError:
                    pass
            if not devices_dir.exists():
                try:
                    legacy_dir.rename(devices_dir)
                except OSError:
                    pass

        has_legacy_devices = False
        if devices_dir.is_dir() and not devices_dir.is_symlink():
            try:
                has_legacy_devices = any(
                    e.is_dir() and not e.name.startswith(".") for e in devices_dir.iterdir()
                )
            except OSError:
                has_legacy_devices = False

        if flat_layout is None:
            self._legacy_devices_mode = has_legacy_devices
        else:
            self._legacy_devices_mode = not bool(flat_layout)

        if self._legacy_devices_mode:
            devices_dir.mkdir(parents=True, exist_ok=True)
        else:
            self._ensure_flat_bridge()

    def _ensure_flat_bridge(self) -> None:
        all_dir = self.account_root.joinpath(*FLAT_ALL_BACKUP)
        app_dir = self.account_root.joinpath(*FLAT_APP_BACKUP)
        all_dir.mkdir(parents=True, exist_ok=True)
        app_dir.mkdir(parents=True, exist_ok=True)
        for dot_name, target_rel in (
            (".AllBackup", "backups/AllBackup"),
            (".AppBackup", "backups/AppBackup"),
        ):
            link_path = self.account_root / dot_name
            if link_path.is_symlink():
                continue
            if link_path.is_dir():
                try:
                    if not any(link_path.iterdir()):
                        link_path.rmdir()
                except OSError:
                    continue
            if not link_path.exists() and not link_path.is_symlink():
                try:
                    link_path.symlink_to(target_rel)
                except OSError:
                    pass

    def update_smb(self, user: str, password: str, port: int) -> None:
        self._smb_user = user
        self._smb_password = password
        self._smb_port = port

    def samba_info(self) -> SambaUserInfo:
        return SambaUserInfo(
            user_name=self._smb_user,
            password=self._smb_password,
            port=self._smb_port,
            samba_root=self.share_name,
            samba_root_list=(self.share_name, *self._extra_shares),
        )

    def _active_restore_mount(self, device_id: str) -> Optional[Path]:
        pointer = self.backups_dir / RESTORE_ROOTS / "active.json"
        if not pointer.is_file() or pointer.is_symlink():
            return None
        try:
            data = json.loads(pointer.read_text(encoding="utf-8"))
        except Exception:
            return None
        norm_id = device_id.lower()
        matched = False
        targets = data.get("targets")
        if isinstance(targets, dict) and norm_id in {k.lower() for k in targets.keys()}:
            matched = True
        elif str(data.get("targetDeviceId", "")).lower() == norm_id:
            matched = True
        if not matched:
            return None
        mount_dir = self.backups_dir / RESTORE_ROOTS / norm_id
        if mount_dir.is_dir():
            return mount_dir
        return None

    def ensure_device_root(self, device_id: str, market_name: str = "") -> Path:
        devices_root = self.backups_dir / DEVICE_ROOTS
        devices_root.mkdir(parents=True, exist_ok=True)
        norm_id = device_id.strip().lower()
        if not DEVICE_ID_RE.match(norm_id):
            raise ValueError("Invalid device ID")
        # Reuse existing directory for the same device ID
        for entry in devices_root.iterdir():
            if entry.is_dir() and not entry.is_symlink():
                if entry.name.lower() == norm_id or entry.name.lower().endswith(f"--{norm_id}"):
                    return entry
        target = devices_root / sanitize_device_dir(market_name, norm_id)
        target.mkdir(parents=True, exist_ok=True)
        return target

    def _is_allowlisted_backup_symlink(self, cur: Path) -> bool:
        expected = {
            self.account_root / ".AllBackup": self.account_root.joinpath(*FLAT_ALL_BACKUP).resolve(strict=False),
            self.account_root / ".AppBackup": self.account_root.joinpath(*FLAT_APP_BACKUP).resolve(strict=False),
        }
        want = expected.get(cur)
        if want is None:
            return False
        try:
            return cur.resolve(strict=False) == want
        except OSError:
            return False

    def _resolve_confined(self, dfs_path: str) -> Tuple[Path, Tuple[str, ...], bool]:
        rel = normalize_dfs_path(dfs_path, self.share_name)
        candidate = self.account_root.joinpath(*rel)
        # Check every existing prefix component to prevent symlink escape
        cur = self.account_root
        for seg in rel:
            cur = cur / seg
            if cur.is_symlink() and not self._is_allowlisted_backup_symlink(cur):
                raise ValueError("Storage symlink escape rejected")
        resolved = candidate.resolve(strict=False)
        try:
            resolved.relative_to(self.account_root)
        except ValueError as exc:
            raise ValueError("Path outside account storage") from exc
        is_restore = len(rel) >= 2 and rel[0] == "backups" and rel[1] == RESTORE_ROOTS
        return resolved, rel, is_restore

    def path_info(self, peer_device_id: str, market_name: str = "") -> List[PathInfo]:
        usage = shutil.disk_usage(self.backups_dir)
        restore_mount = self._active_restore_mount(peer_device_id)
        if restore_mount is not None:
            rel_posix = restore_mount.relative_to(self.account_root).as_posix()
            dfs_path = f"/{self.share_name}/{rel_posix}"
        elif self._legacy_devices_mode:
            dev_root = self.ensure_device_root(peer_device_id, market_name)
            rel_posix = dev_root.relative_to(self.account_root).as_posix()
            dfs_path = f"/{self.share_name}/{rel_posix}"
        else:
            norm_id = peer_device_id.strip().lower()
            if not DEVICE_ID_RE.match(norm_id):
                raise ValueError("Invalid device ID")
            self._ensure_flat_bridge()
            dfs_path = f"/{self.share_name}"
        return [
            PathInfo(
                kind=0,
                disk_name=self.share_name,
                absolute_path=dfs_path,
                total_size=usage.total,
                available_size=usage.free,
            )
        ]

    def exists(self, _peer_device_id: str, dfs_path: str) -> bool:
        target, _rel, _is_restore = self._resolve_confined(dfs_path)
        return target.exists()

    @staticmethod
    def _contains_end_marker(path: Path) -> bool:
        if (path / "end").exists():
            return True
        for _root, dirs, files in os.walk(path, followlinks=False):
            if "end" in files or "end" in dirs:
                return True
        return False

    @staticmethod
    def _safe_rmtree(path: Path) -> None:
        root_resolved = path.resolve(strict=False)

        def _handle_err(func, err_path, exc) -> None:
            if not isinstance(exc, PermissionError):
                raise exc
            if os.path.islink(err_path):
                raise exc
            try:
                Path(err_path).resolve(strict=False).relative_to(root_resolved)
            except ValueError:
                raise exc
            mode = 0o700 if os.path.isdir(err_path) else 0o600
            os.chmod(err_path, mode)
            func(err_path)

        if sys.version_info >= (3, 12):
            shutil.rmtree(path, onexc=_handle_err)
        else:
            def _onerror(func, err_path, exc_info):
                _handle_err(func, err_path, exc_info[1])

            shutil.rmtree(path, onerror=_onerror)

    @staticmethod
    def _dir_or_file_size(path: Path) -> int:
        if path.is_symlink():
            return 0
        if not path.is_dir():
            try:
                return path.stat().st_size
            except OSError:
                return 0
        total = 0
        for root, _dirs, files in os.walk(path, followlinks=False):
            for fn in files:
                fp = os.path.join(root, fn)
                try:
                    if not os.path.islink(fp):
                        total += os.path.getsize(fp)
                except OSError:
                    pass
        return total

    def _move_to_trash(self, target: Path, device_label: str, orig_rel: str) -> None:
        trash_id = secrets.token_hex(8)
        trash_dir = self.account_root / TRASH_DIR_NAME / trash_id
        trash_dir.mkdir(parents=True, exist_ok=True)
        payload = trash_dir / "payload"
        is_dir = target.is_dir()
        size_bytes = self._dir_or_file_size(target)
        try:
            os.rename(target, payload)
        except OSError:
            shutil.rmtree(trash_dir, ignore_errors=True)
            raise
        meta = {
            "id": trash_id,
            "accountId": "",
            "kind": "drive",
            "source": "phone",
            "isDir": is_dir,
            "deviceName": device_label,
            "snapshotName": target.name,
            "originalPath": str(target),
            "originalRelPath": orig_rel,
            "trashPath": str(payload),
            "sizeBytes": size_bytes,
            "deletedAt": time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime()),
        }
        tmp_meta = trash_dir / "meta.json.tmp"
        final_meta = trash_dir / "meta.json"
        tmp_meta.write_text(json.dumps(meta, indent=2, ensure_ascii=False), encoding="utf-8")
        try:
            os.chmod(tmp_meta, 0o600)
        except OSError:
            pass
        os.replace(tmp_meta, final_meta)

    def _remove_backup_zone(self, target: Path, snap_dir: Path) -> int:
        if not target.exists():
            return 0
        if target.is_dir():
            if (snap_dir / "end").exists() or self._contains_end_marker(target):
                raise ValueError("Cannot remove a finished backup snapshot")
            self._safe_rmtree(target)
            return 0
        allowed_files = {".descript_tmp.xml", "restoring"}
        is_backup_meta = target.name in allowed_files or target.name == "descript.xml"
        if not is_backup_meta:
            raise ValueError("Unexpected backup metadata path")
        if target.name == "descript.xml" and ((target.parent / "end").exists() or (snap_dir / "end").exists()):
            raise ValueError("Cannot replace a finished backup descriptor")
        target.unlink()
        return 0

    def remove_metadata(self, _peer_device_id: str, dfs_path: str) -> int:
        target, rel, is_restore = self._resolve_confined(dfs_path)
        if is_restore:
            raise ValueError("Cannot modify read-only restore mount")
        if len(rel) == 0:
            raise ValueError("Cannot remove root or protected storage directory")

        top = rel[0]
        # Flat backup symlink paths: /.AllBackup/<snap>/... or /.AppBackup/<snap>/...
        if top in ALLOWED_BACKUP_ROOTS:
            if len(rel) == 1:
                raise ValueError("Cannot remove backup container directory")
            snap_dir = self.account_root.joinpath("backups", top[1:], rel[1])
            return self._remove_backup_zone(target, snap_dir)

        # Paths under /backups/... (both flat AllBackup/AppBackup and legacy devices/<Device>/...)
        if top == "backups":
            if len(rel) == 1:
                raise ValueError("Cannot remove backup container directory")
            sub = rel[1]
            if sub in (DEVICE_ROOTS, LEGACY_DEVICE_ROOTS):
                if len(rel) < 4:
                    raise ValueError("Cannot remove root or protected storage directory")
                top_entry = rel[3]
                if top_entry in ALLOWED_BACKUP_ROOTS:
                    if len(rel) == 4:
                        raise ValueError("Cannot remove backup container directory")
                    snap_dir = self.account_root.joinpath(*rel[:5])
                    return self._remove_backup_zone(target, snap_dir)
                if top_entry.startswith("."):
                    raise ValueError("Cannot remove protected hidden system entry")
                if not target.exists():
                    return 0
                dev_label = rel[2].split("--", 1)[0] if "--" in rel[2] else rel[2]
                self._move_to_trash(target, dev_label, "/".join(rel[3:]))
                return 0
            if sub in ("AllBackup", "AppBackup"):
                if len(rel) == 2:
                    raise ValueError("Cannot remove backup container directory")
                snap_dir = self.account_root.joinpath(*rel[:3])
                return self._remove_backup_zone(target, snap_dir)
            raise ValueError("Cannot remove root or protected storage directory")

        # Root-level hidden system entries (.hypervault-trash, .hv-upload-*, etc.)
        if top.startswith("."):
            raise ValueError("Cannot remove protected hidden system entry")

        # Flat regular user Smart Storage folders and files -> O(1) move to unified recycle bin
        if not target.exists():
            return 0
        self._move_to_trash(target, "智能存储", "/".join(rel))
        return 0

    def file_md5(self, _peer_device_id: str, dfs_path: str) -> str:
        target, _rel, _is_restore = self._resolve_confined(dfs_path)
        flags = os.O_RDONLY
        if hasattr(os, "O_NOFOLLOW"):
            flags |= os.O_NOFOLLOW
        if hasattr(os, "O_BINARY"):
            flags |= os.O_BINARY

        last_err: Optional[Exception] = None
        for attempt in range(self._md5_retries):
            try:
                fd = os.open(str(target), flags)
                try:
                    st_before = os.fstat(fd)
                    if not stat.S_ISREG(st_before.st_mode):
                        raise ValueError("Checksum target is not a regular file")
                    h = hashlib.md5()
                    while True:
                        chunk = os.read(fd, MD5_CHUNK_BYTES)
                        if not chunk:
                            break
                        h.update(chunk)
                    st_after = os.fstat(fd)
                finally:
                    os.close(fd)

                if (st_before.st_size, st_before.st_mtime_ns) != (
                    st_after.st_size,
                    st_after.st_mtime_ns,
                ):
                    last_err = ValueError("File changed during checksum")
                    if attempt + 1 < self._md5_retries:
                        time.sleep(self._md5_retry_delay)
                        continue
                    raise last_err
                return h.hexdigest().lower()
            except OSError as exc:
                raise ValueError("Checksum file unavailable") from exc
        raise last_err or ValueError("Checksum failed")
