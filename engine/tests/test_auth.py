"""Unit tests for Layer 5 AccountPair mutual auth, UidFeature, and VerifiedKeyCache."""

from __future__ import annotations

import datetime

import pytest
from cryptography import x509
from cryptography.hazmat.primitives import hashes, serialization
from cryptography.hazmat.primitives.asymmetric import ec
from cryptography.x509.oid import NameOID

from hypervault_engine.auth import (
    AccountPairClient,
    AccountPairServer,
    AuthError,
    VerifiedKeyCache,
    build_uid_feature,
    verify_uid_feature,
)
from hypervault_engine.cloud_pki import build_cert_cn


def make_test_ca_and_leaf(user_id: str, digest: bytes, device_type: int):
    now = datetime.datetime.now(datetime.timezone.utc)
    ca_key = ec.generate_private_key(ec.SECP256R1())
    ca_name = x509.Name([x509.NameAttribute(NameOID.COMMON_NAME, "Test Mijia Cert2")])
    ca_cert = (
        x509.CertificateBuilder()
        .subject_name(ca_name)
        .issuer_name(ca_name)
        .public_key(ca_key.public_key())
        .serial_number(x509.random_serial_number())
        .not_valid_before(now - datetime.timedelta(days=1))
        .not_valid_after(now + datetime.timedelta(days=30))
        .add_extension(x509.BasicConstraints(ca=True, path_length=1), critical=True)
        .add_extension(
            x509.KeyUsage(
                digital_signature=True,
                key_cert_sign=True,
                crl_sign=True,
                content_commitment=False,
                key_encipherment=False,
                data_encipherment=False,
                key_agreement=False,
                encipher_only=False,
                decipher_only=False,
            ),
            critical=True,
        )
        .sign(ca_key, hashes.SHA256())
    )
    leaf_key = ec.generate_private_key(ec.SECP256R1())
    cn = build_cert_cn(user_id, digest, device_type)
    try:
        attr = x509.NameAttribute(NameOID.COMMON_NAME, cn, _validate=False)
    except TypeError:
        attr = x509.NameAttribute(NameOID.COMMON_NAME, cn)
    leaf_cert = (
        x509.CertificateBuilder()
        .subject_name(x509.Name([attr]))
        .issuer_name(ca_name)
        .public_key(leaf_key.public_key())
        .serial_number(x509.random_serial_number())
        .not_valid_before(now - datetime.timedelta(days=1))
        .not_valid_after(now + datetime.timedelta(days=30))
        .add_extension(x509.BasicConstraints(ca=False, path_length=None), critical=True)
        .sign(ca_key, hashes.SHA256())
    )
    return ca_cert, leaf_cert.public_bytes(serialization.Encoding.DER), leaf_key


def make_leaf_with_ca(ca_cert: x509.Certificate, ca_key, user_id: str, digest: bytes, device_type: int):
    now = datetime.datetime.now(datetime.timezone.utc)
    leaf_key = ec.generate_private_key(ec.SECP256R1())
    cn = build_cert_cn(user_id, digest, device_type)
    try:
        attr = x509.NameAttribute(NameOID.COMMON_NAME, cn, _validate=False)
    except TypeError:
        attr = x509.NameAttribute(NameOID.COMMON_NAME, cn)
    leaf_cert = (
        x509.CertificateBuilder()
        .subject_name(x509.Name([attr]))
        .issuer_name(ca_cert.subject)
        .public_key(leaf_key.public_key())
        .serial_number(x509.random_serial_number())
        .not_valid_before(now - datetime.timedelta(days=1))
        .not_valid_after(now + datetime.timedelta(days=30))
        .add_extension(x509.BasicConstraints(ca=False, path_length=None), critical=True)
        .sign(ca_key, hashes.SHA256())
    )
    return leaf_cert.public_bytes(serialization.Encoding.DER), leaf_key


