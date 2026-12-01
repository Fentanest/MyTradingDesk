#!/usr/bin/env python3
"""LS 실시간 세션 3개 이내에서 동시 소켓과 시세 등록 ACK를 검증한다.

피드를 멈춘 운영자 수동 점검 창에서만 실행한다. 호출자별 flock을 잡고
중앙 조정기의 /v2/ws-sessions에 기동을 등록한다. 소켓별로 슬롯을 예약한
뒤 토큰을 받아 접속하고, close 완료 후 슬롯을 명시적으로 반환한다.
예약이 거절되면 사유를 출력하고 종료한다.

기본 단계는 1 2 3이다. 인자로 단계를 지정할 수 있다.
PACE_MS(기본 150)는 연결 개시 간격, HOLD_S(기본 10)는 동시 유지 시간이다.
LS는 소스 IP 단위로 신규 연결을 제한하므로 연결을 순차적으로 시작한다.
"""

from __future__ import annotations

import argparse
from contextlib import ExitStack
import json
import os
import sys
import time

from ls_probe_websocket import open_reserved_socket
from ls_request_coordinator import Coordinator, WSSessionManager

WS_URL = os.environ.get("LS_PROD_WS_URL", "wss://openapi.ls-sec.co.kr:9443/websocket")
PROBE_TR = "S3_"
PROBE_CODE = "005930"
HOLD_SECONDS = float(os.environ.get("HOLD_S", "10"))
PACE_MS = float(os.environ.get("PACE_MS", "150"))


def probe(count: int, sessions: WSSessionManager) -> None:
    with ExitStack() as stack:
        sockets = []
        for index in range(count):
            if index:
                time.sleep(PACE_MS / 1000)
            ws, token = stack.enter_context(open_reserved_socket(sessions, str(index), WS_URL))
            ws.send_text(json.dumps({
                "header": {"token": token, "tr_type": "3"},
                "body": {"tr_cd": PROBE_TR, "tr_key": PROBE_CODE},
            }))
            sockets.append(ws)
        for index, ws in enumerate(sockets):
            raw = ws.recv_text(timeout=15)
            if raw is None:
                raise RuntimeError(f"슬롯 {index}: 등록 ACK 미수신")
            if (json.loads(raw).get("header") or {}).get("rsp_cd") != "00000":
                raise RuntimeError(f"슬롯 {index}: 시세 등록 거절")
        # Keep all sockets open together and continue answering control pings.
        until = time.monotonic() + HOLD_SECONDS
        while time.monotonic() < until:
            for index, ws in enumerate(sockets):
                ws.recv_text(timeout=min(0.2, max(0.0, until - time.monotonic())))
                if ws.closed:
                    raise RuntimeError(f"슬롯 {index}: 유지 중 피어가 소켓을 닫았습니다")


def main() -> None:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("steps", nargs="*", type=int, default=[1, 2, 3])
    args = parser.parse_args()
    if any(count < 1 for count in args.steps):
        parser.error("단계는 1 이상의 소켓 수여야 합니다")
    with WSSessionManager(Coordinator("ls-socket-probe")) as sessions:
        sessions.ensure_boot()
        for index, count in enumerate(args.steps):
            if index:
                time.sleep(15)
            started = time.monotonic()
            probe(count, sessions)
            print(f"동시 {count}소켓 → 등록 및 반환 {count}건 완료 ({time.monotonic() - started:.1f}초)")


if __name__ == "__main__":
    try:
        main()
    except RuntimeError as exc:
        sys.exit(str(exc))
    except (OSError, ValueError) as exc:
        sys.exit(f"WebSocket 확인 실패 ({type(exc).__name__})")
