"""Layer 5: UidFeature, 4-step AccountPair mutual auth, ConnectionCipher, and VerifiedKeyCache."""

from __future__ import annotations

import base64
from datetime import datetime, timezone
import hashlib
import secrets
import time
from dataclasses import dataclass
from typing import Dict, List, Optional, Tuple

from cryptography import x509
from cryptography.exceptions import InvalidSignature
from cryptography.hazmat.primitives import hashes, serialization
from cryptography.hazmat.primitives.asymmetric import ec
from cryptography.hazmat.primitives.ciphers.aead import AESGCM
from cryptography.hazmat.primitives.kdf.hkdf import HKDF
from cryptography.x509.oid import NameOID

from . import protobuf_wire as pb
from .cloud_pki import PINNED_CERT2_SHA256

SESSION_SALT = bytes.fromhex("329bfc53393655d75ab08398ca9191effaa337f2e0beb573b1f9a3d015576480")
TICKET_SALT = bytes.fromhex("7a83e2dc8e9a9337c78ec135fc399dc3705696e3949e4977ddb2d167feb00811")

MAX_AUTH_FRAME_BYTES = 128 * 1024
MAX_CONNECTION_BYTES = 64 * 1024 * 1024
ECDSA_SHA256_OID = "1.2.840.10045.4.3.2"


class AuthError(RuntimeError):
    """Categorical authentication error that never leaks secrets or certificates."""


class AuthFallbackNeeded(AuthError):
    """Raised for non-AccountPair auth envelopes (e.g. cached-ticket AccountAuth)."""

    def __init__(self, message: str, *, family: int = 2, env_type: int = 0) -> None:
        super().__init__(message)
        self.family = family
        self.env_type = env_type


def encode_auth_error(code: int, message: str, *, family: int = 2) -> bytes:
    """Encode an AuthEnvelope ErrorMessage (f1=family, f2=1, f3={f1=code, f2=msg})."""
    return (
        pb.encode_uint(1, family)
        + pb.encode_uint(2, 1)
        + pb.encode_message(3, pb.encode_uint(1, code) + pb.encode_bytes(2, message.encode("utf-8")))
    )


# ---------------------------------------------------------------------------
# AES-256-GCM record cipher (nonce 12B || ciphertext || tag 16B, empty AAD)
# ---------------------------------------------------------------------------


def aes_gcm_seal(key: bytes, plaintext: bytes, *, nonce: Optional[bytes] = None) -> bytes:
    if len(key) != 32:
        raise AuthError("key_must_be_32_bytes")
    if len(plaintext) > MAX_CONNECTION_BYTES:
        raise AuthError("plaintext_too_large")
    iv = nonce if nonce is not None else secrets.token_bytes(12)
    if len(iv) != 12:
        raise AuthError("nonce_must_be_12_bytes")
    return iv + AESGCM(key).encrypt(iv, plaintext, None)


def aes_gcm_open(key: bytes, record: bytes) -> bytes:
    if len(key) != 32:
        raise AuthError("key_must_be_32_bytes")
    if len(record) < 28 or len(record) > MAX_CONNECTION_BYTES + 28:
        raise AuthError("invalid_ciphertext_length")
    try:
        return AESGCM(key).decrypt(record[:12], record[12:], None)
    except Exception as exc:
        raise AuthError("authentication_failed") from exc


class ConnectionCipher:
    def __init__(self, encrypt_key: bytes, decrypt_key: Optional[bytes] = None) -> None:
        if len(encrypt_key) != 32:
            raise AuthError("encrypt_key_must_be_32_bytes")
        dk = encrypt_key if decrypt_key is None else decrypt_key
        if len(dk) != 32:
            raise AuthError("decrypt_key_must_be_32_bytes")
        self._enc = encrypt_key
        self._dec = dk

    def encrypt(self, plaintext: bytes) -> bytes:
        return aes_gcm_seal(self._enc, plaintext)

    def decrypt(self, ciphertext: bytes) -> bytes:
        return aes_gcm_open(self._dec, ciphertext)


