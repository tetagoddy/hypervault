"""Layer 6b: NPacket TLV codec and strict JSON-RPC 2.0 dispatcher for DistributedFile."""

from __future__ import annotations

import json
import re
import struct
from concurrent.futures import ThreadPoolExecutor
from dataclasses import dataclass
from typing import Callable, Dict, List, Optional, Tuple

from .dfs_transport import DFS_PACKAGE, DFS_SERVICE, DfsTransportError, encode_tlv, read_tlv

CALLBACK_HANDLE_RE = re.compile(r"^serverstatuslistener@-?\d+$")
METHOD_RE = re.compile(r"^([_a-zA-Z][_a-zA-Z0-9]*@?-?\d*)\.([_a-zA-Z][_a-zA-Z0-9]*)$")
MAX_RPC_BYTES = 1024
INT32_MIN = -(1 << 31)
INT32_MAX = (1 << 31) - 1


class RpcError(ValueError):
    """Raised on malformed NPacket or JSON-RPC 2.0 payloads."""


@dataclass(frozen=True)
class NPacket:
    kind: int
    message_id: int
    payload: bytes


def encode_npacket(payload: bytes, *, message_id: int = 0) -> bytes:
    if not payload or len(payload) > MAX_RPC_BYTES:
        raise RpcError("NPacket payload out of bounds (1..1024)")
    if not 0 <= message_id <= 0xFFFF:
        raise RpcError("NPacket message_id out of bounds")
    kind = 5 if message_id else 1
    children = encode_tlv(5, 0, payload)
    if message_id:
        children += encode_tlv(7, 1, struct.pack(">H", message_id))
    return encode_tlv(0x101, 0xFFFF, struct.pack(">H", kind) + encode_tlv(0x100, kind, children))


def decode_npacket(wire: bytes) -> NPacket:
    if not wire or len(wire) > 1060:
        raise RpcError("NPacket size out of bounds")
    node_type, tag, body, end = read_tlv(wire)
    if (node_type, tag) != (0x101, 0xFFFF) or end != len(wire) or len(body) < 2:
        raise RpcError("invalid NPacket root")
    kind = struct.unpack_from(">H", body, 0)[0]
    if kind not in (1, 5):
        raise RpcError(f"unsupported NPacket kind: {kind}")
    gtype, gtag, children, gend = read_tlv(body, 2)
    if (gtype, gtag) != (0x100, kind) or gend != len(body):
        raise RpcError("invalid NPacket group")
    values: Dict[int, object] = {}
    off = 0
    while off < len(children):
        ctype, ctag, val, off = read_tlv(children, off)
        if ctag in values:
            raise RpcError("duplicate NPacket child tag")
        if (ctype, ctag) == (5, 0):
            if not 0 < len(val) <= MAX_RPC_BYTES:
                raise RpcError("NPacket payload size invalid")
            values[0] = val
        elif kind == 5 and (ctype, ctag) == (7, 1) and len(val) == 2:
            values[1] = struct.unpack(">H", val)[0]
        else:
            raise RpcError("unexpected NPacket child")
    expected = {0, 1} if kind == 5 else {0}
    if set(values) != expected:
        raise RpcError("missing NPacket child")
    return NPacket(kind=kind, message_id=int(values.get(1, 0)), payload=values[0])  # type: ignore[arg-type]


def _no_duplicate_keys(pairs):
    out = {}
    for k, v in pairs:
        if k in out:
            raise RpcError("duplicate JSON key")
        out[k] = v
    return out


def _no_nonfinite(_val):
    raise RpcError("nonfinite JSON constant")


def _is_java_int(val: object) -> bool:
    return type(val) is int and INT32_MIN <= val <= INT32_MAX


def _compact_json(obj: dict) -> bytes:
    return json.dumps(obj, separators=(",", ":"), ensure_ascii=False).encode("utf-8")


def rpc_success(req_id: int, result: object) -> bytes:
    return _compact_json({"jsonrpc": "2.0", "id": req_id, "result": result})


def rpc_error(code: int, message: str, req_id: Optional[int] = None) -> bytes:
    return _compact_json(
        {"jsonrpc": "2.0", "id": req_id, "error": {"code": code, "message": message}}
    )


def rpc_request(method: str, params: list, req_id: int) -> bytes:
    return _compact_json({"jsonrpc": "2.0", "id": req_id, "method": method, "params": params})


@dataclass(frozen=True)
class SambaUserInfo:
    user_name: str
    password: str
    port: int
    samba_root: str = "XiaomiStorage"
    samba_root_list: Tuple[str, ...] = ("XiaomiStorage",)

    def to_wire(self) -> Dict[str, object]:
        return {
            "mUserName": self.user_name,
            "mPassword": self.password,
            "mPort": self.port,
            "mSambaRoot": self.samba_root,
            "mSambaRootList": list(self.samba_root_list),
        }


