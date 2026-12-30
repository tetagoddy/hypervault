"""Layer 1: Xiaomi Passport QR login, miconnect serviceToken refresh, and session encryption.

No cookies, passToken, ssecurity, or serviceToken values are ever logged.
"""

from __future__ import annotations

import base64
import hashlib
import json
import os
import re
import secrets
import stat
import string
import tempfile
import threading
import time
from dataclasses import asdict, dataclass
from pathlib import Path
from typing import Callable, Dict, Iterable, Optional
from urllib.parse import parse_qsl, urlencode, urlsplit, urlunsplit

import requests
from cryptography.hazmat.primitives.ciphers.aead import AESGCM

PASSPORT_ORIGIN = "https://account.xiaomi.com"
SID_MICONNECT = "miconnect"
JSON_PREFIX = "&&&START&&&"
LOCALE = "zh_CN"
DEVICE_ID_PATTERN = re.compile(r"^[A-Za-z0-9_-]{16,64}$")
USER_AGENT = (
    "Mozilla/5.0 (Windows NT 10.0; Win64; x64) "
    "AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0 Safari/537.36"
)


class PassportError(RuntimeError):
    """Sanitized error from the Xiaomi Passport authentication flow."""


class PassportCancelled(PassportError):
    """Raised when the user cancels an active QR login."""


@dataclass
class PassportSession:
    user_id: str
    c_user_id: str
    pass_token: str
    ssecurity: str
    service_token: str
    device_id: str
    obtained_at: int

    def to_safe_summary(self) -> Dict[str, object]:
        return {
            "userIdMasked": mask_user_id(self.user_id),
            "obtainedAt": self.obtained_at,
            "hasServiceToken": bool(self.service_token),
            "hasPassToken": bool(self.pass_token),
        }


@dataclass
class QrLoginChallenge:
    qr_url: str
    login_url: str
    long_poll_url: str
    timeout_seconds: int
    device_id: str


def mask_user_id(uid: str) -> str:
    if len(uid) <= 4:
        return "****"
    return f"***{uid[-4:]}"


def generate_device_id(length: int = 24) -> str:
    alphabet = string.ascii_letters + string.digits + "_-"
    return "".join(secrets.choice(alphabet) for _ in range(length))


def strip_json_prefix(text: str) -> str:
    stripped = text.lstrip()
    if stripped.startswith(JSON_PREFIX):
        return stripped[len(JSON_PREFIX) :]
    return stripped


def parse_passport_json(text: str) -> Dict[str, object]:
    cleaned = strip_json_prefix(text)
    try:
        obj = json.loads(cleaned)
    except json.JSONDecodeError as exc:
        raise PassportError("invalid passport JSON response") from exc
    if not isinstance(obj, dict):
        raise PassportError("passport response is not a JSON object")
    return obj


def compute_client_sign(nonce: int | str, ssecurity: str) -> str:
    raw = f"nonce={nonce}&{ssecurity}".encode("utf-8")
    digest = hashlib.sha1(raw).digest()
    return base64.b64encode(digest).decode("ascii")


def build_sts_url(location: str, nonce: int | str, ssecurity: str) -> str:
    parts = urlsplit(location)
    if parts.scheme not in ("https",) or not parts.netloc:
        raise PassportError("invalid STS redirect URL")
    query = parse_qsl(parts.query, keep_blank_values=True)
    query.append(("clientSign", compute_client_sign(nonce, ssecurity)))
    query.append(("_userIdNeedEncrypt", "true"))
    return urlunsplit((parts.scheme, parts.netloc, parts.path, urlencode(query), parts.fragment))


def build_refresh_cookie_header(
    user_id: str,
    c_user_id: str,
    pass_token: str,
    device_id: str,
) -> str:
    u_dev_id = base64.b64encode(
        hashlib.sha1(f"{user_id}{device_id}".encode("utf-8")).digest()
    ).decode("ascii")
    return (
        f"passToken={pass_token}; "
        f"userId={user_id}; "
        f"cUserId={c_user_id}; "
        f"deviceId={device_id}; "
        f"uDevId={u_dev_id}; "
        f"locale={LOCALE}"
    )