def _make_shared_ca():
    now = datetime.datetime.now(datetime.timezone.utc)
    ca_key = ec.generate_private_key(ec.SECP256R1())
    ca_name = x509.Name([x509.NameAttribute(NameOID.COMMON_NAME, "Shared Mijia Cert2")])
    ca_cert = (
        x509.CertificateBuilder()
        .subject_name(ca_name)
        .issuer_name(ca_name)
        .public_key(ca_key.public_key())
        .serial_number(x509.random_serial_number())
        .not_valid_before(now - datetime.timedelta(days=1))
        .not_valid_after(now + datetime.timedelta(days=30))
        .add_extension(x509.BasicConstraints(ca=True, path_length=1), critical=True)
        .sign(ca_key, hashes.SHA256())
    )
    return ca_cert, ca_key


def test_uid_feature():
    wire = build_uid_feature("100001234")
    assert verify_uid_feature(wire, "100001234")
    assert not verify_uid_feature(wire, "999999999")


def test_account_pair_mutual_handshake_succeeds():
    ca_cert, ca_key = _make_shared_ca()
    uid = "100008888"
    nas_der, nas_key = make_leaf_with_ca(ca_cert, ca_key, uid, b"\x01" * 32, 20)
    phone_der, phone_key = make_leaf_with_ca(ca_cert, ca_key, uid, b"\x02" * 32, 1)

    server = AccountPairServer(
        user_id=uid, cert3_der=nas_der, private_key=nas_key, intermediates=[ca_cert]
    )
    client = AccountPairClient(
        user_id=uid, cert3_der=phone_der, private_key=phone_key, intermediates=[ca_cert]
    )

    m1 = client.start()
    m2 = server.handle_frame(m1)
    m3 = client.handle_server_notify(m2)
    m4 = server.handle_frame(m3)
    res_c = client.handle_server_finished(m4)

    assert server.complete and server.result is not None
    assert server.result.session_key == res_c.session_key
    assert server.result.ticket_key == res_c.ticket_key
    assert server.result.peer_identity.device_type == 1


def test_account_pair_rejects_different_xiaomi_account():
    ca_cert, ca_key = _make_shared_ca()
    nas_der, nas_key = make_leaf_with_ca(ca_cert, ca_key, "100001111", b"\x01" * 32, 20)
    other_der, other_key = make_leaf_with_ca(ca_cert, ca_key, "100009999", b"\x02" * 32, 1)

    server = AccountPairServer(
        user_id="100001111", cert3_der=nas_der, private_key=nas_key, intermediates=[ca_cert]
    )
    client = AccountPairClient(
        user_id="100009999", cert3_der=other_der, private_key=other_key, intermediates=[ca_cert]
    )
    m1 = client.start()
    m2 = server.handle_frame(m1)
    with pytest.raises(AuthError, match="account_mismatch"):
        client.handle_server_notify(m2)


def test_verified_key_cache_replay_and_ttl():
    from hypervault_engine.auth import aes_gcm_seal

    cache = VerifiedKeyCache(ttl_seconds=10.0, max_entries=2)
    tkey = bytes(range(32))
    cache.remember("ABCD1234", tkey, now=100.0)
    ticket = aes_gcm_seal(tkey, b"reauth-ok")
    assert cache.verify_cached("abcd1234", ticket, now=105.0) == b"reauth-ok"
    # Replay must be rejected
    assert cache.verify_cached("abcd1234", ticket, now=105.5) is None
    # Expired entry rejected
    ticket2 = aes_gcm_seal(tkey, b"reauth-2")
    assert cache.verify_cached("abcd1234", ticket2, now=120.0) is None


