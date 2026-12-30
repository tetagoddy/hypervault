"""Layer 6c: Confined storage adapter with active FUSE restore routing and settle-retry MD5."""

from __future__ import annotations

import hashlib
import json
import os
import re
import shutil
import stat
import time
from pathlib import Path, PurePosixPath
from typing import Callable, List, Optional, Tuple

from .dfs_rpc import PathInfo, SambaUserInfo

DEVICE_ROOTS = ".devices"
RESTORE_ROOTS = ".restore"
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
        md5_retries: int = 3,
        md5_retry_delay: float = 0.3,
    ) -> None:
        self.account_root = account_root.resolve()
        self.backups_dir = self.account_root / "backups"
        self.share_name = share_name
        self._smb_user = smb_user
        self._smb_password = smb_password
        self._smb_port = smb_port
        self._md5_retries = max(1, md5_retries)
        self._md5_retry_delay = max(0.0, md5_retry_delay)
        self.backups_dir.mkdir(parents=True, exist_ok=True)
        (self.backups_dir / DEVICE_ROOTS).mkdir(parents=True, exist_ok=True)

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
            samba_root_list=(self.share_name,),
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

    def _resolve_confined(self, dfs_path: str) -> Tuple[Path, Tuple[str, ...], bool]:
        rel = normalize_dfs_path(dfs_path, self.share_name)
        candidate = self.account_root.joinpath(*rel)
        # Check every existing prefix component to prevent symlink escape
        cur = self.account_root
        for seg in rel:
            cur = cur / seg
            if cur.is_symlink():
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
        else:
            dev_root = self.ensure_device_root(peer_device_id, market_name)
            rel_posix = dev_root.relative_to(self.account_root).as_posix()
            dfs_path = f"/{self.share_name}/{rel_posix}"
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

    def remove_metadata(self, _peer_device_id: str, dfs_path: str) -> int:
        target, _rel, is_restore = self._resolve_confined(dfs_path)
        if is_restore:
            raise ValueError("Cannot modify read-only restore mount")
        if not target.exists():
            return 0
        if target.is_dir():
            # Never remove a directory containing a finalized 'end' marker.
            if (target / "end").exists():
                raise ValueError("Cannot remove a finished backup snapshot")
            # Only permit removing incomplete/temporary backup metadata directories.
            if not any(part in ALLOWED_BACKUP_ROOTS for part in target.parts):
                raise ValueError("Backup directory cleanup refused")
            shutil.rmtree(target)
            return 0
        allowed_files = {".descript_tmp.xml", "restoring"}
        is_backup_meta = target.name in allowed_files or target.name == "descript.xml"
        if not is_backup_meta:
            raise ValueError("Unexpected backup metadata path")
        if target.name == "descript.xml" and (target.parent / "end").exists():
            raise ValueError("Cannot replace a finished backup descriptor")
        target.unlink()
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