def derive_hkdf_key(salt: bytes, ecdh_secret: bytes, client_random: bytes, server_random: bytes) -> bytes:
    return HKDF(
        algorithm=hashes.SHA256(),
        length=32,
        salt=salt,
        info=client_random + server_random,
    ).derive(ecdh_secret)


# ---------------------------------------------------------------------------
# UidFeature (same-account quick recognition)
# ---------------------------------------------------------------------------


def build_uid_feature(user_id: str, *, nonce: Optional[bytes] = None) -> bytes:
    rand8 = nonce if nonce is not None else secrets.token_bytes(8)
    uid_sha = hashlib.sha256(user_id.encode("utf-8")).digest()
    digest = hashlib.sha256(rand8 + uid_sha).digest()
    return pb.encode_bytes(1, rand8) + pb.encode_bytes(2, digest)


def verify_uid_feature(wire: bytes, user_id: str) -> bool:
    if not wire:
        return False
    try:
        m = pb.decode_map(wire, max_bytes=256)
        rand8 = pb.first_bytes(m, 1)
        digest = pb.first_bytes(m, 2)
    except pb.ProtobufError:
        return False
    if len(rand8) != 8 or len(digest) != 32:
        return False
    uid_sha = hashlib.sha256(user_id.encode("utf-8")).digest()
    expected = hashlib.sha256(rand8 + uid_sha).digest()
    return secrets.compare_digest(digest, expected)


# ---------------------------------------------------------------------------
# X.509 Certificate Parsing & Verification
# ---------------------------------------------------------------------------


@dataclass(frozen=True)
class CertIdentity:
    peer_did: str
    account_hash: str
    device_type: int
    ability: int


def parse_lyra_cn(cn: str) -> CertIdentity:
    parts = cn.split(".")
    if len(parts) not in (4, 5) or parts[0] != "lyra":
        raise AuthError("invalid_certificate_identity")
    acct_hash = parts[1]
    peer_did = parts[2]
    type_text = parts[3]
    ability_text = parts[4] if len(parts) == 5 else "0"
    if not type_text.isascii() or not type_text.isdecimal():
        raise AuthError("invalid_certificate_type")
    if not ability_text.isascii() or not ability_text.isdecimal():
        raise AuthError("invalid_certificate_ability")
    device_type = int(type_text)
    ability = int(ability_text)
    if not 0 < device_type <= 0xFFFFFFFF or not 0 <= ability <= 0xFFFFFFFF:
        raise AuthError("invalid_certificate_type_or_ability")
    return CertIdentity(peer_did=peer_did, account_hash=acct_hash, device_type=device_type, ability=ability)


def _extract_cn(cert: x509.Certificate) -> str:
    attrs = cert.subject.get_attributes_for_oid(NameOID.COMMON_NAME)
    if not attrs:
        raise AuthError("missing_certificate_cn")
    return str(attrs[0].value)


def _load_cert(cert_bytes: bytes) -> x509.Certificate:
    try:
        if b"-----BEGIN CERTIFICATE-----" in cert_bytes:
            return x509.load_pem_x509_certificate(cert_bytes)
        return x509.load_der_x509_certificate(cert_bytes)
    except Exception as exc:
        raise AuthError("malformed_certificate") from exc


def _check_validity(cert: x509.Certificate, now_unix: float) -> None:
    if hasattr(cert, "not_valid_before_utc"):
        before = cert.not_valid_before_utc.timestamp()
        after = cert.not_valid_after_utc.timestamp()
    else:
        before = cert.not_valid_before.replace(tzinfo=timezone.utc).timestamp()
        after = cert.not_valid_after.replace(tzinfo=timezone.utc).timestamp()
    if not (before <= now_unix <= after):
        raise AuthError("certificate_expired_or_not_yet_valid")


def _is_ca_cert(cert: x509.Certificate) -> bool:
    try:
        bc = cert.extensions.get_extension_for_class(x509.BasicConstraints).value
        if bc.ca:
            return True
    except x509.ExtensionNotFound:
        pass
    try:
        ku = cert.extensions.get_extension_for_class(x509.KeyUsage).value
        if ku.key_cert_sign:
            return True
    except x509.ExtensionNotFound:
        pass
    return False