def extract_service_token(
    cookie_headers: Iterable[str],
    c_user_id: str,
    sid: str = SID_MICONNECT,
) -> Optional[str]:
    primary = f"{c_user_id}_serviceToken" if c_user_id else ""
    secondary = f"{sid}_serviceToken"
    found_secondary: Optional[str] = None
    found_fallback: Optional[str] = None
    for header in cookie_headers:
        for segment in header.split(";"):
            seg = segment.strip()
            if "=" not in seg:
                continue
            name, value = seg.split("=", 1)
            name = name.strip()
            value = value.strip()
            if not value:
                continue
            if primary and name == primary:
                return value
            if name == secondary and found_secondary is None:
                found_secondary = value
            elif name == "serviceToken" and found_fallback is None:
                found_fallback = value
    return found_secondary or found_fallback


def _is_official_xiaomi_url(url: str) -> bool:
    parts = urlsplit(url)
    host = (parts.hostname or "").lower()
    return parts.scheme == "https" and (
        host == "account.xiaomi.com"
        or host.endswith(".account.xiaomi.com")
        or host == "api.io.mi.com"
        or host.endswith(".api.io.mi.com")
    )


def _new_session(device_id: str) -> requests.Session:
    if not DEVICE_ID_PATTERN.match(device_id):
        raise PassportError("invalid deviceId format")
    sess = requests.Session()
    sess.headers.update({"User-Agent": USER_AGENT})
    sess.cookies.set("deviceId", device_id, domain=".account.xiaomi.com", path="/", secure=True)
    return sess


def init_qr_login(
    device_id: str,
    *,
    session: Optional[requests.Session] = None,
    origin: str = PASSPORT_ORIGIN,
    timeout: float = 20.0,
) -> QrLoginChallenge:
    sess = session or _new_session(device_id)
    r1 = sess.get(
        f"{origin.rstrip('/')}/pass/serviceLogin",
        params={"sid": SID_MICONNECT, "_json": "true"},
        timeout=timeout,
    )
    r1.raise_for_status()
    step1 = parse_passport_json(r1.text)
    qr_params: Dict[str, str] = {"sid": SID_MICONNECT, "_json": "true"}
    for key in ("_sign", "callback", "qs"):
        val = step1.get(key)
        if isinstance(val, str) and val:
            qr_params[key] = val

    r2 = sess.get(
        f"{origin.rstrip('/')}/longPolling/loginUrl",
        params=qr_params,
        timeout=timeout,
    )
    r2.raise_for_status()
    step2 = parse_passport_json(r2.text)

    qr_url = str(step2.get("qr") or "")
    login_url = str(step2.get("loginUrl") or "")
    lp_url = str(step2.get("lp") or "")
    raw_timeout = step2.get("timeout")
    try:
        expires = int(raw_timeout) if raw_timeout is not None else 0
    except (TypeError, ValueError):
        expires = 0

    if not qr_url or not lp_url or expires <= 0:
        raise PassportError("QR login response missing required fields")
    if not _is_official_xiaomi_url(lp_url):
        raise PassportError("unexpected long-poll host")

    return QrLoginChallenge(
        qr_url=qr_url,
        login_url=login_url,
        long_poll_url=lp_url,
        timeout_seconds=expires,
        device_id=device_id,
    )


