#!/usr/bin/env python3
# -*- coding: utf-8 -*-
"""LS 실시간 투자자매매추이(BMT/NBT/UBT) tr_key 장중 검증 스크립트 (read-only).

왜 필요한가
-----------
2026-08-03 실측에서 **LS 실시간 등록 ack 는 tr_key 유효성을 검증하지 않는다**는 사실이 확정됐다.
없는 업종코드(`U999`/`N999`/`999`), 접두 오류(`X001`), 쓰레기(`ZZZZ`), 빈 키까지 전부
`rsp_cd=00000` "정상처리되었습니다" 를 돌려준다.
→ **등록 ack 는 근거가 되지 못하고, 정규장 프레임 관측만이 유일한 검증 수단이다.**
   근거·승격 절차: docs/broker-apis/ls-sec-openapi-structure-and-functional-spec-ko.md
   §12.3~§12.5

이 스크립트가 하는 일
--------------------
1) .env 의 LS 실계정 자격으로 접근토큰을 발급한다(자격/토큰은 절대 출력하지 않는다).
2) 단일 WebSocket 소켓에 대조군(확정 키) + 후보 키를 함께 등록한다(`tr_type:3`).
3) 지정 시간(기본 10분) 동안 프레임을 관측하며 키별로
   - 프레임 수신 건수
   - `body.ex_upcode`/`body.upcode` 가 등록한 키와 일치하는지
   - 주체합 제로섬(개인+외인계+기관계+기타법인+국가 ≈ 0)이 성립하는지
   를 누적한다.
4) 종료 시 등록을 해제(`tr_type:4`)하고 판정표를 출력한다.

안전 규약
---------
- **시세 등록/해제만 한다. 주문 TR 은 호출하지 않는다**(허용 tr_cd 는 BMT/NBT/UBT 뿐, 하드 게이트).
- REST 는 토큰 발급(`/oauth2/token`) 1회만 호출한다.
- 자격증명(appkey/appsecret/account/token)은 화면·로그 어디에도 출력하지 않는다.
- 외부 파이썬 패키지 의존 없음(표준 라이브러리만으로 RFC6455 클라이언트를 구현).

사용법
------
    # 정규장(09:00 KST 이후)에 실행할 것. 기본: 대조군 BMT 001 + 후보 4종, 10분 관측
    python3 scripts/ls-investor-trkey-verify.py

    # 관측 시간 변경
    python3 scripts/ls-investor-trkey-verify.py --minutes 15

    # 검증할 키를 직접 지정(대조군은 --no-control 을 주지 않는 한 항상 추가된다)
    python3 scripts/ls-investor-trkey-verify.py --key UBT:U301 --key NBT:N001

    # 다른 .env 사용
    python3 scripts/ls-investor-trkey-verify.py --env /path/to/.env

판정 읽는 법
-----------
- 대조군(BMT 001)에 프레임이 오는데 후보에만 안 오면 → **키 문제. 기각.**
- 대조군에도 프레임이 없으면 → 소켓/토큰/장 문제. **판정 보류(재시험)**. 기각도 승격도 아니다.
  대조군 `BMT 001` 은 KRX 정규장 스트림이라 **09:00~15:30 밖에서는 원래 조용하다.**
  그래서 이 스크립트는 반드시 정규장 안에서 돌려야 판정이 나온다.
- 프레임이 왔어도 `ex_upcode` 불일치 또는 제로섬 붕괴면 → **기각**.
- 통합(`U301`)과 NXT(`N301`)의 값이 **완전히 같으면** 교차검사 경고가 뜬다.
  KRX 마감 시간대(프리마켓/애프터)에는 KRX 기여분이 0 이라 정상이지만,
  **정규장에서 같으면 통합 스트림이 KRX 를 담지 않는다는 뜻이므로 기각 검토** 대상이다.
"""

import argparse
import base64
import json
import os
import re
import socket
import ssl
import struct
import sys
import time
import urllib.parse

from ls_request_coordinator import Coordinator