def _verify_cert_signature(cert: x509.Certificate, issuer: x509.Certificate) -> bool:
    if cert.signature_algorithm_oid.dotted_string != ECDSA_SHA256_OID:
        return False
    pub = issuer.public_key()
    if not isinstance(pub, ec.EllipticCurvePublicKey) or not isinstance(pub.curve, ec.SECP256R1):
        return False
    try:
        pub.verify(cert.signature, cert.tbs_certificate_bytes, ec.ECDSA(hashes.SHA256()))
        return True
    except InvalidSignature:
        return False


def verify_peer_certificate(
    cert_bytes: bytes,
    local_user_id: str,
    *,
    intermediates: List[x509.Certificate] = (),
    pinned_intermediate_sha256=PINNED_CERT2_SHA256,
    expected_peer_type: Optional[int] = None,
    now_unix: Optional[float] = None,
) -> Tuple[CertIdentity, ec.EllipticCurvePublicKey]:
    now = time.time() if now_unix is None else now_unix
    leaf = _load_cert(cert_bytes)
    _check_validity(leaf, now)

    if _is_ca_cert(leaf):
        raise AuthError("leaf_certificate_is_ca")

    pub = leaf.public_key()
    if not isinstance(pub, ec.EllipticCurvePublicKey) or not isinstance(pub.curve, ec.SECP256R1):
        raise AuthError("peer_signing_key_must_be_p256")

    # Verify chain against caller-supplied intermediates / pinned Cert2 SHA-256
    verified_issuer = False
    for issuer in intermediates:
        issuer_der = issuer.public_bytes(serialization.Encoding.DER)
        issuer_fp = hashlib.sha256(issuer_der).hexdigest().lower()
        if leaf.issuer != issuer.subject:
            continue
        if not (_is_ca_cert(issuer) or issuer_fp in pinned_intermediate_sha256):
            continue
        _check_validity(issuer, now)
        if _verify_cert_signature(leaf, issuer):
            verified_issuer = True
            break
    if not verified_issuer:
        raise AuthError("untrusted_certificate_chain")

    ident = parse_lyra_cn(_extract_cn(leaf))
    expected_hash = (
        base64.urlsafe_b64encode(
            hashlib.sha256((ident.peer_did + local_user_id).encode("utf-8")).digest()
        )
        .decode("ascii")
        .rstrip("=")
    )
    if not secrets.compare_digest(ident.account_hash, expected_hash):
        raise AuthError("peer_account_mismatch")
    if expected_peer_type is not None and ident.device_type != expected_peer_type:
        raise AuthError("peer_device_type_mismatch")
    return ident, pub


# ---------------------------------------------------------------------------
# AccountPair AuthEnvelope Encoding (family=1, pair=field 6)
# ---------------------------------------------------------------------------


def _encode_suite(
    eph_pub_bytes: bytes,
    random32: bytes,
    suite_id: int = 1,
    cipher: int = 1,
    kex_algo: int = 1,
    kp_type: int = 1,
) -> bytes:
    kp = pb.encode_uint(1, kp_type) + pb.encode_bytes(2, eph_pub_bytes)
    return (
        pb.encode_uint(1, suite_id)
        + pb.encode_bytes(2, random32)
        + pb.encode_uint(3, kex_algo)
        + pb.encode_uint(4, cipher)
        + pb.encode_message(5, kp)
    )


def _decode_suite(data: bytes) -> Tuple[bytes, bytes, int, int, int, int]:
    m = pb.decode_map(data)
    suite_id = pb.first_uint(m, 1)
    random32 = pb.first_bytes(m, 2)
    kex_algo = pb.first_uint(m, 3)
    cipher = pb.first_uint(m, 4)
    kp_raw = pb.first_bytes(m, 5)
    if len(random32) != 32 or not kp_raw:
        raise AuthError("invalid_handshake_material")
    kp = pb.decode_map(kp_raw)
    kp_type = pb.first_uint(kp, 1)
    point = pb.first_bytes(kp, 2)
    if len(point) != 65 or point[0] != 0x04:
        raise AuthError("invalid_ec_point")
    return random32, point, suite_id, kex_algo, cipher, kp_type