def exchange_sts_token(
    session: requests.Session,
    location: str,
    nonce: int | str,
    ssecurity: str,
    c_user_id: str,
    *,
    timeout: float = 20.0,
) -> str:
    sts_url = build_sts_url(location, nonce, ssecurity)
    if not _is_official_xiaomi_url(sts_url):
        raise PassportError("refusing STS redirect to non-Xiaomi host")
    resp = session.get(sts_url, timeout=timeout, allow_redirects=True)
    resp.raise_for_status()

    cookie_headers = []
    if hasattr(resp.raw, "headers") and hasattr(resp.raw.headers, "getlist"):
        cookie_headers.extend(resp.raw.headers.getlist("Set-Cookie"))
    set_cookie = resp.headers.get("Set-Cookie")
    if set_cookie:
        cookie_headers.append(set_cookie)
    for c in session.cookies:
        cookie_headers.append(f"{c.name}={c.value}")
    for c in resp.cookies:
        cookie_headers.append(f"{c.name}={c.value}")

    token = extract_service_token(cookie_headers, c_user_id, SID_MICONNECT)
    if not token:
        raise PassportError("STS exchange did not return a serviceToken")
    return token


def wait_for_qr_confirmation(
    challenge: QrLoginChallenge,
    *,
    session: Optional[requests.Session] = None,
    cancelled: Optional[threading.Event] = None,
    poll_timeout: float = 4.0,
    on_scanned: Optional[Callable[[], None]] = None,
) -> PassportSession:
    sess = session or _new_session(challenge.device_id)
    deadline = time.monotonic() + challenge.timeout_seconds
    scanned_reported = False

    while time.monotonic() < deadline:
        if cancelled is not None and cancelled.is_set():
            raise PassportCancelled("QR login cancelled")
        remaining = max(1.0, min(poll_timeout, deadline - time.monotonic()))
        try:
            resp = sess.get(challenge.long_poll_url, timeout=(6.0, remaining))
            resp.raise_for_status()
        except requests.ReadTimeout:
            continue
        except requests.RequestException as exc:
            if cancelled is not None and cancelled.is_set():
                raise PassportCancelled("QR login cancelled") from exc
            raise PassportError("network error during QR long-poll") from exc

        if cancelled is not None and cancelled.is_set():
            raise PassportCancelled("QR login cancelled")

        payload = parse_passport_json(resp.text)
        code = int(payload.get("code", 0) or 0)
        if code == 70016 or payload.get("desc") == "waiting":
            if not scanned_reported and payload.get("scanned") and on_scanned:
                scanned_reported = True
                on_scanned()
            continue

        user_id = str(payload.get("userId") or "")
        c_user_id = str(payload.get("cUserId") or "")
        pass_token = str(payload.get("passToken") or "")
        ssecurity = str(payload.get("ssecurity") or "")
        location = str(payload.get("location") or "")
        nonce = payload.get("nonce")

        if not (user_id and c_user_id and ssecurity and location and nonce is not None):
            raise PassportError(f"incomplete QR confirmation payload (code={code})")

        service_token = exchange_sts_token(sess, location, str(nonce), ssecurity, c_user_id)
        return PassportSession(
            user_id=user_id,
            c_user_id=c_user_id,
            pass_token=pass_token,
            ssecurity=ssecurity,
            service_token=service_token,
            device_id=challenge.device_id,
            obtained_at=int(time.time()),
        )

    raise PassportError("QR login expired")


def refresh_session(
    existing: PassportSession,
    *,
    session: Optional[requests.Session] = None,
    origin: str = PASSPORT_ORIGIN,
    timeout: float = 20.0,
) -> PassportSession:
    if not existing.pass_token or not existing.user_id:
        raise PassportError("missing passToken for session refresh")
    sess = session or requests.Session()
    sess.headers.update({"User-Agent": USER_AGENT})
    cookie_hdr = build_refresh_cookie_header(
        existing.user_id,
        existing.c_user_id,
        existing.pass_token,
        existing.device_id,
    )
    resp = sess.get(
        f"{origin.rstrip('/')}/pass/serviceLogin",
        params={
            "_locale": LOCALE,
            "_snsNone": "true",
            "sid": SID_MICONNECT,
            "_json": "true",
        },
        headers={"Cookie": cookie_hdr},
        timeout=timeout,
    )
    resp.raise_for_status()
    data = parse_passport_json(resp.text)
    code = int(data.get("code", 0) or 0)
    location = str(data.get("location") or "")
    ssecurity = str(data.get("ssecurity") or "")
    nonce = data.get("nonce")
    c_user_id = str(data.get("cUserId") or existing.c_user_id)
    pass_token = str(data.get("passToken") or existing.pass_token)

    if code != 0 or not location or not ssecurity or nonce is None:
        raise PassportError(f"session refresh rejected (code={code})")

    service_token = exchange_sts_token(sess, location, str(nonce), ssecurity, c_user_id)
    return PassportSession(
        user_id=existing.user_id,
        c_user_id=c_user_id,
        pass_token=pass_token,
        ssecurity=ssecurity,
        service_token=service_token,
        device_id=existing.device_id,
        obtained_at=int(time.time()),
    )