REPO_ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
DEFAULT_ENV = os.path.join(REPO_ROOT, ".env")

# 하드 게이트: 이 tr_cd 외에는 어떤 것도 전송하지 않는다(주문 TR 차단).
ALLOWED_TR_CD = ("BMT", "NBT", "UBT")

# 대조군 — 스펙 description 에 문자 그대로 열거된 확정 키.
CONTROL_KEY = ("BMT", "001", "정규장 코스피 (확정·대조군)")

# 기본 후보 — 문서화된 접두 규약 + 업종코드 열거의 "합성"값. 프레임 관측 전까지 미검증.
DEFAULT_CANDIDATES = [
    ("UBT", "U301", "통합 코스닥 (합성·미검증)"),
    ("NBT", "N001", "NXT 코스피 (합성·미검증)"),
    ("NBT", "N301", "NXT 코스닥 (합성·미검증)"),
    ("NBT", "N003", "NXT 업종 003 (스펙 reqExample·대상 업종 불명)"),
]

# 제로섬 대상 주체 코드 — 이 5개의 순매수 합이 시장 총합이며 0 이어야 한다.
#   0008 개인 / 0017 외인계 / 0018 기관계 / 0007 기타법인 / 0011 국가
ZEROSUM_CODES = ("0008", "0017", "0018", "0007", "0011")

SLOT_RE = re.compile(r"^tjjcode(\d+)$")


# ---------------------------------------------------------------- .env 로딩
def load_env(path):
    """.env 를 파싱한다. 값은 호출부에서만 쓰고 절대 출력하지 않는다."""
    if not os.path.isfile(path):
        sys.exit("[중단] .env 파일이 없습니다: %s" % path)
    out = {}
    with open(path, encoding="utf-8") as fh:
        for line in fh:
            line = line.strip()
            if not line or line.startswith("#") or "=" not in line:
                continue
            k, v = line.split("=", 1)
            v = v.strip()
            if len(v) >= 2 and v[0] == v[-1] and v[0] in "\"'":
                v = v[1:-1]
            out[k.strip()] = v
    return out


def issue_token():
    """중앙 egress에서 WebSocket용 단기 토큰을 받고 값은 출력하지 않는다."""
    payload = Coordinator("ls-investor-trkey-verify").ws_token(timeout=20)
    token = payload.get("access_token")
    if not token:
        sys.exit("[중단] 접근토큰 발급 실패(access_token 없음). 응답 본문은 자격 노출 위험이 있어 출력하지 않습니다.")
    return token


# ------------------------------------------------- 표준 라이브러리 WebSocket
class _Deadline(Exception):
    """호출부가 지정한 마감시각 초과(소켓 read timeout 과 구분하기 위한 전용 예외)."""


class WSClient:
    """RFC6455 최소 클라이언트. 외부 패키지 없이 텍스트 프레임 송수신만 지원한다."""

    def __init__(self, url, connect_timeout=15):
        parts = urllib.parse.urlsplit(url)
        if parts.scheme not in ("ws", "wss"):
            raise ValueError("WebSocket URL 이 아닙니다: %s" % url)
        host = parts.hostname
        port = parts.port or (443 if parts.scheme == "wss" else 80)
        path = parts.path or "/"
        if parts.query:
            path += "?" + parts.query

        raw = socket.create_connection((host, port), timeout=connect_timeout)
        if parts.scheme == "wss":
            ctx = ssl.create_default_context()
            self.sock = ctx.wrap_socket(raw, server_hostname=host)
        else:
            self.sock = raw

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

        self._buf = bytearray()
        head = self._read_http_head(connect_timeout)
        if b" 101 " not in head.split(b"\r\n", 1)[0] + b" ":
            raise ConnectionError("WebSocket 업그레이드 실패: %s" % head.split(b"\r\n", 1)[0].decode(errors="replace"))
        self.closed = False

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
        acc = bytearray()
        acc_open = False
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
                acc = bytearray(payload)
                acc_open = True
            elif opcode == 0x0 and acc_open:
                acc += payload
            if fin and acc_open:
                return acc.decode("utf-8", errors="replace")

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
            if not self.closed:
                self._send_frame(0x8, b"")
        except Exception:
            pass
        try:
            self.sock.close()
        except Exception:
            pass