def _encode_flag(enabled: bool) -> bytes:
    return pb.encode_bool(1, enabled, omit_false=False)


def _encode_pair_envelope(
    kind: int,
    field_number: int,
    body: bytes,
    *,
    family: int = 1,
    env_type: int = 0,
    has_env_type: bool = False,
    pair_field: int = 6,
) -> bytes:
    pair_msg = pb.encode_uint(1, kind) + pb.encode_message(field_number, body)
    parts: List[bytes] = []
    if family != 0:
        parts.append(pb.encode_uint(1, family))
    if has_env_type:
        parts.append(pb.encode_uint(2, env_type, omit_zero=False))
    parts.append(pb.encode_message(pair_field, pair_msg))
    return b"".join(parts)


def _decode_pair_envelope(data: bytes) -> Tuple[int, int, bool, int, int, Dict[int, List[pb.Field]]]:
    if len(data) > MAX_AUTH_FRAME_BYTES:
        raise AuthError("auth_frame_too_large")
    env = pb.decode_map(data)
    family = pb.first_uint(env, 1)
    has_env_type = False
    env_type = 0
    if 2 in env and env[2][-1].wire_type == pb.WIRE_VARINT:
        has_env_type = True
        env_type = pb.first_uint(env, 2)

    if has_env_type and env_type == 1 and 3 in env and 6 not in env:
        err_raw = pb.first_bytes(env, 3)
        try:
            em = pb.decode_map(err_raw)
            err_code = pb.first_uint(em, 1)
            err_msg = pb.first_bytes(em, 2).decode("utf-8", errors="replace")[:128]
        except Exception:
            err_code = -1
            err_msg = "undecodable"
        raise AuthError(f"peer_auth_error(code={err_code},msg={err_msg!r})")

    pair_field = 0
    pair_raw = b""
    if 6 in env:
        cand = pb.first_bytes(env, 6)
        if cand:
            pair_field = 6
            pair_raw = cand
    if not pair_raw:
        raise AuthFallbackNeeded(
            f"non_pair_auth_envelope(family={family},env_type={env_type})",
            family=family,
            env_type=env_type,
        )
    pm = pb.decode_map(pair_raw)
    kind = pb.first_uint(pm, 1)
    return family, env_type, has_env_type, pair_field, kind, pm


def _encode_credential(cert_der: bytes, signature: bytes) -> bytes:
    return pb.encode_bytes(1, cert_der) + pb.encode_bytes(2, signature)


def _decode_credential(data: bytes) -> Tuple[bytes, bytes]:
    m = pb.decode_map(data)
    cert = pb.first_bytes(m, 1)
    sig = pb.first_bytes(m, 2)
    if not cert or not sig:
        raise AuthError("invalid_credential_payload")
    return cert, sig


@dataclass
class AuthResult:
    session_key: bytes
    ticket_key: Optional[bytes]
    peer_identity: CertIdentity
    peer_public_key: ec.EllipticCurvePublicKey


