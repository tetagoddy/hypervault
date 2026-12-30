"""Layer 2: Per-account P-256 identity, CSR generation, and Xiaomi Cloud PKI (Cert2/Cert3)."""

from __future__ import annotations

import base64
import hashlib
import json
import os
import secrets
import stat
import string
import struct
import time
import uuid
from dataclasses import dataclass
from pathlib import Path
from typing import Dict, Optional, Tuple

import requests
from cryptography import x509
from cryptography.hazmat.primitives import hashes, serialization
from cryptography.hazmat.primitives.asymmetric import ec
from cryptography.hazmat.primitives.ciphers.aead import AESGCM
from cryptography.x509.oid import NameOID

from .passport import PassportSession

CLOUD_ORIGIN = "https://idm.api.io.mi.com"
URI_CERT2 = "/appgateway/miot/miconnect_server/MiconnectService/common/lv2Cert"
URI_CERT3 = "/appgateway/miot/miconnect_server/MiconnectService/common/lyra/getCert"
URI_PULL_DEVICES = "/appgateway/miot/miconnect_server/MiconnectService/dm/lyra/pullDeviceInfo"
URI_DELETE_DEVICE = "/appgateway/miot/miconnect_server/MiconnectService/dm/lyra/deleteDevice"

NAS_DEVICE_TYPE = 20

# Pinned DER SHA-256 (lowercase hex) of Mijia Cert2 intermediate CA
PINNED_CERT2_SHA256 = frozenset(
    {
        "a880a6b728b87fee49a4006d5d3e8d7f85bf61d6acea147088712ff8babf7c7e",
    }
)

_ALPHANUM = string.ascii_letters + string.digits


class CloudPKIError(RuntimeError):
    """Sanitized error from identity management or Xiaomi Cloud PKI RPC."""


def b64url_nopad(data: bytes) -> str:
    return base64.urlsafe_b64encode(data).decode("ascii").rstrip("=")


def compute_did_encoded(device_digest: bytes) -> str:
    if len(device_digest) != 32:
        raise CloudPKIError("device_digest must be 32 bytes")
    return b64url_nopad(device_digest)


def compute_did_short(device_digest: bytes) -> str:
    if len(device_digest) != 32:
        raise CloudPKIError("device_digest must be 32 bytes")
    return device_digest[:4].hex().upper()


def compute_account_hash(did_encoded: str, user_id: str) -> str:
    if not did_encoded or not user_id:
        raise CloudPKIError("did_encoded and user_id are required")
    digest = hashlib.sha256((did_encoded + user_id).encode("utf-8")).digest()
    return b64url_nopad(digest)


def build_cert_cn(user_id: str, device_digest: bytes, device_type: int = NAS_DEVICE_TYPE) -> str:
    if not 0 < device_type <= 0xFFFFFFFF:
        raise CloudPKIError("invalid device_type")
    did_encoded = compute_did_encoded(device_digest)
    account_hash = compute_account_hash(did_encoded, user_id)
    return f"lyra.{account_hash}.{did_encoded}.{device_type}"


def create_csr_pem(
    user_id: str,
    device_digest: bytes,
    private_key: ec.EllipticCurvePrivateKey,
    device_type: int = NAS_DEVICE_TYPE,
) -> str:
    if not isinstance(private_key.curve, ec.SECP256R1):
        raise CloudPKIError("CSR private key must be P-256")
    cn = build_cert_cn(user_id, device_digest, device_type)
    try:
        attr = x509.NameAttribute(NameOID.COMMON_NAME, cn, _validate=False)
    except TypeError:
        attr = x509.NameAttribute(NameOID.COMMON_NAME, cn)
    csr = (
        x509.CertificateSigningRequestBuilder()
        .subject_name(x509.Name([attr]))
        .sign(private_key, hashes.SHA256())
    )
    return csr.public_bytes(serialization.Encoding.PEM).decode("ascii")


def build_cert3_payload(did_encoded: str, csr_pem: str, device_type: int = NAS_DEVICE_TYPE) -> Dict[str, object]:
    if "-----BEGIN CERTIFICATE REQUEST-----" not in csr_pem:
        raise CloudPKIError("invalid CSR PEM")
    return {"did": did_encoded, "deviceType": device_type, "csr": csr_pem}