# ------------------------------------------------------------ 프레임 해석부
def to_int(v):
    if v is None:
        return None
    s = str(v).strip()
    if not s:
        return None
    try:
        return int(float(s))
    except ValueError:
        return None


def slot_map(body):
    """body 에서 tjjcodeN → (msvalN, msvolN) 맵을 만든다. 슬롯 인덱스 고정 배열 금지."""
    out = {}
    for k, v in body.items():
        m = SLOT_RE.match(k)
        if not m:
            continue
        idx = m.group(1)
        code = str(v).strip()
        if not code:
            continue
        out[code] = (to_int(body.get("msval" + idx)), to_int(body.get("msvol" + idx)))
    return out


def zerosum(slots):
    """(금액합, 수량합, 발견주체수). 5주체 중 하나라도 없으면 발견수로 드러난다."""
    val = vol = found = 0
    for code in ZEROSUM_CODES:
        if code not in slots:
            continue
        found += 1
        a, b = slots[code]
        if a is not None:
            val += a
        if b is not None:
            vol += b
    return val, vol, found


class Target:
    def __init__(self, tr_cd, tr_key, note, is_control):
        self.tr_cd = tr_cd
        self.tr_key = tr_key
        self.note = note
        self.is_control = is_control
        self.ack = None            # 등록 ack rsp_cd (판정 근거 아님 — 거절 감지용)
        self.frames = 0
        self.first_at = None
        self.last_at = None
        self.echo_ok = None        # ex_upcode/upcode 가 등록 키와 일치하는가
        self.echo_seen = ""        # 실제로 돌아온 에코 값
        self.zs_val_max = 0        # 제로섬 잔차 최대(금액)
        self.zs_vol_max = 0        # 제로섬 잔차 최대(수량)
        self.zs_found_min = None   # 5주체 중 관측된 최소 개수
        self.codes = set()
        self.last_time = ""
        self.last_fp = None        # 마지막 프레임 지문 — 다른 키와 값이 같은지 대조용

    @property
    def ident(self):
        return "%s|%s" % (self.tr_cd, self.tr_key)

    def observe(self, body):
        self.frames += 1
        now = time.strftime("%H:%M:%S")
        if self.first_at is None:
            self.first_at = now
        self.last_at = now
        self.last_time = str(body.get("tjjtime", "")).strip()

        echo = str(body.get("ex_upcode", "")).strip()
        if not echo:
            echo = str(body.get("upcode", "")).strip()
        self.echo_seen = echo
        expect = self.tr_key.strip()
        if self.tr_cd == "BMT":
            ok = (echo == expect)                    # BMT 에는 ex_upcode 가 없고 upcode(3) 만 온다
        else:
            ok = (echo == expect or echo == expect[1:])  # ex_upcode(4) 또는 upcode(3)
        self.echo_ok = ok if self.echo_ok is None else (self.echo_ok and ok)

        slots = slot_map(body)
        self.codes |= set(slots.keys())
        self.last_fp = (self.last_time, tuple(sorted(slots.items())))
        val, vol, found = zerosum(slots)
        self.zs_val_max = max(self.zs_val_max, abs(val))
        self.zs_vol_max = max(self.zs_vol_max, abs(vol))
        self.zs_found_min = found if self.zs_found_min is None else min(self.zs_found_min, found)

    def verdict(self, control_alive):
        if self.frames == 0:
            if self.is_control:
                return "대조군 무프레임 — 소켓/토큰/장 문제. 전체 판정 보류"
            if not control_alive:
                return "판정 보류 (대조군도 무프레임 — 재시험)"
            return "기각 — 조용한 빈 스트림 (ack 00000 이어도 기각)"
        if self.echo_ok is False:
            return "기각 — 에코 불일치(등록 %s ≠ 수신 %s). LS 가 다른 문맥으로 대체" % (self.tr_key, self.echo_seen)
        if self.zs_found_min is not None and self.zs_found_min < len(ZEROSUM_CODES):
            return "보류 — 제로섬 주체 %d/%d 만 관측(슬롯 누락 의심)" % (self.zs_found_min, len(ZEROSUM_CODES))
        if self.zs_val_max > 5 or self.zs_vol_max > 5:
            return "보류 — 제로섬 잔차 큼(금액 %d / 수량 %d)" % (self.zs_val_max, self.zs_vol_max)
        if not control_alive:
            # 프레임은 실제로 왔지만 KRX 대조군이 조용한 시간대(프리마켓/애프터)의 관측이다.
            # NXT 계열은 이 시간대에도 살아있으므로 "존재 증거"는 되지만, 정규장 성질
            # (통합이 KRX 를 담는가 등)은 여기서 확인되지 않는다.
            return "예비 통과 — 프레임 실관측. 단 KRX 대조군 무프레임(장외) → 정규장 재시험 필요"
        return "승격 가능 — 프레임·에코·제로섬 전부 통과"


