"""Layer 4a: Clean-room pure-Python KCP ARQ state machine over UDP.

Header layout (24 bytes, little-endian `<IBBHIIII`):
  conv(u32), cmd(u8), frg(u8), wnd(u16), ts(u32), sn(u32), una(u32), len(u32)
"""

from __future__ import annotations

import struct
from collections import deque
from dataclasses import dataclass, field
from typing import Deque, List, Optional, Tuple

KCP_CONV = 0x12345678
KCP_HEADER = struct.Struct("<IBBHIIII")
KCP_OVERHEAD = KCP_HEADER.size  # 24

CMD_PUSH = 81
CMD_ACK = 82
CMD_WASK = 83
CMD_WINS = 84

DEFAULT_MTU = 1400
DEFAULT_WND = 128
RTO_NDL = 30
RTO_MIN = 100
RTO_DEF = 200
RTO_MAX = 60000
ASK_SEND = 1
ASK_TELL = 2
PROBE_INIT = 7000
PROBE_LIMIT = 120000
UINT32_MASK = 0xFFFFFFFF


def _u32(val: int) -> int:
    return val & UINT32_MASK


def _seq_diff(a: int, b: int) -> int:
    d = (a - b) & UINT32_MASK
    if d >= 0x80000000:
        d -= 0x100000000
    return d


@dataclass
class _Segment:
    conv: int
    cmd: int
    frg: int = 0
    wnd: int = 0
    ts: int = 0
    sn: int = 0
    una: int = 0
    data: bytes = b""
    resendts: int = 0
    rto: int = 0
    fastack: int = 0
    xmit: int = 0

    def encode(self) -> bytes:
        return KCP_HEADER.pack(
            _u32(self.conv),
            self.cmd & 0xFF,
            self.frg & 0xFF,
            self.wnd & 0xFFFF,
            _u32(self.ts),
            _u32(self.sn),
            _u32(self.una),
            len(self.data),
        ) + self.data