def build_pull_devices_payload(did_encoded: str, limit: int = 100) -> Dict[str, object]:
    if not did_encoded or len(did_encoded) > 128:
        raise CloudPKIError("invalid did_encoded")
    if not 1 <= limit <= 1000:
        raise CloudPKIError("invalid pull limit")
    return {"bizCode": 1, "did": did_encoded, "maxNum": limit, "pullType": "DEFAULT"}


def encode_miot_request(
    uri: str,
    payload: Dict[str, object],
    ssecurity_b64: str,
    *,
    raw_nonce: Optional[bytes] = None,
    gcm_iv: Optional[bytes] = None,
    rc4_hash: Optional[str] = None,
) -> Tuple[Dict[str, str], bytes]:
    """Encodes a signed MIoT ENCRYPT-AES + HASH-SHA256 form body.

    Signature uses `uri` WITHOUT the `/app` prefix.
    """
    if not uri.startswith("/") or uri.startswith("/app/"):
        raise CloudPKIError("MIoT signing URI must omit /app prefix")
    try:
        ssecurity_raw = base64.b64decode(ssecurity_b64.strip())
    except Exception as exc:
        raise CloudPKIError("invalid base64 ssecurity") from exc
    if not ssecurity_raw:
        raise CloudPKIError("empty ssecurity")

    if raw_nonce is None:
        raw_nonce = secrets.token_bytes(8) + struct.pack(">I", int(time.time()) // 60)
    if len(raw_nonce) != 12:
        raise CloudPKIError("raw_nonce must be 12 bytes")

    if gcm_iv is None:
        gcm_iv = secrets.token_bytes(12)
    if len(gcm_iv) != 12:
        raise CloudPKIError("gcm_iv must be 12 bytes")

    if rc4_hash is None:
        rc4_hash = "".join(secrets.choice(_ALPHANUM) for _ in range(10))
    if len(rc4_hash) != 10 or not rc4_hash.isalnum():
        raise CloudPKIError("rc4_hash__ must be 10 ASCII alphanumeric chars")

    key = hashlib.sha256(ssecurity_raw + raw_nonce).digest()
    nonce_b64 = base64.b64encode(raw_nonce).decode("ascii")
    signed_nonce_b64 = base64.b64encode(key).decode("ascii")

    compact_json = json.dumps(payload, separators=(",", ":"), ensure_ascii=False).encode("utf-8")
    ct = AESGCM(key).encrypt(gcm_iv, compact_json, None)
    data_b64 = base64.b64encode(gcm_iv + ct).decode("ascii")

    sig_input = f"POST&{uri}&data={data_b64}&rc4_hash__={rc4_hash}&{signed_nonce_b64}".encode("utf-8")
    sig_b64 = base64.b64encode(hashlib.sha256(sig_input).digest()).decode("ascii")

    form = {
        "_nonce": nonce_b64,
        "data": data_b64,
        "rc4_hash__": rc4_hash,
        "signature": sig_b64,
    }
    return form, key


def decode_miot_response(response_b64: str, key: bytes) -> Dict[str, object]:
    if len(key) != 32:
        raise CloudPKIError("response decryption key must be 32 bytes")
    try:
        raw = base64.b64decode(response_b64.strip())
    except Exception as exc:
        raise CloudPKIError("invalid base64 cloud response") from exc
    if len(raw) < 28:
        raise CloudPKIError("encrypted cloud response truncated")
    try:
        plaintext = AESGCM(key).decrypt(raw[:12], raw[12:], None)
        obj = json.loads(plaintext.decode("utf-8"))
    except Exception as exc:
        raise CloudPKIError("failed to decrypt or parse cloud response") from exc
    if not isinstance(obj, dict):
        raise CloudPKIError("cloud response is not a JSON object")
    return obj


def call_miot_rpc(
    passport_session: PassportSession,
    uri: str,
    payload: Dict[str, object],
    *,
    http_session: Optional[requests.Session] = None,
    origin: str = CLOUD_ORIGIN,
    timeout: float = 20.0,
) -> Dict[str, object]:
    form, key = encode_miot_request(uri, payload, passport_session.ssecurity)
    sess = http_session or requests.Session()
    url = f"{origin.rstrip('/')}/app{uri}"
    headers = {
        "Content-Type": "application/x-www-form-urlencoded",
        "User-Agent": "IDM",
        "X-XIAOMI-PROTOCAL-FLAG": "PROTOCAL-HTTPS",
        "MIOT-ENCRYPT-ALGORITHM": "ENCRYPT-AES",
        "SHA-ALGORITHM": "HASH-SHA256",
        "X-Trace-Id": uuid.uuid4().hex,
        "Cookie": f"cUserId={passport_session.c_user_id};serviceToken={passport_session.service_token}",
    }
    resp = sess.post(url, data=form, headers=headers, timeout=timeout)
    if resp.status_code != 200:
        raise CloudPKIError(f"cloud RPC HTTP {resp.status_code} for {uri}")
    return decode_miot_response(resp.text, key)


@dataclass
class DeviceIdentity:
    root: Path
    device_digest: bytes
    uni_did: str
    private_key: ec.EllipticCurvePrivateKey
    cert2_pem: Optional[bytes] = None
    cert3_pem: Optional[bytes] = None
    device_type: int = NAS_DEVICE_TYPE

    @property
    def did_encoded(self) -> str:
        return compute_did_encoded(self.device_digest)

    @property
    def did_short(self) -> str:
        return compute_did_short(self.device_digest)

    @property
    def cert2_der(self) -> Optional[bytes]:
        if not self.cert2_pem:
            return None
        return x509.load_pem_x509_certificate(self.cert2_pem).public_bytes(
            serialization.Encoding.DER
        )

    @property
    def cert3_der(self) -> Optional[bytes]:
        if not self.cert3_pem:
            return None
        return x509.load_pem_x509_certificate(self.cert3_pem).public_bytes(
            serialization.Encoding.DER
        )

    @property
    def has_certs(self) -> bool:
        return bool(self.cert2_pem and self.cert3_pem)

    def to_public_info(self) -> Dict[str, object]:
        return {
            "didEncoded": self.did_encoded,
            "didShort": self.did_short,
            "uniDid": self.uni_did,
            "deviceType": self.device_type,
            "hasCert2": bool(self.cert2_pem),
            "hasCert3": bool(self.cert3_pem),
        }


def _chmod_private(path: Path, mode: int) -> None:
    try:
        os.chmod(path, mode)
    except OSError:
        pass


def load_or_create_identity(identity_dir: Path, device_type: int = NAS_DEVICE_TYPE) -> DeviceIdentity:
    if identity_dir.is_symlink():
        raise CloudPKIError("identity directory must not be a symlink")
    identity_dir.mkdir(parents=True, exist_ok=True)
    _chmod_private(identity_dir, 0o700)

    hash_path = identity_dir / "device-hash.bin"
    uni_path = identity_dir / "uni-did.txt"
    key_path = identity_dir / "signing-key.pem"
    cert2_path = identity_dir / "cert2.pem"
    cert3_path = identity_dir / "cert3.pem"

    if hash_path.exists():
        digest = hash_path.read_bytes()
        if len(digest) != 32:
            raise CloudPKIError("corrupt device-hash.bin")
    else:
        digest = secrets.token_bytes(32)
        hash_path.write_bytes(digest)
        _chmod_private(hash_path, stat.S_IRUSR | stat.S_IWUSR)

    if uni_path.exists():
        uni_did = uni_path.read_text(encoding="ascii").strip()
    else:
        uni_did = str(uuid.uuid4())
        uni_path.write_text(uni_did, encoding="ascii")
        _chmod_private(uni_path, stat.S_IRUSR | stat.S_IWUSR)

    if key_path.exists():
        key = serialization.load_pem_private_key(key_path.read_bytes(), password=None)
        if not isinstance(key, ec.EllipticCurvePrivateKey) or not isinstance(
            key.curve, ec.SECP256R1
        ):
            raise CloudPKIError("signing-key.pem must be ECDSA P-256")
    else:
        key = ec.generate_private_key(ec.SECP256R1())
        pem = key.private_bytes(
            serialization.Encoding.PEM,
            serialization.PrivateFormat.PKCS8,
            serialization.NoEncryption(),
        )
        key_path.write_bytes(pem)
        _chmod_private(key_path, stat.S_IRUSR | stat.S_IWUSR)

    cert2_pem = cert2_path.read_bytes() if cert2_path.exists() else None
    cert3_pem = cert3_path.read_bytes() if cert3_path.exists() else None

    return DeviceIdentity(
        root=identity_dir,
        device_digest=digest,
        uni_did=uni_did,
        private_key=key,
        cert2_pem=cert2_pem,
        cert3_pem=cert3_pem,
        device_type=device_type,
    )


def extract_cert_pem(resp: Dict[str, object], label: str) -> bytes:
    """Extracts and validates a PEM certificate from Xiaomi Cloud PKI RPC responses.

    Live endpoints return `{"code": 0, "result": {"cert": "-----BEGIN CERTIFICATE-----..."}}`,
    while some older/mocked variants may return `result` directly as a PEM string.
    """
    code = int(resp.get("code", -1))
    if code != 0:
        raise CloudPKIError(f"{label} failed (code={code})")
    res = resp.get("result")
    text = ""
    if isinstance(res, dict):
        for key in ("cert", "lv2Cert", "certPem", "data"):
            val = res.get(key)
            if isinstance(val, str) and val.strip():
                text = val
                break
    elif isinstance(res, str) and res.strip():
        text = res
    if not text:
        raise CloudPKIError(f"{label} missing cert field (code={code})")
    if "\\n" in text and "\n" not in text:
        text = text.replace("\\n", "\n")
    pem = text.strip().encode("ascii") + b"\n"
    try:
        x509.load_pem_x509_certificate(pem)
    except Exception as exc:
        raise CloudPKIError(f"{label} returned invalid PEM certificate") from exc
    return pem


def enroll_certificates(
    identity: DeviceIdentity,
    passport_session: PassportSession,
    *,
    http_session: Optional[requests.Session] = None,
    origin: str = CLOUD_ORIGIN,
) -> DeviceIdentity:
    """Fetches Cert2 intermediate CA and enrolls a fresh NAS Cert3 leaf certificate."""
    r2 = call_miot_rpc(
        passport_session, URI_CERT2, {}, http_session=http_session, origin=origin
    )
    cert2_pem = extract_cert_pem(r2, "lv2Cert")

    csr_pem = create_csr_pem(
        passport_session.user_id,
        identity.device_digest,
        identity.private_key,
        identity.device_type,
    )
    payload = build_cert3_payload(identity.did_encoded, csr_pem, identity.device_type)
    r3 = call_miot_rpc(
        passport_session, URI_CERT3, payload, http_session=http_session, origin=origin
    )
    cert3_pem = extract_cert_pem(r3, "lyra/getCert")

    cert2_path = identity.root / "cert2.pem"
    cert3_path = identity.root / "cert3.pem"
    cert2_path.write_bytes(cert2_pem)
    cert3_path.write_bytes(cert3_pem)
    _chmod_private(cert2_path, stat.S_IRUSR | stat.S_IWUSR)
    _chmod_private(cert3_path, stat.S_IRUSR | stat.S_IWUSR)

    identity.cert2_pem = cert2_pem
    identity.cert3_pem = cert3_pem
    return identity


def delete_cloud_device(
    identity: DeviceIdentity,
    passport_session: PassportSession,
    *,
    http_session: Optional[requests.Session] = None,
    origin: str = CLOUD_ORIGIN,
) -> Dict[str, object]:
    return call_miot_rpc(
        passport_session,
        URI_DELETE_DEVICE,
        {"did": identity.did_encoded},
        http_session=http_session,
        origin=origin,
    )


def pull_device_directory(
    identity: DeviceIdentity,
    passport_session: PassportSession,
    *,
    http_session: Optional[requests.Session] = None,
    origin: str = CLOUD_ORIGIN,
    limit: int = 100,
) -> Dict[str, object]:
    return call_miot_rpc(
        passport_session,
        URI_PULL_DEVICES,
        build_pull_devices_payload(identity.did_encoded, limit=limit),
        http_session=http_session,
        origin=origin,
    )
