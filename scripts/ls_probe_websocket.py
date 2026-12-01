"""Standard-library WebSocket transport for the two manual LS diagnostics."""

import base64
from contextlib import contextmanager
import hashlib
import os
import socket
import ssl
import struct
import time
import urllib.parse

from ls_request_coordinator import WSSessionError


class _Deadline(TimeoutError):
    """호출부가 지정한 마감시각 초과(소켓 read timeout 과 구분하기 위한 전용 예외)."""


class WSClient:
    """RFC6455 최소 클라이언트. 외부 패키지 없이 텍스트 프레임 송수신만 지원한다."""

    def __init__(self):
        self.sock = None
        self.closed = False
        self.upgraded = False
        self.close_completed = False
        self._buf = bytearray()
        self._message = None

    def connect(self, url, connect_timeout=15):
        parts = urllib.parse.urlsplit(url)
        if parts.scheme not in ("ws", "wss"):
            raise ValueError("WebSocket URL requires ws or wss")
        host = parts.hostname
        port = parts.port or (443 if parts.scheme == "wss" else 80)
        path = parts.path or "/"
        if parts.query:
            path += "?" + parts.query

        self.sock = socket.create_connection((host, port), timeout=connect_timeout)
        if parts.scheme == "wss":
            ctx = ssl.create_default_context()
            self.sock = ctx.wrap_socket(self.sock, server_hostname=host, do_handshake_on_connect=False)
            self.sock.do_handshake()

        nonce = base64.b64encode(os.urandom(16)).decode()
        handshake = (
            "GET %s HTTP/1.1\r\n"
            "Host: %s:%d\r\n"
            "Upgrade: websocket\r\n"
            "Connection: Upgrade\r\n"
            "Sec-WebSocket-Key: %s\r\n"
            "Sec-WebSocket-Version: 13\r\n"
            "\r\n" % (path, host, port, nonce)
        )
        self.sock.sendall(handshake.encode())

        head = self._read_http_head(connect_timeout)
        status, *headers = head.split(b"\r\n")
        accept = base64.b64encode(hashlib.sha1((nonce + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11").encode()).digest())
        if status.split()[1:2] != [b"101"] or not any(
            key.lower() == b"sec-websocket-accept" and value.strip() == accept
            for key, _, value in (line.partition(b":") for line in headers)
        ):
            raise ConnectionError("WebSocket HTTP upgrade failed")
        self.upgraded = True

    def _read_http_head(self, timeout):
        deadline = time.monotonic() + timeout
        while b"\r\n\r\n" not in self._buf:
            self._recv_more(deadline)
        head, rest = bytes(self._buf).split(b"\r\n\r\n", 1)
        self._buf = bytearray(rest)
        return head

    def _recv_more(self, deadline):
        remain = deadline - time.monotonic()
        if remain <= 0:
            raise _Deadline()
        self.sock.settimeout(min(remain, 1.0))
        try:
            chunk = self.sock.recv(65536)
        except (socket.timeout, ssl.SSLWantReadError):
            return
        if not chunk:
            raise ConnectionError("소켓이 원격에서 닫혔습니다")
        self._buf += chunk

    def _fill(self, need, deadline):
        while len(self._buf) < need:
            self._recv_more(deadline)

    def _recv_frame(self, deadline):
        self._fill(2, deadline)
        b0, b1 = self._buf[0], self._buf[1]
        fin = bool(b0 & 0x80)
        opcode = b0 & 0x0F
        masked = bool(b1 & 0x80)
        length = b1 & 0x7F
        off = 2
        if length == 126:
            self._fill(4, deadline)
            length = struct.unpack_from(">H", self._buf, 2)[0]
            off = 4
        elif length == 127:
            self._fill(10, deadline)
            length = struct.unpack_from(">Q", self._buf, 2)[0]
            off = 10
        mask = None
        if masked:
            self._fill(off + 4, deadline)
            mask = bytes(self._buf[off:off + 4])
            off += 4
        self._fill(off + length, deadline)
        payload = bytes(self._buf[off:off + length])
        del self._buf[:off + length]
        if mask:
            payload = bytes(b ^ mask[i % 4] for i, b in enumerate(payload))
        return fin, opcode, payload

    def recv_text(self, timeout):
        """timeout 초 안에 텍스트 메시지 1건을 받는다. 없으면 None."""
        deadline = time.monotonic() + timeout
        while True:
            try:
                fin, opcode, payload = self._recv_frame(deadline)
            except _Deadline:
                return None
            if opcode == 0x8:  # close
                self.closed = True
                return None
            if opcode == 0x9:  # ping → pong
                self._send_frame(0xA, payload)
                continue
            if opcode == 0xA:  # pong
                continue
            if opcode in (0x1, 0x2):
                self._message = bytearray(payload)
            elif opcode == 0x0 and self._message is not None:
                self._message += payload
            if fin and self._message is not None:
                message, self._message = self._message, None
                return message.decode("utf-8", errors="replace")

    def _send_frame(self, opcode, data):
        header = bytearray([0x80 | opcode])
        n = len(data)
        if n < 126:
            header.append(0x80 | n)
        elif n < 65536:
            header.append(0x80 | 126)
            header += struct.pack(">H", n)
        else:
            header.append(0x80 | 127)
            header += struct.pack(">Q", n)
        mask = os.urandom(4)
        header += mask
        self.sock.settimeout(15)
        self.sock.sendall(bytes(header) + bytes(b ^ mask[i % 4] for i, b in enumerate(data)))

    def send_text(self, text):
        self._send_frame(0x1, text.encode("utf-8"))

    def close(self):
        try:
            if self.upgraded and not self.closed:
                try:
                    self._send_frame(0x8, b"")
                except OSError:
                    # A peer that already dropped TCP cannot receive the courtesy close.
                    pass
        finally:
            if self.sock is not None:
                self.sock.close()
            self.close_completed = True
            self.closed = True


@contextmanager
def open_reserved_socket(sessions, slot, url, *, token_timeout=30):
    ws = WSClient()
    revision = sessions.reserve(slot)
    try:
        token = sessions.token(timeout=token_timeout)
        ws.connect(url)
        yield ws, token
    finally:
        try:
            ws.close()
        except OSError:
            if not ws.close_completed:
                raise WSSessionError(None, "socket_close_unconfirmed") from None
            raise
        finally:
            if ws.close_completed:
                sessions.release(slot, revision)