# ------------------------------------------------------------------- main
def parse_key(spec):
    if ":" not in spec:
        sys.exit("[중단] --key 형식은 TRCD:TRKEY 입니다 (예 UBT:U301). 입력: %s" % spec)
    tr_cd, tr_key = spec.split(":", 1)
    tr_cd = tr_cd.strip().upper()
    tr_key = tr_key.strip()
    if tr_cd not in ALLOWED_TR_CD:
        sys.exit("[중단] 허용되지 않은 tr_cd 입니다: %s (허용: %s). 이 스크립트는 투자자매매추이 시세 TR 전용입니다."
                 % (tr_cd, "/".join(ALLOWED_TR_CD)))
    return tr_cd, tr_key, "사용자 지정"


def main():
    ap = argparse.ArgumentParser(
        description="LS 실시간 투자자매매추이 tr_key 장중 검증 (등록/해제만, 주문 없음)")
    ap.add_argument("--env", default=DEFAULT_ENV, help="자격증명을 읽을 .env 경로 (기본: 리포지토리 루트 .env)")
    ap.add_argument("--minutes", type=float, default=10.0, help="관측 시간(분). 기본 10")
    ap.add_argument("--key", action="append", default=[], metavar="TRCD:TRKEY",
                    help="검증할 키. 여러 번 지정 가능. 생략 시 기본 후보 4종")
    ap.add_argument("--no-control", action="store_true",
                    help="대조군(BMT 001) 을 등록하지 않는다. 권장하지 않음 — 무프레임의 원인을 가릴 수 없다")
    ap.add_argument("--register-interval-ms", type=int, default=50,
                    help="등록 간격(ms). LS 한도 200건/5초 대비 충분히 여유. 기본 50")
    args = ap.parse_args()

    if args.key:
        specs = [parse_key(s) for s in args.key]
    else:
        specs = list(DEFAULT_CANDIDATES)

    targets = []
    if not args.no_control:
        targets.append(Target(CONTROL_KEY[0], CONTROL_KEY[1], CONTROL_KEY[2], True))
    for tr_cd, tr_key, note in specs:
        if any(t.tr_cd == tr_cd and t.tr_key == tr_key for t in targets):
            continue
        if tr_cd not in ALLOWED_TR_CD:  # 이중 게이트
            sys.exit("[중단] 허용되지 않은 tr_cd: %s" % tr_cd)
        targets.append(Target(tr_cd, tr_key, note, False))

    env = load_env(args.env)
    ws_url = env.get("LS_PROD_WS_URL") or "wss://openapi.ls-sec.co.kr:9443/websocket"

    now = time.localtime()
    print("=" * 78)
    print("LS 실시간 투자자매매추이 tr_key 검증 — 등록/해제만 수행(주문 TR 없음)")
    print("시각 %s KST · 관측 %.1f분 · 소켓 %s" % (time.strftime("%Y-%m-%d %H:%M:%S", now), args.minutes, ws_url))
    if not (9 <= now.tm_hour < 16):
        print("[경고] 정규장(09:00~15:30 KST) 밖입니다. 프레임이 없어도 '키가 틀림'이라고 결론지을 수 없습니다.")
    print("[주의] 등록 ack rsp_cd=00000 은 tr_key 가 유효하다는 증거가 아닙니다(음성 대조군도 00000).")
    print("       판정은 오직 아래 '프레임' 열로 합니다.")
    print("=" * 78)

    token = issue_token()
    print("접근토큰 발급 완료 (값은 출력하지 않습니다)\n")

    ws = WSClient(ws_url)
    by_ident = {t.ident: t for t in targets}
    ack_pending = {}
    registered = []
    try:
        # ---- 등록 (tr_type 3)
        for t in targets:
            ws.send_text(json.dumps({
                "header": {"token": token, "tr_type": "3"},
                "body": {"tr_cd": t.tr_cd, "tr_key": t.tr_key},
            }))
            registered.append(t)
            ack_pending.setdefault(t.tr_cd, []).append(t)  # ack 에 tr_key 가 없어 전송 순서로 대응
            time.sleep(max(args.register_interval_ms, 0) / 1000.0)
        print("등록 요청 %d건 전송. ack 수집 중(최대 10초)…" % len(targets))

        ack_deadline = time.monotonic() + 10
        while time.monotonic() < ack_deadline and any(t.ack is None for t in targets):
            msg = ws.recv_text(timeout=max(0.2, ack_deadline - time.monotonic()))
            if msg is None:
                continue
            handle(msg, by_ident, ack_pending)
        for t in targets:
            print("  %-3s %-6s ack=%-8s %s" % (t.tr_cd, t.tr_key, t.ack or "(무응답)", t.note))
        print("  (ack header 에는 tr_key 가 없다 — 같은 tr_cd 의 ack 는 전송 순서로 대응시킨 추정값이다)")
        if any(t.ack and t.ack not in ("00000", "") for t in targets):
            print("\n[경고] 실패 코드가 있습니다(예 10003=레이트리밋). 원인 해소 후 재시험하십시오.")

        # ---- 관측
        end = time.monotonic() + args.minutes * 60
        next_report = time.monotonic() + 60
        print("\n프레임 관측 시작 — %.1f분. Ctrl+C 로 조기 종료(해제는 수행됨).\n" % args.minutes)
        while time.monotonic() < end:
            msg = ws.recv_text(timeout=min(1.0, max(0.2, end - time.monotonic())))
            if msg is not None:
                handle(msg, by_ident, ack_pending)
            if time.monotonic() >= next_report:
                next_report += 60
                left = int((end - time.monotonic()) / 60)
                print("  [경과] 남은 %d분 · 누적 프레임 %s" % (
                    left, " ".join("%s=%d" % (t.tr_key, t.frames) for t in targets)))
            if ws.closed:
                print("[경고] 소켓이 닫혔습니다. 관측 조기 종료.")
                break
    except KeyboardInterrupt:
        print("\n[중단 요청] 등록 해제 후 판정표를 출력합니다.")
    finally:
        # ---- 해제 (tr_type 4)
        for t in registered:
            try:
                ws.send_text(json.dumps({
                    "header": {"token": token, "tr_type": "4"},
                    "body": {"tr_cd": t.tr_cd, "tr_key": t.tr_key},
                }))
                time.sleep(0.03)
            except Exception:
                pass
        ws.close()

    report(targets)


