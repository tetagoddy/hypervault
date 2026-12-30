"""Unit tests for Layer 4a pure-Python KCP ARQ session."""

from __future__ import annotations

from hypervault_engine.kcp import KCP_CONV, KcpSession


def test_kcp_ordered_and_fragmented_delivery_with_packet_loss():
    client = KcpSession(conv=KCP_CONV)
    server = KcpSession(conv=KCP_CONV)

    large_msg = bytes((i * 37) & 0xFF for i in range(6000))  # spans 5 fragments
    client.send(b"hello")
    client.send(large_msg)

    c_received = []
    s_received = []
    dropped_once = False

    for t in range(0, 1000, 10):
        for dg in client.update(t):
            if not dropped_once:
                dropped_once = True
                continue  # simulate dropping the very first UDP datagram
            s_received.extend(server.input(dg))
        for dg in server.update(t):
            c_received.extend(client.input(dg))
        if len(s_received) >= 2:
            break

    assert s_received == [b"hello", large_msg]
    assert not client.failed
    assert not server.failed