class KcpSession:
    """Pure-Python ARQ session compatible with standard KCP wire format."""

    def __init__(
        self,
        conv: int = KCP_CONV,
        *,
        mtu: int = DEFAULT_MTU,
        snd_wnd: int = DEFAULT_WND,
        rcv_wnd: int = DEFAULT_WND,
        nodelay: bool = True,
        interval: int = 10,
        fastresend: int = 2,
        nocwnd: bool = True,
        dead_link: int = 25,
    ) -> None:
        if mtu <= KCP_OVERHEAD + 16:
            raise ValueError("MTU too small for KCP")
        self.conv = _u32(conv)
        self.mtu = mtu
        self.mss = mtu - KCP_OVERHEAD
        self.snd_wnd = max(1, snd_wnd)
        self.rcv_wnd = max(1, rcv_wnd)
        self.rmt_wnd = DEFAULT_WND
        self.cwnd = max(1, snd_wnd)
        self.nodelay = nodelay
        self.interval = max(10, min(5000, interval))
        self.fastresend = fastresend
        self.nocwnd = nocwnd
        self.dead_link = dead_link

        self.snd_una = 0
        self.snd_nxt = 0
        self.rcv_nxt = 0
        self.rx_srtt = 0
        self.rx_rttval = 0
        self.rx_rto = RTO_DEF
        self.rx_minrto = RTO_NDL if nodelay else RTO_MIN

        self.current = 0
        self.ts_flush = self.interval
        self.probe = 0
        self.ts_probe = 0
        self.probe_wait = 0
        self.updated = False
        self.failed = False
        self.failure_reason = ""

        self._snd_queue: Deque[_Segment] = deque()
        self._snd_buf: List[_Segment] = []
        self._rcv_buf: List[_Segment] = []
        self._rcv_queue: Deque[_Segment] = deque()
        self._acklist: List[Tuple[int, int]] = []

    def send(self, data: bytes) -> None:
        if not data:
            return
        if len(data) <= self.mss:
            self._snd_queue.append(_Segment(conv=self.conv, cmd=CMD_PUSH, data=bytes(data)))
            return
        count = (len(data) + self.mss - 1) // self.mss
        if count > 255:
            raise ValueError("KCP message exceeds 255 fragments")
        for i in range(count):
            chunk = data[i * self.mss : (i + 1) * self.mss]
            self._snd_queue.append(
                _Segment(conv=self.conv, cmd=CMD_PUSH, frg=count - i - 1, data=bytes(chunk))
            )

    def _peek_size(self) -> int:
        if not self._rcv_queue:
            return -1
        first = self._rcv_queue[0]
        if first.frg == 0:
            return len(first.data)
        if len(self._rcv_queue) < first.frg + 1:
            return -1
        total = 0
        for seg in self._rcv_queue:
            total += len(seg.data)
            if seg.frg == 0:
                return total
        return -1

    def recv_all(self) -> List[bytes]:
        messages: List[bytes] = []
        while True:
            size = self._peek_size()
            if size < 0:
                break
            buf = bytearray()
            while self._rcv_queue:
                seg = self._rcv_queue.popleft()
                buf += seg.data
                if seg.frg == 0:
                    break
            messages.append(bytes(buf))
            self._move_rcv_buf()
        return messages

    def _move_rcv_buf(self) -> None:
        while self._rcv_buf:
            seg = self._rcv_buf[0]
            if seg.sn == self.rcv_nxt and len(self._rcv_queue) < self.rcv_wnd:
                self._rcv_buf.pop(0)
                self._rcv_queue.append(seg)
                self.rcv_nxt = _u32(self.rcv_nxt + 1)
            else:
                break

    def _update_rto(self, rtt: int) -> None:
        if self.rx_srtt == 0:
            self.rx_srtt = rtt
            self.rx_rttval = max(1, rtt // 2)
        else:
            delta = abs(rtt - self.rx_srtt)
            self.rx_rttval = (3 * self.rx_rttval + delta) // 4
            self.rx_srtt = max(1, (7 * self.rx_srtt + rtt) // 8)
        rto = self.rx_srtt + max(self.interval, 4 * self.rx_rttval)
        self.rx_rto = max(self.rx_minrto, min(RTO_MAX, rto))

    def _parse_una(self, una: int) -> None:
        while self._snd_buf and _seq_diff(una, self._snd_buf[0].sn) > 0:
            self._snd_buf.pop(0)

    def _parse_ack(self, sn: int) -> None:
        if _seq_diff(sn, self.snd_una) < 0 or _seq_diff(sn, self.snd_nxt) >= 0:
            return
        for idx, seg in enumerate(self._snd_buf):
            if seg.sn == sn:
                self._snd_buf.pop(idx)
                return
            if _seq_diff(sn, seg.sn) < 0:
                return

    def _parse_fastack(self, sn: int) -> None:
        if _seq_diff(sn, self.snd_una) < 0 or _seq_diff(sn, self.snd_nxt) >= 0:
            return
        for seg in self._snd_buf:
            if _seq_diff(sn, seg.sn) < 0:
                break
            if sn != seg.sn:
                seg.fastack += 1

    def _shrink_snd_una(self) -> None:
        if self._snd_buf:
            self.snd_una = self._snd_buf[0].sn
        else:
            self.snd_una = self.snd_nxt

    def _insert_rcv(self, newseg: _Segment) -> None:
        sn = newseg.sn
        if _seq_diff(sn, _u32(self.rcv_nxt + self.rcv_wnd)) >= 0 or _seq_diff(sn, self.rcv_nxt) < 0:
            return
        repeat = False
        insert_idx = len(self._rcv_buf)
        for i in range(len(self._rcv_buf) - 1, -1, -1):
            seg = self._rcv_buf[i]
            if seg.sn == sn:
                repeat = True
                break
            if _seq_diff(sn, seg.sn) > 0:
                insert_idx = i + 1
                break
            insert_idx = i
        if not repeat:
            self._rcv_buf.insert(insert_idx, newseg)
        self._move_rcv_buf()

    def _wnd_unused(self) -> int:
        if len(self._rcv_queue) < self.rcv_wnd:
            return self.rcv_wnd - len(self._rcv_queue)
        return 0

    def input(self, datagram: bytes) -> List[bytes]:
        """Consumes one UDP datagram carrying 1+ KCP segments; returns reassembled messages."""
        if not datagram or len(datagram) < KCP_OVERHEAD:
            return []
        offset = 0
        flag = False
        maxack = 0
        has_ack = False

        while offset + KCP_OVERHEAD <= len(datagram):
            conv, cmd, frg, wnd, ts, sn, una, length = KCP_HEADER.unpack_from(datagram, offset)
            offset += KCP_OVERHEAD
            if conv != self.conv:
                break
            if offset + length > len(datagram):
                break
            payload = datagram[offset : offset + length]
            offset += length

            if cmd not in (CMD_PUSH, CMD_ACK, CMD_WASK, CMD_WINS):
                break

            self.rmt_wnd = wnd
            self._parse_una(una)
            self._shrink_snd_una()

            if cmd == CMD_ACK:
                rtt = _seq_diff(self.current, ts)
                if rtt >= 0:
                    self._update_rto(rtt)
                self._parse_ack(sn)
                self._shrink_snd_una()
                if not has_ack:
                    has_ack = True
                    maxack = sn
                elif _seq_diff(sn, maxack) > 0:
                    maxack = sn
                flag = True
            elif cmd == CMD_PUSH:
                if _seq_diff(sn, _u32(self.rcv_nxt + self.rcv_wnd)) < 0:
                    self._acklist.append((sn, ts))
                    if _seq_diff(sn, self.rcv_nxt) >= 0:
                        self._insert_rcv(
                            _Segment(
                                conv=conv, cmd=cmd, frg=frg, wnd=wnd, ts=ts, sn=sn, una=una, data=payload
                            )
                        )
            elif cmd == CMD_WASK:
                self.probe |= ASK_TELL
            elif cmd == CMD_WINS:
                pass

        if has_ack:
            self._parse_fastack(maxack)
        if flag and not self.nocwnd:
            self.cwnd = min(self.rmt_wnd, self.snd_wnd)
        return self.recv_all()

    def _pack_flush(self, out: List[bytes], buf: bytearray, encoded: bytes) -> None:
        if buf and len(buf) + len(encoded) > self.mtu:
            out.append(bytes(buf))
            buf.clear()
        buf += encoded

    def flush(self) -> List[bytes]:
        if not self.updated:
            return []
        out: List[bytes] = []
        buf = bytearray()
        wnd = self._wnd_unused()
        una = self.rcv_nxt

        # 1. Flush ACKs
        for sn, ts in self._acklist:
            seg = _Segment(conv=self.conv, cmd=CMD_ACK, wnd=wnd, ts=ts, sn=sn, una=una)
            self._pack_flush(out, buf, seg.encode())
        self._acklist.clear()

        # 2. Window probing if peer window is 0
        if self.rmt_wnd == 0:
            if self.probe_wait == 0:
                self.probe_wait = PROBE_INIT
                self.ts_probe = self.current + self.probe_wait
            elif _seq_diff(self.current, self.ts_probe) >= 0:
                self.probe_wait = min(PROBE_LIMIT, self.probe_wait + max(self.probe_wait // 2, 1000))
                self.ts_probe = self.current + self.probe_wait
                self.probe |= ASK_SEND
        else:
            self.ts_probe = 0
            self.probe_wait = 0

        if self.probe & ASK_SEND:
            self._pack_flush(out, buf, _Segment(conv=self.conv, cmd=CMD_WASK, wnd=wnd, una=una).encode())
        if self.probe & ASK_TELL:
            self._pack_flush(out, buf, _Segment(conv=self.conv, cmd=CMD_WINS, wnd=wnd, una=una).encode())
        self.probe = 0

        # 3. Move send queue into send buffer within window
        cwnd = min(self.snd_wnd, self.rmt_wnd) if not self.nocwnd else self.snd_wnd
        cwnd = max(1, cwnd)
        while self._snd_queue and _seq_diff(self.snd_nxt, _u32(self.snd_una + cwnd)) < 0:
            seg = self._snd_queue.popleft()
            seg.conv = self.conv
            seg.cmd = CMD_PUSH
            seg.wnd = wnd
            seg.ts = self.current
            seg.sn = self.snd_nxt
            seg.una = una
            seg.resendts = self.current
            seg.rto = self.rx_rto
            seg.fastack = 0
            seg.xmit = 0
            self.snd_nxt = _u32(self.snd_nxt + 1)
            self._snd_buf.append(seg)

        # 4. Transmit new & retransmitted segments
        resent = self.fastresend if self.fastresend > 0 else 0xFFFFFFFF
        rtomin = 0 if self.nodelay else (self.rx_rto >> 3)

        for seg in self._snd_buf:
            need_send = False
            if seg.xmit == 0:
                need_send = True
                seg.xmit = 1
                seg.rto = self.rx_rto
                seg.resendts = self.current + seg.rto + rtomin
            elif _seq_diff(self.current, seg.resendts) >= 0:
                need_send = True
                seg.xmit += 1
                if self.nodelay:
                    step = max(seg.rto // 2, self.rx_rto // 2)
                    seg.rto = min(RTO_MAX, seg.rto + step)
                else:
                    seg.rto = min(RTO_MAX, seg.rto + self.rx_rto)
                seg.resendts = self.current + seg.rto
            elif seg.fastack >= resent:
                need_send = True
                seg.xmit += 1
                seg.fastack = 0
                seg.resendts = self.current + seg.rto

            if need_send:
                seg.ts = self.current
                seg.wnd = wnd
                seg.una = una
                self._pack_flush(out, buf, seg.encode())
                if seg.xmit >= self.dead_link:
                    self.failed = True
                    self.failure_reason = "dead_link"

        if buf:
            out.append(bytes(buf))
        return out

    def update(self, now_ms: int) -> List[bytes]:
        now = _u32(int(now_ms))
        self.current = now
        if not self.updated:
            self.updated = True
            self.ts_flush = now
        slap = _seq_diff(self.current, self.ts_flush)
        if slap >= 10000 or slap < -10000:
            self.ts_flush = self.current
            slap = 0
        if slap >= 0:
            self.ts_flush = _u32(self.ts_flush + self.interval)
            if _seq_diff(self.current, self.ts_flush) >= 0:
                self.ts_flush = _u32(self.current + self.interval)
            return self.flush()
        return []

    def stats(self) -> dict:
        return {
            "conv": self.conv,
            "mtu": self.mtu,
            "mss": self.mss,
            "rtoMs": self.rx_rto,
            "sendQueued": len(self._snd_queue),
            "sendInflight": len(self._snd_buf),
            "recvBuffered": len(self._rcv_buf),
            "recvQueued": len(self._rcv_queue),
            "pendingAcks": len(self._acklist),
            "failed": self.failed,
        }