def handle(msg, by_ident, ack_pending=None):
    try:
        obj = json.loads(msg)
    except ValueError:
        return
    header = obj.get("header") or {}
    body = obj.get("body")
    tr_cd = str(header.get("tr_cd", "")).strip()
    tr_key = str(header.get("tr_key", "")).strip()

    if "rsp_cd" in header:
        # 등록/해제 ack. **ack header 에는 tr_key 가 없다**(2026-08-03 실측:
        # `{"tr_type","tr_cd","rsp_cd","rsp_msg"}` 뿐). 같은 tr_cd 로 여러 키를 등록하면
        # 어느 키의 ack 인지 서버 응답만으로는 구분할 수 없어 **전송 순서로 추정**한다.
        # 어차피 판정 근거가 아니라 거절 감지용이므로 이 추정으로 충분하다.
        if ack_pending is not None:
            queue = ack_pending.get(tr_cd)
            if queue:
                queue.pop(0).ack = str(header.get("rsp_cd", "")).strip()
        return
    if not isinstance(body, dict):
        return
    target = by_ident.get("%s|%s" % (tr_cd, tr_key))
    if target is None:
        # 등록하지 않은 키의 프레임 — 다른 타깃에 섞지 않는다(CLAUDE.md 규칙 12).
        return
    target.observe(body)


