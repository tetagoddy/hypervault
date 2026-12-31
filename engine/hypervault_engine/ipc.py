"""NDJSON stdin/stdout IPC daemon controller invoked by the Go backend."""

from __future__ import annotations

import json
import socket
import sys
import threading
import time
from pathlib import Path
from typing import Dict, List, Optional

from .cloud_pki import (
    DeviceIdentity,
    delete_cloud_device,
    enroll_certificates,
    load_or_create_identity,
)
from .mdns import MdnsAdvertiser
from .passport import (
    PassportCancelled,
    PassportError,
    PassportSession,
    generate_device_id,
    init_qr_login,
    load_encrypted_session,
    load_or_create_master_key,
    refresh_session,
    save_encrypted_session,
    wait_for_qr_confirmation,
)
from .storage_adapter import StorageAdapter
from .udp_server import HyperVaultUdpServer


def detect_lan_ip() -> str:
    try:
        s = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
        s.connect(("192.0.2.1", 80))
        ip = s.getsockname()[0]
        s.close()
        return ip
    except OSError:
        return "127.0.0.1"


class EngineController:
    """Supervises one Xiaomi account's Passport session, PKI certs, mDNS, and KCP/DFS server."""

    def __init__(self, args: dict) -> None:
        self.account_id: str = args["account_id"]
        self.data_dir = Path(args["data_dir"])
        self.backup_root = Path(args["backup_root"])
        self.kcp_port: int = int(args.get("kcp_port", 49521))
        self.host_ip: str = args.get("host_ip") or detect_lan_ip()
        self.display_name: str = args.get("display_name", "HyperVault NAS")
        self.directed_targets: List[str] = list(args.get("directed_targets", []))
        self.extra_shares: List[str] = [
            str(s).strip() for s in args.get("extra_shares", []) if str(s).strip()
        ]
        self.smb_user: str = args.get("smb_user", "hypervault")
        self.smb_password: str = args.get("smb_password", "")
        self.smb_port: int = int(args.get("smb_port", 1446))
        self.peer_idle_timeout: int = int(args.get("peer_idle_timeout", 3600))
        self.unauth_idle_timeout: int = int(args.get("unauth_idle_timeout", 15))
        self.async_remove_dir: bool = bool(args.get("async_remove_dir", True))

        self.account_dir = self.data_dir / "accounts" / self.account_id
        self.identity_dir = self.account_dir / "identity"
        self.session_path = self.account_dir / "session.enc"
        self.master_key_path = self.data_dir / "master.key"
        self.version_path = self.identity_dir / "discovery-version.json"

        self._out_lock = threading.Lock()
        self._stop = threading.Event()
        self._qr_lock = threading.Lock()
        self._qr_gen: int = 0
        self._qr_cancel = threading.Event()
        self._qr_thread: Optional[threading.Thread] = None

        self._master_key = load_or_create_master_key(self.master_key_path)
        self._identity: DeviceIdentity = load_or_create_identity(self.identity_dir)
        self._session: Optional[PassportSession] = None
        self._storage = StorageAdapter(
            account_root=self.backup_root,
            smb_user=self.smb_user,
            smb_password=self.smb_password,
            smb_port=self.smb_port,
            extra_shares=self.extra_shares,
        )
        self._mdns: Optional[MdnsAdvertiser] = None
        self._udp: Optional[HyperVaultUdpServer] = None
        self._paused = bool(args.get("paused", False))

    def emit(self, event: str, data: Optional[dict] = None) -> None:
        msg = {"ts": int(time.time()), "event": event, "accountId": self.account_id, "data": data or {}}
        line = json.dumps(msg, separators=(",", ":"), ensure_ascii=False)
        with self._out_lock:
            sys.stdout.write(line + "\n")
            sys.stdout.flush()

    def _next_discovery_version(self) -> int:
        cur = 0
        if self.version_path.exists():
            try:
                cur = int(json.loads(self.version_path.read_text(encoding="utf-8")).get("version", 0))
            except Exception:
                cur = 0
        cur += 1
        self.version_path.write_text(json.dumps({"version": cur}), encoding="utf-8")
        return cur

    def _on_udp_event(self, event: str, data: Optional[dict] = None) -> None:
        self.emit(event, data)
        if event in (
            "peer_synced",
            "account_pair_complete",
            "networking_sync_replied",
            "peer_disconnected",
            "peer_expired",
        ):
            self.emit("status", self.status_dict())

    def _start_network(self) -> None:
        if self._paused or self._session is None or not self._identity.has_certs:
            return
        self._stop_network()
        ver = self._next_discovery_version()
        self._udp = HyperVaultUdpServer(
            host_ip=self.host_ip,
            kcp_port=self.kcp_port,
            user_id=self._session.user_id,
            identity=self._identity,
            display_name=self.display_name,
            storage=self._storage,
            state_version=ver,
            on_event=self._on_udp_event,
            auth_idle_timeout=float(self.peer_idle_timeout),
            unauth_idle_timeout=float(self.unauth_idle_timeout),
            async_remove_dir=self.async_remove_dir,
        )
        self._udp.start()
        self._mdns = MdnsAdvertiser(
            device_digest=self._identity.device_digest,
            host_ip=self.host_ip,
            kcp_port=self._udp.kcp_port,
            display_name=self.display_name,
            account_uid=self._session.user_id,
            state_version=ver,
            directed_targets=self.directed_targets,
            on_event=self.emit,
        )
        self._mdns.start()

    def _stop_network(self) -> None:
        if self._mdns:
            self._mdns.stop()
            self._mdns = None
        if self._udp:
            self._udp.stop()
            self._udp = None

    def bootstrap(self) -> None:
        if self.session_path.exists():
            try:
                sess = load_encrypted_session(self.session_path, self._master_key)
                self._session = sess
                if not self._identity.has_certs:
                    try:
                        enroll_certificates(self._identity, sess)
                    except Exception:
                        refreshed = refresh_session(sess)
                        save_encrypted_session(self.session_path, refreshed, self._master_key)
                        self._session = refreshed
                        enroll_certificates(self._identity, refreshed)
                self._start_network()
                self.emit("ready", self.status_dict())
                return
            except Exception as exc:
                self.emit("session_error", {"error": str(exc)})
        self.emit("ready", self.status_dict())

    def status_dict(self) -> Dict[str, object]:
        return {
            "accountId": self.account_id,
            "authenticated": self._session is not None and self._identity.has_certs,
            "paused": self._paused,
            "hostIp": self.host_ip,
            "kcpPort": self._udp.kcp_port if self._udp else self.kcp_port,
            "smbPort": self._storage._smb_port,
            "displayName": self.display_name,
            "directedTargets": list(self.directed_targets),
            "identity": self._identity.to_public_info(),
            "session": self._session.to_safe_summary() if self._session else None,
            "peers": self._udp.peer_summaries() if self._udp else [],
            "protocol": {
                "peerIdleTimeoutSec": self.peer_idle_timeout,
                "unauthIdleTimeoutSec": self.unauth_idle_timeout,
                "asyncRemoveDirectory": self.async_remove_dir,
            },
        }

    def _is_qr_active(self, gen_id: int, cancel_ev: threading.Event) -> bool:
        with self._qr_lock:
            return gen_id == self._qr_gen and not cancel_ev.is_set()

    def _qr_worker(self, gen_id: int, cancel_ev: threading.Event) -> None:
        try:
            dev_id = self._session.device_id if self._session else generate_device_id()
            challenge = init_qr_login(dev_id)
            if not self._is_qr_active(gen_id, cancel_ev):
                return
            self.emit(
                "qr_challenge",
                {
                    "qrUrl": challenge.qr_url,
                    "loginUrl": challenge.login_url,
                    "expiresSeconds": challenge.timeout_seconds,
                },
            )
            sess = wait_for_qr_confirmation(
                challenge,
                cancelled=cancel_ev,
                on_scanned=lambda: self.emit("qr_scanned", {}) if self._is_qr_active(gen_id, cancel_ev) else None,
            )
            if not self._is_qr_active(gen_id, cancel_ev):
                return
            save_encrypted_session(self.session_path, sess, self._master_key)
            self._session = sess
            self.emit("qr_confirmed", sess.to_safe_summary())
            enroll_certificates(self._identity, sess)
            self.emit("certs_enrolled", self._identity.to_public_info())
            self._start_network()
            self.emit("status", self.status_dict())
        except PassportCancelled:
            return
        except PassportError as exc:
            if self._is_qr_active(gen_id, cancel_ev):
                self.emit("qr_failed", {"error": str(exc)})
        except Exception as exc:
            if self._is_qr_active(gen_id, cancel_ev):
                self.emit("qr_failed", {"error": str(exc)})

    def handle_command(self, cmd: dict) -> None:
        action = str(cmd.get("cmd", ""))
        if action == "status":
            self.emit("status", self.status_dict())
        elif action == "qr_start":
            with self._qr_lock:
                self._qr_cancel.set()
                self._qr_gen += 1
                gen_id = self._qr_gen
                cancel_ev = threading.Event()
                self._qr_cancel = cancel_ev
            self._qr_thread = threading.Thread(
                target=self._qr_worker, args=(gen_id, cancel_ev), name=f"hv-qr-{gen_id}", daemon=True
            )
            self._qr_thread.start()
        elif action == "qr_cancel":
            with self._qr_lock:
                self._qr_cancel.set()
                self._qr_gen += 1
            self.emit("qr_cancelled", {})
        elif action == "reload_storage":
            self._storage.update_smb(
                str(cmd.get("smb_user", self.smb_user)),
                str(cmd.get("smb_password", self.smb_password)),
                int(cmd.get("smb_port", self.smb_port)),
            )
            self.emit("storage_reloaded", {"smbPort": int(cmd.get("smb_port", self.smb_port))})
        elif action == "update_settings":
            if "display_name" in cmd:
                self.display_name = str(cmd["display_name"])
            if "directed_targets" in cmd:
                self.directed_targets = list(cmd["directed_targets"])
            if "paused" in cmd:
                self._paused = bool(cmd["paused"])
            if self._paused:
                self._stop_network()
            else:
                ver = self._next_discovery_version()
                if self._udp:
                    self._udp.update_identity_meta(display_name=self.display_name, state_version=ver)
                if self._mdns:
                    self._mdns.update(
                        display_name=self.display_name,
                        directed_targets=self.directed_targets,
                        state_version=ver,
                    )
                else:
                    self._start_network()
            self.emit("status", self.status_dict())
        elif action == "update_protocol":
            if "peer_idle_timeout" in cmd:
                val = int(cmd["peer_idle_timeout"])
                self.peer_idle_timeout = 0 if val <= 0 else max(60, val)
            if "unauth_idle_timeout" in cmd:
                self.unauth_idle_timeout = max(5, int(cmd["unauth_idle_timeout"]))
            if "async_remove_dir" in cmd:
                self.async_remove_dir = bool(cmd["async_remove_dir"])
            if self._udp:
                self._udp.update_protocol_settings(
                    auth_idle_timeout=float(self.peer_idle_timeout),
                    unauth_idle_timeout=float(self.unauth_idle_timeout),
                    async_remove_dir=self.async_remove_dir,
                )
            self.emit(
                "protocol_settings_updated",
                {
                    "peerIdleTimeoutSec": self.peer_idle_timeout,
                    "unauthIdleTimeoutSec": self.unauth_idle_timeout,
                    "asyncRemoveDirectory": self.async_remove_dir,
                },
            )
        elif action == "smb_keepalive":
            if self._udp:
                ips = [str(x) for x in (cmd.get("ips") or []) if x]
                self._udp.touch_peers_by_ip(ips)
        elif action == "delete_cloud_device":
            if self._session:
                try:
                    delete_cloud_device(self._identity, self._session)
                    self.emit("cloud_device_deleted", {"ok": True})
                except Exception as exc:
                    self.emit("cloud_device_deleted", {"ok": False, "error": str(exc)})
        elif action == "shutdown":
            self._qr_cancel.set()
            self._stop_network()
            self._stop.set()
            self.emit("shutdown_ack", {})
        else:
            self.emit("error", {"error": f"unknown command: {action}"})

    def run_stdio(self) -> None:
        self.bootstrap()
        for line in sys.stdin:
            if self._stop.is_set():
                break
            text = line.strip()
            if not text:
                continue
            try:
                cmd = json.loads(text)
            except json.JSONDecodeError:
                self.emit("error", {"error": "invalid JSON command"})
                continue
            if isinstance(cmd, dict):
                self.handle_command(cmd)
        self._stop_network()
