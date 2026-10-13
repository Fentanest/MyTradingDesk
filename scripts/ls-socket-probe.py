#!/usr/bin/env python3
"""LS 웹소켓 **동시 소켓 수 상한** 탐침.

## 왜 있나

`docs/broker-apis/ls-sec-openapi-structure-and-functional-spec-ko.md` §11.3 의
실시간 등록 한도 표에서 "토큰당 동시 소켓 수"만 `≥40 … 상한 미도달` 로 남아
있다 — 40 은 그때 시험한 천장이지 LS 가 정한 한도가 아니다(LS 원문 명세에도
소켓 수 한도는 없다). 전종목 구독처럼 샤드를 크게 늘릴 때 실제 여유를 알아야
하므로, 이 스크립트로 재서 그 표를 실측값으로 갱신한다.

## 무엇을 하나

동시 N 소켓을 열어 각각 실시간 시세 1건(`S3_`)을 등록하고 ack 를 확인한다.
**읽기 전용이다** — 주문/정정/취소 API 는 건드리지 않는다.

## ⚠ LS 는 소스 IP 단위로 **신규 연결**을 rate-limit 한다 (2026-08-18 실측, 문서 미기재)

첫 시험에서 40 소켓을 **동시에** 열었더니 40개 전부 handshake timeout 이 났고,
그 뒤 **4분 30초 동안 단일 연결조차** 막혔다(기존에 붙어 있던 피드 소켓은 무사).
즉 실패의 정체는 "동시 소켓 상한"이 아니라 **연결 개시 속도 제한**이었다.

그래서 이 탐침은 한 번에 몰아 열지 않고 `--pace` 간격으로 **하나씩 띄워 올린다**.
`ls-market-feed` 는 샤드 15개를 동시에 열고도 성공하므로 임계는 15 초과 40 미만이다.

**운영상 함의**: 전종목 구독으로 샤드를 늘리면 기동 시 동시 연결이 그만큼 늘어
이 차단을 때릴 수 있다. 샤드 수를 올릴 때는 기동 페이싱을 함께 봐야 한다.

## 언제 돌리나

**장 마감 후.** 커넥션 수는 등록 rate 와 달리 토큰(계좌)·IP 단위라, 차단을 때리면
그 몇 분 동안 `ls-market-feed` 가 재접속할 수 없다(피드는 매일 07:55 KST 재접속).
장중이나 그 시각 근처에 돌리면 데스크 시세가 죽는다.

## 쓰는 법

    python3 scripts/ls-socket-probe.py 16 20 24 30 40

`PACE_MS`(기본 150) 로 연결 개시 간격을, `HOLD_S`(기본 10) 로 유지 시간을 조절한다.

WebSocket 토큰은 중앙 LS egress의 인증된 `/v2/ws-token`에서만 받는다.
"""

from __future__ import annotations

import asyncio
import json
import os
import sys
import time

from ls_request_coordinator import Coordinator

WS_URL = os.environ.get("LS_PROD_WS_URL", "wss://openapi.ls-sec.co.kr:9443/websocket")
# 등록 대상은 아무 종목이나 1건이면 된다 — 재는 것은 커넥션 수지 구독 수가 아니다.
PROBE_TR = "S3_"
PROBE_CODE = "005930"
# 소켓을 연 채로 유지하는 시간(초). 짧으면 "동시에 열려 있었다"를 보장하지 못한다.
HOLD_SECONDS = float(os.environ.get("HOLD_S", "10"))
# 연결 개시 간격(ms). 0 이면 몰아 열기 — 실측상 그러면 IP 가 몇 분 막힌다(위 주석).
PACE_MS = float(os.environ.get("PACE_MS", "150"))


def issue_token() -> str:
    """중앙 egress가 발급한 WebSocket 토큰을 받는다."""
    token = Coordinator("ls-socket-probe").ws_token(timeout=30).get("access_token", "")
    if not token:
        raise SystemExit("토큰 발급 실패")
    return token


async def open_one(index: int, token: str, results: dict[int, str]) -> None:
    import websockets  # 지연 import — 미설치 시 안내를 먼저 띄우려고

    # 몰아 열지 않고 순번대로 띄워 올린다(모듈 docstring 의 IP rate-limit).
    await asyncio.sleep(index * PACE_MS / 1000.0)
    try:
        async with websockets.connect(WS_URL, ping_interval=20, open_timeout=15) as ws:
            await ws.send(
                json.dumps(
                    {
                        "header": {"token": token, "tr_type": "3"},
                        "body": {"tr_cd": PROBE_TR, "tr_key": PROBE_CODE},
                    }
                )
            )
            raw = await asyncio.wait_for(ws.recv(), timeout=15)
            rsp = (json.loads(raw).get("header") or {}).get("rsp_cd", "?")
            results[index] = "ok" if rsp == "00000" else f"rsp={rsp}"
            # 여기서 붙잡고 있어야 "동시" 가 성립한다.
            await asyncio.sleep(HOLD_SECONDS)
    except Exception as exc:  # noqa: BLE001 - 실패 사유를 그대로 집계한다
        results[index] = f"{type(exc).__name__}: {str(exc)[:70]}"


async def preflight(token: str) -> bool:
    """단일 연결이 되는지 먼저 본다. 이미 차단된 상태에서 재면 전부 실패로 읽힌다."""
    results: dict[int, str] = {}
    await open_one(0, token, results)
    return results.get(0) == "ok"


async def probe(count: int, token: str) -> tuple[int, dict[str, int]]:
    results: dict[int, str] = {}
    await asyncio.gather(*(open_one(i, token, results) for i in range(count)))
    ok = sum(1 for v in results.values() if v == "ok")
    fails: dict[str, int] = {}
    for value in results.values():
        if value != "ok":
            fails[value] = fails.get(value, 0) + 1
    return ok, fails


async def main() -> None:
    try:
        import websockets  # noqa: F401
    except ImportError:
        raise SystemExit("websockets 패키지가 필요합니다: pip install websockets")

    steps = [int(x) for x in sys.argv[1:]] or [16, 20, 24, 30, 40]
    token = issue_token()
    print(f"토큰 발급 완료. 단계: {steps}")
    print(f"연결 간격 {PACE_MS:.0f}ms · 각 소켓 {HOLD_SECONDS:.0f}초 유지")
    print("※ 장 마감 후에만. LS 는 IP 단위로 신규 연결을 제한하며, 때리면 몇 분간")
    print("  ls-market-feed 도 재접속하지 못합니다(피드 재접속 07:55 KST).\n")

    if not await preflight(token):
        raise SystemExit(
            "  사전 확인 실패 — 단일 연결도 안 됩니다. 이미 차단 중이거나 망 문제입니다.\n"
            "  몇 분 기다렸다 다시 실행하세요(실측 복구 시간 ≈ 4분 30초)."
        )
    print("  사전 확인: 단일 연결 OK\n")

    for count in steps:
        started = time.time()
        ok, fails = await probe(count, token)
        line = f"  동시 {count:4d}소켓 → 성공 {ok:4d} / 실패 {count - ok:4d}  ({time.time() - started:.1f}s)"
        if fails:
            line += f"   실패사유 {fails}"
        print(line)
        if ok < count:
            print(f"\n  ⟹ 천장 발견: {count} 에서 실패 시작 (직전 단계까지는 전부 성공)")
            return
        await asyncio.sleep(15)

    print(f"\n  ⟹ {steps[-1]} 까지 전부 성공 — 상한 미도달. 더 올려서 다시 재세요.")


if __name__ == "__main__":
    asyncio.run(main())