@dataclass(frozen=True)
class PathInfo:
    kind: int
    disk_name: str
    absolute_path: str
    total_size: int
    available_size: int
    show_path_info: bool = False
    sub_paths: Tuple[object, ...] = ()

    def to_wire(self) -> Dict[str, object]:
        return {
            "mType": self.kind,
            "mDiskName": self.disk_name,
            "mAbsolutePath": self.absolute_path,
            "mTotalSize": max(0, int(self.total_size)),
            "mAvailableSize": max(0, int(self.available_size)),
            "mShowPathInfo": self.show_path_info,
            "mSubPaths": list(self.sub_paths),
        }


class DfsRpcService:
    """Strict JSON-RPC 2.0 handler for HyperOS Smart Storage DistributedFile RPC."""

    def __init__(
        self,
        *,
        server_did_short: str,
        smb_info_provider: Callable[[], SambaUserInfo],
        path_info_provider: Callable[[str], List[PathInfo]],
        exists_provider: Callable[[str, str], bool],
        remove_provider: Callable[[str, str], int],
        checksum_provider: Callable[[str, str], str],
        on_event: Optional[Callable[[str, dict], None]] = None,
        max_checksum_workers: int = 2,
        async_remove_dir: bool = True,
    ) -> None:
        self._server_did = server_did_short
        self._smb_info_provider = smb_info_provider
        self._path_info_provider = path_info_provider
        self._exists_provider = exists_provider
        self._remove_provider = remove_provider
        self._checksum_provider = checksum_provider
        self._on_event = on_event
        self._async_remove_dir = bool(async_remove_dir)
        self._next_id = 1
        self._pending_callbacks: set[int] = set()
        self._pool = ThreadPoolExecutor(max_workers=max_checksum_workers, thread_name_prefix="hv-md5")
        self._cleanup_pool = ThreadPoolExecutor(max_workers=1, thread_name_prefix="hv-rm")

    def set_async_remove_dir(self, enabled: bool) -> None:
        self._async_remove_dir = bool(enabled)

    def close(self) -> None:
        self._pool.shutdown(wait=False, cancel_futures=True)
        self._cleanup_pool.shutdown(wait=False, cancel_futures=True)

    def _emit(self, event: str, data: dict) -> None:
        if self._on_event:
            try:
                self._on_event(event, data)
            except Exception:
                pass

    def _alloc_callback_id(self, exclude: Optional[int] = None) -> int:
        while True:
            cid = self._next_id
            self._next_id = 1 if self._next_id == INT32_MAX else self._next_id + 1
            if cid != exclude and cid not in self._pending_callbacks:
                self._pending_callbacks.add(cid)
                return cid

    def _validate_callback(self, ref: object) -> str:
        if not isinstance(ref, dict):
            raise RpcError("callback ref must be an object")
        if ref.get("packageName") != DFS_PACKAGE or ref.get("name") != DFS_SERVICE:
            raise RpcError("unexpected callback service")
        handle = ref.get("handleName")
        if not isinstance(handle, str) or not CALLBACK_HANDLE_RE.match(handle):
            raise RpcError("unexpected callback handleName")
        return handle

    def handle_npacket(self, wire: bytes) -> List[bytes]:
        pkt = decode_npacket(wire)
        replies = self.handle_json(pkt.payload)
        return [encode_npacket(r, message_id=pkt.message_id) for r in replies]

    def handle_npacket_async(self, wire: bytes, async_reply_fn: Callable[[bytes], None]) -> List[bytes]:
        pkt = decode_npacket(wire)

        def _send_async(json_bytes: bytes) -> None:
            async_reply_fn(encode_npacket(json_bytes, message_id=pkt.message_id))

        replies = self.handle_json(pkt.payload, async_reply_fn=_send_async)
        return [encode_npacket(r, message_id=pkt.message_id) for r in replies]

    def handle_json(self, raw: bytes, *, async_reply_fn: Optional[Callable[[bytes], None]] = None) -> List[bytes]:
        try:
            msg = json.loads(
                raw.decode("utf-8"),
                object_pairs_hook=_no_duplicate_keys,
                parse_constant=_no_nonfinite,
            )
        except Exception:
            return [rpc_error(-32700, "Parse error")]

        if not isinstance(msg, dict) or msg.get("jsonrpc") != "2.0":
            return [rpc_error(-32600, "Invalid Request")]

        # Handle phone callback response (e.g. reply to onInitResult)
        if "method" not in msg:
            rid = msg.get("id")
            if _is_java_int(rid) and rid in self._pending_callbacks:
                self._pending_callbacks.discard(rid)
                self._emit("rpc_callback_ack", {"id": rid, "hasError": "error" in msg})
            return []

        req_id = msg.get("id")
        if not _is_java_int(req_id):
            return [rpc_error(-32600, "Invalid id")]
        method = msg.get("method")
        if not isinstance(method, str) or not METHOD_RE.match(method):
            return [rpc_error(-32600, "Invalid method", req_id)]
        params = msg.get("params")
        if params is None:
            params = []
        if not isinstance(params, list):
            return [rpc_error(-32602, "Invalid params", req_id)]

        if method == "distributedfile.init":
            if len(params) != 2 or not isinstance(params[0], str) or not params[0]:
                return [rpc_error(-32602, "Invalid params", req_id)]
            try:
                handle = self._validate_callback(params[1])
            except RpcError as exc:
                return [rpc_error(-32602, str(exc), req_id)]
            smb = self._smb_info_provider()
            cb_id = self._alloc_callback_id(exclude=req_id)
            self._emit("rpc_init", {"peer": params[0][:16], "smbPort": smb.port})
            return [
                rpc_success(req_id, None),
                rpc_request(
                    f"{handle}.onInitResult",
                    [self._server_did, 0, smb.to_wire()],
                    cb_id,
                ),
            ]

        if method == "distributedfile.getPathInfo":
            if len(params) != 1 or not isinstance(params[0], str) or not params[0]:
                return [rpc_error(-32602, "Invalid params", req_id)]
            try:
                infos = self._path_info_provider(params[0])
            except Exception as exc:
                self._emit("rpc_path_error", {"error": str(exc)})
                return [rpc_error(-32603, "Storage path unavailable", req_id)]
            self._emit("rpc_path", {"peer": params[0][:16], "count": len(infos)})
            return [rpc_success(req_id, [p.to_wire() for p in infos])]

        if method == "distributedfile.isExist":
            if len(params) != 2 or not isinstance(params[0], str) or not isinstance(params[1], str):
                return [rpc_error(-32602, "Invalid params", req_id)]
            try:
                exists = bool(self._exists_provider(params[0], params[1]))
            except ValueError as exc:
                return [rpc_error(-32602, str(exc), req_id)]
            except Exception:
                return [rpc_error(-32603, "Lookup failed", req_id)]
            self._emit("rpc_lookup", {"exists": exists})
            return [rpc_success(req_id, exists)]

        if method == "distributedfile.removeDirectory":
            if len(params) != 2 or not isinstance(params[0], str) or not isinstance(params[1], str):
                return [rpc_error(-32602, "Invalid params", req_id)]
            peer_arg, path_arg = params[0], params[1]
            if self._async_remove_dir and async_reply_fn is not None:
                def _remove_and_reply() -> None:
                    try:
                        code = int(self._remove_provider(peer_arg, path_arg))
                    except ValueError as exc:
                        self._emit("rpc_metadata_refused", {"error": str(exc)})
                        async_reply_fn(rpc_error(-32603, str(exc), req_id))
                        return
                    except Exception as exc:
                        self._emit("rpc_metadata_error", {"error": str(exc)})
                        async_reply_fn(rpc_error(-32603, "Remove failed", req_id))
                        return
                    self._emit("rpc_metadata", {"code": code, "async": True})
                    async_reply_fn(rpc_success(req_id, code))

                self._cleanup_pool.submit(_remove_and_reply)
                return []
            try:
                code = int(self._remove_provider(peer_arg, path_arg))
            except ValueError as exc:
                self._emit("rpc_metadata_refused", {"error": str(exc)})
                return [rpc_error(-32603, str(exc), req_id)]
            except Exception:
                return [rpc_error(-32603, "Remove failed", req_id)]
            self._emit("rpc_metadata", {"code": code})
            return [rpc_success(req_id, code)]

        if method == "distributedfile.getFileMd5Async":
            # Triggers HyperOS built-in fallback to synchronous distributedfile.getFileMd5
            return [rpc_error(-32601, "Use getFileMd5", req_id)]

        if method == "distributedfile.getFileMd5":
            if len(params) != 2 or not isinstance(params[0], str) or not isinstance(params[1], str):
                return [rpc_error(-32602, "Invalid params", req_id)]
            peer_arg, path_arg = params[0], params[1]
            if async_reply_fn is not None:
                def _compute_and_reply() -> None:
                    try:
                        digest = self._checksum_provider(peer_arg, path_arg)
                    except Exception as exc:
                        self._emit("rpc_checksum_error", {"error": str(exc)})
                        async_reply_fn(rpc_error(-32603, "Checksum unavailable", req_id))
                        return
                    self._emit("rpc_checksum", {"ok": True})
                    async_reply_fn(rpc_success(req_id, digest))

                self._pool.submit(_compute_and_reply)
                return []
            fut = self._pool.submit(self._checksum_provider, peer_arg, path_arg)
            try:
                digest = fut.result(timeout=120.0)
            except Exception as exc:
                self._emit("rpc_checksum_error", {"error": str(exc)})
                return [rpc_error(-32603, "Checksum unavailable", req_id)]
            self._emit("rpc_checksum", {"ok": True})
            return [rpc_success(req_id, digest)]

        if method == "distributedfile.sendCustomRequest":
            if len(params) == 3 and params[1] == "android_type_monitor_folder" and isinstance(params[2], str):
                return [rpc_success(req_id, -1)]
            return [rpc_error(-32601, "Method not found", req_id)]

        return [rpc_error(-32601, "Method not found", req_id)]