class AccountPairServer:
    """Responder state machine for the 4-step AccountPairHandshake."""

    def __init__(
        self,
        *,
        user_id: str,
        cert3_der: bytes,
        private_key: ec.EllipticCurvePrivateKey,
        intermediates: List[x509.Certificate],
        expected_peer_type: Optional[int] = None,
        issue_ticket: bool = True,
    ) -> None:
        self._user_id = user_id
        self._cert3_der = cert3_der
        self._priv = private_key
        self._intermediates = list(intermediates)
        self._expected_peer_type = expected_peer_type
        self._issue_ticket = issue_ticket

        self._state = "NEW"
        self._family: int = 1
        self._env_type: int = 0
        self._has_env_type: bool = False
        self._pair_field: int = 6
        self._suite_id: int = 1
        self._kex_algo: int = 1
        self._cipher: int = 1
        self._kp_type: int = 1
        self._eph: Optional[ec.EllipticCurvePrivateKey] = None
        self._client_random = b""
        self._server_random = b""
        self._client_pub = b""
        self._server_pub = b""
        self._ecdh_secret = b""
        self._peer_ticket_cap = False
        self.result: Optional[AuthResult] = None

    @property
    def complete(self) -> bool:
        return self._state == "COMPLETE" and self.result is not None

    def handle_frame(self, wire: bytes) -> bytes:
        family, env_type, has_env_type, pair_field, kind, pm = _decode_pair_envelope(wire)

        if kind == 1:
            if self._state != "NEW":
                raise AuthError("unexpected_session_state")
            self._family = family
            self._env_type = env_type
            self._has_env_type = has_env_type
            self._pair_field = pair_field
            notify_raw = pb.first_bytes(pm, 2)
            nm = pb.decode_map(notify_raw)
            (
                self._client_random,
                self._client_pub,
                self._suite_id,
                self._kex_algo,
                self._cipher,
                self._kp_type,
            ) = _decode_suite(pb.first_bytes(nm, 1))
            if 2 in nm:
                f2_last = nm[2][-1]
                if f2_last.wire_type == pb.WIRE_BYTES and isinstance(f2_last.value, bytes):
                    self._peer_ticket_cap = pb.first_bool(pb.decode_map(f2_last.value), 1)
                elif f2_last.wire_type == pb.WIRE_VARINT:
                    self._peer_ticket_cap = pb.first_bool(nm, 2)

            try:
                peer_eph_pub = ec.EllipticCurvePublicKey.from_encoded_point(
                    ec.SECP256R1(), self._client_pub
                )
            except ValueError as exc:
                raise AuthError("invalid_peer_ephemeral_key") from exc

            self._eph = ec.generate_private_key(ec.SECP256R1())
            self._server_pub = self._eph.public_key().public_bytes(
                serialization.Encoding.X962,
                serialization.PublicFormat.UncompressedPoint,
            )
            self._server_random = secrets.token_bytes(32)
            self._ecdh_secret = self._eph.exchange(ec.ECDH(), peer_eph_pub)

            sig = self._priv.sign(
                self._server_pub + self._client_pub, ec.ECDSA(hashes.SHA256())
            )
            enc_cred = aes_gcm_seal(
                self._ecdh_secret, _encode_credential(self._cert3_der, sig)
            )
            issue_cap = bool(self._peer_ticket_cap and self._issue_ticket)
            reply_body = (
                pb.encode_message(
                    1,
                    _encode_suite(
                        self._server_pub,
                        self._server_random,
                        suite_id=self._suite_id,
                        cipher=self._cipher,
                        kex_algo=self._kex_algo,
                        kp_type=self._kp_type,
                    ),
                )
                + pb.encode_bytes(2, enc_cred)
                + pb.encode_message(3, _encode_flag(issue_cap))
                + pb.encode_message(4, _encode_flag(False))
            )
            self._state = "WAIT_CLIENT_FINISHED"
            return _encode_pair_envelope(
                2,
                3,
                reply_body,
                family=self._family,
                env_type=self._env_type,
                has_env_type=self._has_env_type,
                pair_field=self._pair_field,
            )

        if kind == 3:
            if self._state != "WAIT_CLIENT_FINISHED":
                raise AuthError("unexpected_session_state")
            if (
                family != self._family
                or pair_field != self._pair_field
                or (self._has_env_type and env_type != self._env_type)
            ):
                raise AuthError("handshake_family_mismatch")
            fin_raw = pb.first_bytes(pm, 4)
            fm = pb.decode_map(fin_raw)
            enc_cred = pb.first_bytes(fm, 1)
            if not enc_cred:
                raise AuthError("missing_client_credential")

            cred_plain = aes_gcm_open(self._ecdh_secret, enc_cred)
            peer_cert, peer_sig = _decode_credential(cred_plain)
            ident, peer_pub = verify_peer_certificate(
                peer_cert,
                self._user_id,
                intermediates=self._intermediates,
                expected_peer_type=self._expected_peer_type,
            )
            try:
                peer_pub.verify(
                    peer_sig,
                    self._client_pub + self._server_pub,
                    ec.ECDSA(hashes.SHA256()),
                )
            except InvalidSignature as exc:
                raise AuthError("peer_signature_invalid") from exc

            session_key = derive_hkdf_key(
                SESSION_SALT, self._ecdh_secret, self._client_random, self._server_random
            )
            issue_cap = bool(self._peer_ticket_cap and self._issue_ticket)
            ticket_key = (
                derive_hkdf_key(
                    TICKET_SALT, self._ecdh_secret, self._client_random, self._server_random
                )
                if issue_cap
                else None
            )
            proof = aes_gcm_seal(session_key, self._ecdh_secret + self._server_pub)
            self.result = AuthResult(
                session_key=session_key,
                ticket_key=ticket_key,
                peer_identity=ident,
                peer_public_key=peer_pub,
            )
            self._state = "COMPLETE"
            return _encode_pair_envelope(
                4,
                5,
                pb.encode_bytes(1, proof),
                family=self._family,
                env_type=self._env_type,
                has_env_type=self._has_env_type,
                pair_field=self._pair_field,
            )

        raise AuthError(f"unsupported_handshake_kind_{kind}")