def report(targets):
    control = next((t for t in targets if t.is_control), None)
    control_alive = bool(control and control.frames > 0) if control else True

    print("\n" + "=" * 78)
    print("판정표  (ack 는 참고값일 뿐 — 판정 근거는 '프레임' 열)")
    print("=" * 78)
    head = "%-4s %-6s %-6s %7s %-9s %-11s  %s" % ("TR", "KEY", "ack", "프레임", "에코", "제로섬잔차", "판정")
    print(head)
    print("-" * 78)
    for t in targets:
        echo = "-" if t.echo_ok is None else ("일치" if t.echo_ok else "불일치(%s)" % t.echo_seen)
        zs = "-" if t.frames == 0 else "값%d/량%d" % (t.zs_val_max, t.zs_vol_max)
        print("%-4s %-6s %-6s %7d %-9s %-11s  %s" % (
            t.tr_cd, t.tr_key, t.ack or "-", t.frames, echo, zs, t.verdict(control_alive)))
    print("-" * 78)
    for t in targets:
        if t.frames:
            print("  %s %s · 최초 %s / 최종 %s · tjjtime=%s · 주체코드 %s" % (
                t.tr_cd, t.tr_key, t.first_at, t.last_at, t.last_time,
                ",".join(sorted(t.codes)) or "-"))

    # ---- 동일 페이로드 교차검사
    # 통합(U)과 NXT(N)가 같은 업종에서 **완전히 같은 값**이면, 그건 통합 스트림이
    # 실제로는 NXT 만 담고 있다는 뜻일 수 있다. 단 KRX 가 닫힌 시간대(프리마켓 08:00~09:00,
    # 애프터 15:30~20:00)에는 KRX 기여분이 0 이라 두 값이 같은 게 정상이다.
    # → 이 경고가 **정규장(09:00~15:30) 관측에서 뜨면 통합 키를 기각**해야 한다.
    groups = {}
    for t in targets:
        if t.last_fp is not None:
            groups.setdefault(t.last_fp, []).append(t)
    for members in groups.values():
        if len(members) > 1:
            print("\n  [교차검사] 값이 완전히 동일: %s" % ", ".join("%s %s" % (m.tr_cd, m.tr_key) for m in members))
            print("            KRX 개장 중(09:00~15:30)이었다면 → 통합 스트림이 KRX 를 담지 않는다는 신호. 기각 검토.")
            print("            KRX 마감 중이었다면 → KRX 기여분 0 이므로 정상. 정규장에 재시험해야 판별된다.")
    print("""
다음 단계
  - '승격 가능' 이 나온 키만 승격한다. 승격 절차 5단계:
      docs/broker-apis/ls-sec-openapi-structure-and-functional-spec-ko.md §12.3~§12.5
  - 승격 시 docs/broker-apis/ls-sec-openapi-structure-and-functional-spec-ko.md §12.3 표의
    등급을 '합성' → '확정(실측)' 으로 고치고, 관측 시각·프레임 수·ex_upcode 실값을 함께 적는다.
  - 기각도 반드시 같은 명세 §12.3 표에 사유로 남긴다(같은 시험 반복 방지).""")


if __name__ == "__main__":
    main()