def test_account_pair_mirrors_non_default_family_and_shape_has_no_secrets():
    from hypervault_engine.protobuf_wire import describe_protobuf_shape

    ca_cert, ca_key = _make_shared_ca()
    uid = "100008888"
    nas_der, nas_key = make_leaf_with_ca(ca_cert, ca_key, uid, b"\x01" * 32, 20)
    phone_der, phone_key = make_leaf_with_ca(ca_cert, ca_key, uid, b"\x02" * 32, 1)

    server = AccountPairServer(
        user_id=uid, cert3_der=nas_der, private_key=nas_key, intermediates=[ca_cert]
    )
    client = AccountPairClient(
        user_id=uid, cert3_der=phone_der, private_key=phone_key, intermediates=[ca_cert], family=5
    )

    m1 = client.start()
    shape = describe_protobuf_shape(m1)
    assert "f1=5" in shape
    assert "bytes(32)" in shape
    assert "f5=bytes(69)" in shape
    assert "bytes(65)" in describe_protobuf_shape(m1, max_depth=4)
    assert client._client_random.hex() not in shape
    assert client._client_pub.hex() not in shape

    m2 = server.handle_frame(m1)
    m3 = client.handle_server_notify(m2)
    m4 = server.handle_frame(m3)
    res_c = client.handle_server_finished(m4)

    assert server.complete and server.result is not None
    assert server._family == 5
    assert server.result.session_key == res_c.session_key


def test_account_pair_mirrors_hyperos4_f1_f2_envelope_and_decodes_peer_error():
    from hypervault_engine import protobuf_wire as pb

    ca_cert, ca_key = _make_shared_ca()
    uid = "100008888"
    nas_der, nas_key = make_leaf_with_ca(ca_cert, ca_key, uid, b"\x01" * 32, 20)
    phone_der, phone_key = make_leaf_with_ca(ca_cert, ca_key, uid, b"\x02" * 32, 1)

    server = AccountPairServer(
        user_id=uid, cert3_der=nas_der, private_key=nas_key, intermediates=[ca_cert]
    )
    client = AccountPairClient(
        user_id=uid,
        cert3_der=phone_der,
        private_key=phone_key,
        intermediates=[ca_cert],
        family=2,
        env_type=4,
    )

    m1 = client.start()
    assert len(m1) == 131
    m2 = server.handle_frame(m1)
    assert server._family == 2
    assert server._env_type == 4
    assert server._has_env_type is True
    m3 = client.handle_server_notify(m2)
    m4 = server.handle_frame(m3)
    res_c = client.handle_server_finished(m4)
    assert server.complete and server.result is not None
    assert server.result.session_key == res_c.session_key

    # Verify peer ErrorMessage decoding
    err_env = (
        pb.encode_uint(1, 2)
        + pb.encode_uint(2, 1)
        + pb.encode_message(3, pb.encode_uint(1, 3) + pb.encode_bytes(2, b"invalid msg type"))
    )
    server2 = AccountPairServer(
        user_id=uid, cert3_der=nas_der, private_key=nas_key, intermediates=[ca_cert]
    )
    with pytest.raises(AuthError, match="code=3.*invalid msg type"):
        server2.handle_frame(err_env)


def test_account_auth_non_pair_envelope_triggers_fallback_and_encodes_error():
    from hypervault_engine import protobuf_wire as pb
    from hypervault_engine.auth import AuthFallbackNeeded, _decode_pair_envelope, encode_auth_error

    ca_cert, ca_key = _make_shared_ca()
    uid = "100008888"
    nas_der, nas_key = make_leaf_with_ca(ca_cert, ca_key, uid, b"\x01" * 32, 20)
    server = AccountPairServer(
        user_id=uid, cert3_der=nas_der, private_key=nas_key, intermediates=[ca_cert], issue_ticket=False
    )
    non_pair = (
        pb.encode_uint(1, 2)
        + pb.encode_uint(2, 3)
        + pb.encode_message(5, pb.encode_uint(1, 1) + pb.encode_uint(2, 1))
    )
    with pytest.raises(AuthFallbackNeeded) as exc_info:
        server.handle_frame(non_pair)
    assert exc_info.value.family == 2

    err_wire = encode_auth_error(3, "fallback_pair", family=2)
    with pytest.raises(AuthError, match="code=3.*fallback_pair"):
        _decode_pair_envelope(err_wire)