class AccountPairClient:
    """Initiator state machine used by clean-room loopback E2E verification."""

    def __init__(
        self,
        *,
        user_id: str,
        cert3_der: bytes,
        private_key: ec.EllipticCurvePrivateKey,
        intermediates: List[x509.Certificate],
        request_ticket: bool = True,
        family: int = 1,
        env_type: Optional[int] = None,
        pair_field: int = 6,
    ) -> None:
        self._user_id = user_id
        self._cert3_der = cert3_der
        self._priv = private_key
        self._intermediates = list(intermediates)
        self._request_ticket = request_ticket
        self._family = family
        self._has_env_type = env_type is not None
        self._env_type = env_type if env_type is not None else 0
        self._pair_field = pair_field

        self._eph = ec.generate_private_key(ec.SECP256R1())
        self._client_pub = self._eph.public_key().public_bytes(
            serialization.Encoding.X962,
            serialization.PublicFormat.UncompressedPoint,
        )
        self._client_random = secrets.token_bytes(32)
        self._server_pub = b""
        self._server_random = b""
        self._ecdh_secret = b""
        self._session_key = b""
        self._ticket_key: Optional[bytes] = None
        self._peer_ident: Optional[CertIdentity] = None
        self._peer_pub: Optional[ec.EllipticCurvePublicKey] = None
        self.result: Optional[AuthResult] = None

    def start(self) -> bytes:
        notify = (
            pb.encode_message(1, _encode_suite(self._client_pub, self._client_random))
            + pb.encode_message(2, _encode_flag(self._request_ticket))
            + pb.encode_message(3, _encode_flag(False))
        )
        return _encode_pair_envelope(
            1,
            2,
            notify,
            family=self._family,
            env_type=self._env_type,
            has_env_type=self._has_env_type,
            pair_field=self._pair_field,
        )

    def handle_server_notify(self, wire: bytes) -> bytes:
        _family, _env_type, _has_env_type, _pair_field, kind, pm = _decode_pair_envelope(wire)
        if kind != 2:
            raise AuthError("expected_server_notify")
        rm = pb.decode_map(pb.first_bytes(pm, 3))
        self._server_random, self._server_pub, _suite_id, _kex_algo, _cipher, _kp_type = _decode_suite(
            pb.first_bytes(rm, 1)
        )
        enc_cred = pb.first_bytes(rm, 2)
        server_eph = ec.EllipticCurvePublicKey.from_encoded_point(ec.SECP256R1(), self._server_pub)
        self._ecdh_secret = self._eph.exchange(ec.ECDH(), server_eph)
        peer_cert, peer_sig = _decode_credential(aes_gcm_open(self._ecdh_secret, enc_cred))
        ident, peer_pub = verify_peer_certificate(
            peer_cert, self._user_id, intermediates=self._intermediates
        )
        try:
            peer_pub.verify(
                peer_sig, self._server_pub + self._client_pub, ec.ECDSA(hashes.SHA256())
            )
        except InvalidSignature as exc:
            raise AuthError("server_signature_invalid") from exc

        self._peer_ident = ident
        self._peer_pub = peer_pub
        self._session_key = derive_hkdf_key(
            SESSION_SALT, self._ecdh_secret, self._client_random, self._server_random
        )
        if self._request_ticket:
            self._ticket_key = derive_hkdf_key(
                TICKET_SALT, self._ecdh_secret, self._client_random, self._server_random
            )
        sig = self._priv.sign(
            self._client_pub + self._server_pub, ec.ECDSA(hashes.SHA256())
        )
        enc_client = aes_gcm_seal(self._ecdh_secret, _encode_credential(self._cert3_der, sig))
        return _encode_pair_envelope(
            3,
            4,
            pb.encode_bytes(1, enc_client),
            family=self._family,
            env_type=self._env_type,
            has_env_type=self._has_env_type,
            pair_field=self._pair_field,
        )

    def handle_server_finished(self, wire: bytes) -> AuthResult:
        _family, _env_type, _has_env_type, _pair_field, kind, pm = _decode_pair_envelope(wire)
        if kind != 4:
            raise AuthError("expected_server_finished")
        proof_enc = pb.first_bytes(pb.decode_map(pb.first_bytes(pm, 5)), 1)
        plain = aes_gcm_open(self._session_key, proof_enc)
        if plain != self._ecdh_secret + self._server_pub:
            raise AuthError("server_proof_mismatch")
        assert self._peer_ident is not None and self._peer_pub is not None
        self.result = AuthResult(
            session_key=self._session_key,
            ticket_key=self._ticket_key,
            peer_identity=self._peer_ident,
            peer_public_key=self._peer_pub,
        )
        return self.result


