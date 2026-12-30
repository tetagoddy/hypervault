"""Unit tests for Layer 2 identity, CSR CN format, and MIoT AES-GCM RPC signing."""

from __future__ import annotations

import base64
import hashlib
import json

from cryptography import x509
from cryptography.hazmat.primitives.asymmetric import ec
from cryptography.hazmat.primitives.ciphers.aead import AESGCM
from cryptography.x509.oid import NameOID

from hypervault_engine.cloud_pki import (
    NAS_DEVICE_TYPE,
    URI_CERT3,
    build_cert_cn,
    compute_account_hash,
    compute_did_encoded,
    compute_did_short,
    create_csr_pem,
    decode_miot_response,
    encode_miot_request,
    load_or_create_identity,
)


def test_identity_generation_and_persistence(tmp_path):
    ident1 = load_or_create_identity(tmp_path / "identity")
    ident2 = load_or_create_identity(tmp_path / "identity")
    assert ident1.device_digest == ident2.device_digest
    assert len(ident1.did_encoded) == 43
    assert len(ident1.did_short) == 8
    assert ident1.did_short == ident1.did_short.upper()
    assert ident1.uni_did == ident2.uni_did
    assert ident1.device_type == NAS_DEVICE_TYPE


def test_long_cn_csr_generation():
    priv = ec.generate_private_key(ec.SECP256R1())
    digest = bytes(range(32))
    uid = "1000001234"
    cn = build_cert_cn(uid, digest, NAS_DEVICE_TYPE)
    did_enc = compute_did_encoded(digest)
    acct_hash = compute_account_hash(did_enc, uid)
    assert cn == f"lyra.{acct_hash}.{did_enc}.20"
    assert len(cn) > 64  # intentionally exceeds X.520 64-char limit

    csr_pem = create_csr_pem(uid, digest, priv, NAS_DEVICE_TYPE)
    csr = x509.load_pem_x509_csr(csr_pem.encode("ascii"))
    assert csr.is_signature_valid
    cn_attrs = csr.subject.get_attributes_for_oid(NameOID.COMMON_NAME)
    assert cn_attrs[0].value == cn
    assert compute_did_short(digest) == "00010203"


def test_miot_request_signature_and_response_decryption():
    ssecurity = base64.b64encode(b"sixteen-byte-key").decode("ascii")
    raw_nonce = bytes(range(12))
    gcm_iv = bytes(range(12, 24))
    payload = {"did": "abc", "deviceType": 20}
    form, key = encode_miot_request(
        URI_CERT3,
        payload,
        ssecurity,
        raw_nonce=raw_nonce,
        gcm_iv=gcm_iv,
        rc4_hash="AbCdEf1234",
    )
    assert set(form.keys()) == {"_nonce", "data", "rc4_hash__", "signature"}
    signed_nonce_b64 = base64.b64encode(key).decode("ascii")
    sig_in = f"POST&{URI_CERT3}&data={form['data']}&rc4_hash__=AbCdEf1234&{signed_nonce_b64}"
    expected_sig = base64.b64encode(hashlib.sha256(sig_in.encode("utf-8")).digest()).decode("ascii")
    assert form["signature"] == expected_sig

    # Decrypt request payload with derived key
    enc = base64.b64decode(form["data"])
    plain = AESGCM(key).decrypt(enc[:12], enc[12:], None)
    assert json.loads(plain.decode("utf-8")) == payload

    # Decrypt simulated cloud response
    reply_iv = b"\x01" * 12
    reply_json = json.dumps({"code": 0, "result": "ok"}).encode("utf-8")
    reply_b64 = base64.b64encode(reply_iv + AESGCM(key).encrypt(reply_iv, reply_json, None)).decode()
    assert decode_miot_response(reply_b64, key) == {"code": 0, "result": "ok"}