def load_or_create_master_key(path: Path) -> bytes:
    """Loads or atomically generates a 32-byte installation master key (0600)."""
    if path.is_symlink():
        raise PassportError("master key path must not be a symlink")
    if path.exists():
        raw = path.read_bytes()
        if len(raw) != 32:
            raise PassportError("invalid master key length")
        return raw
    path.parent.mkdir(parents=True, exist_ok=True)
    key = secrets.token_bytes(32)
    fd, tmp_name = tempfile.mkstemp(prefix=".key-", dir=str(path.parent))
    try:
        os.write(fd, key)
        os.close(fd)
        fd = -1
        try:
            os.chmod(tmp_name, stat.S_IRUSR | stat.S_IWUSR)
        except OSError:
            pass
        os.replace(tmp_name, path)
    finally:
        if fd >= 0:
            os.close(fd)
        if os.path.exists(tmp_name):
            try:
                os.unlink(tmp_name)
            except OSError:
                pass
    return key


def encrypt_session_blob(session: PassportSession, master_key: bytes) -> bytes:
    if len(master_key) != 32:
        raise PassportError("master key must be 32 bytes")
    plaintext = json.dumps(asdict(session), separators=(",", ":"), ensure_ascii=True).encode(
        "utf-8"
    )
    nonce = secrets.token_bytes(12)
    ct = AESGCM(master_key).encrypt(nonce, plaintext, None)
    return nonce + ct


def decrypt_session_blob(blob: bytes, master_key: bytes) -> PassportSession:
    if len(master_key) != 32:
        raise PassportError("master key must be 32 bytes")
    if len(blob) < 28:
        raise PassportError("encrypted session blob truncated")
    try:
        plaintext = AESGCM(master_key).decrypt(blob[:12], blob[12:], None)
        obj = json.loads(plaintext.decode("utf-8"))
    except Exception as exc:
        raise PassportError("failed to decrypt stored session") from exc
    return PassportSession(
        user_id=str(obj["user_id"]),
        c_user_id=str(obj["c_user_id"]),
        pass_token=str(obj["pass_token"]),
        ssecurity=str(obj["ssecurity"]),
        service_token=str(obj["service_token"]),
        device_id=str(obj["device_id"]),
        obtained_at=int(obj.get("obtained_at", 0)),
    )


def save_encrypted_session(path: Path, session: PassportSession, master_key: bytes) -> None:
    if path.is_symlink():
        raise PassportError("session path must not be a symlink")
    path.parent.mkdir(parents=True, exist_ok=True)
    blob = encrypt_session_blob(session, master_key)
    fd, tmp_name = tempfile.mkstemp(prefix=".sess-", dir=str(path.parent))
    try:
        os.write(fd, blob)
        os.close(fd)
        fd = -1
        try:
            os.chmod(tmp_name, stat.S_IRUSR | stat.S_IWUSR)
        except OSError:
            pass
        os.replace(tmp_name, path)
    finally:
        if fd >= 0:
            os.close(fd)
        if os.path.exists(tmp_name):
            try:
                os.unlink(tmp_name)
            except OSError:
                pass


def load_encrypted_session(path: Path, master_key: bytes) -> PassportSession:
    if path.is_symlink():
        raise PassportError("session path must not be a symlink")
    return decrypt_session_blob(path.read_bytes(), master_key)