# ---------------------------------------------------------------------------
# Bounded CachedKey store for Quick Re-Auth (TTL 900s, max 32 entries)
# ---------------------------------------------------------------------------


@dataclass
class CachedTicket:
    peer_short_id: str
    ticket_key: bytes
    created_at: float
    uses: int = 0
    seen_nonces: set = None  # type: ignore[assignment]

    def __post_init__(self) -> None:
        if self.seen_nonces is None:
            self.seen_nonces = set()


class VerifiedKeyCache:
    def __init__(self, ttl_seconds: float = 900.0, max_entries: int = 32, max_uses: int = 64) -> None:
        self._ttl = ttl_seconds
        self._max_entries = max_entries
        self._max_uses = max_uses
        self._entries: Dict[str, CachedTicket] = {}

    def _prune(self, now: float) -> None:
        expired = [k for k, v in self._entries.items() if now - v.created_at > self._ttl]
        for k in expired:
            del self._entries[k]
        while len(self._entries) > self._max_entries:
            oldest = min(self._entries.items(), key=lambda item: item[1].created_at)[0]
            del self._entries[oldest]

    def remember(self, peer_short_id: str, ticket_key: bytes, *, now: Optional[float] = None) -> None:
        if len(ticket_key) != 32:
            return
        ts = time.monotonic() if now is None else now
        self._prune(ts)
        self._entries[peer_short_id.lower()] = CachedTicket(
            peer_short_id=peer_short_id.lower(), ticket_key=ticket_key, created_at=ts
        )

    def verify_cached(
        self, peer_short_id: str, cached_inner_wire: bytes, *, now: Optional[float] = None
    ) -> Optional[bytes]:
        ts = time.monotonic() if now is None else now
        self._prune(ts)
        entry = self._entries.get(peer_short_id.lower())
        if entry is None or len(cached_inner_wire) < 28:
            return None
        if entry.uses >= self._max_uses:
            del self._entries[peer_short_id.lower()]
            return None
        nonce = cached_inner_wire[:12]
        if nonce in entry.seen_nonces:
            return None
        try:
            plaintext = aes_gcm_open(entry.ticket_key, cached_inner_wire)
        except AuthError:
            return None
        entry.seen_nonces.add(nonce)
        entry.uses += 1
        return plaintext
