"use client";

/**
 * 체결통보 WS 공용 배선 — kr/us 어댑터는 TR id 와 코드 정규화만 채운다
 * (시세 SSE 를 stream.ts 가 공용화한 것과 같은 구조).
 *
 * **계좌/모드 단위 1연결**이다: tr_key 가 종목이 아니라 HTS ID(실시간 사용자
 * id)라 선택 종목·세션과 무관하고, 훅도 종목 전환에 이 연결을 끊지 않는다.
 * 연결 경로는 구 카드(DomesticOrderActivityCard / OverseasStocksPage)와 동일한
 * RealtimeSocket(`/api/realtime` WS)이며, RealtimeSocket 은 이 스트림에서만
 * 필요하므로 구 카드와 같은 동적 import 로 가져온다.
 *
 * **수신 전용이다** — 주문 전송/취소/정정 API 호출은 이 모듈에 없다(S3 범위).
 * 비정상 close/error는 같은 계좌·모드 문맥으로 지수 백오프 재연결한다. React
 * effect 정리(로그아웃·브로커/시장 전환·hidden)는 반환 cleanup이 timer와 socket을
 * 함께 닫으므로 이전 문맥이 되살아나지 않는다.
 */

import { reportWebSessionSuspect, webSessionEnded } from "@/lib/api/web-session";
import type { DeskNoticeContext, DeskOrderNotice } from "./types";

/**
 * 통보 시각 → "HH:MM:SS" 라벨.
 * 국장(STCK_CNTG_HOUR)은 HHMMSS 6자리, 미장(oprt_dtl_dtime 계열)은
 * YYYYMMDDHHMMSS 14자리로 온다 — 14자리에서 앞 6자리를 자르면 날짜가 시각으로
 * 둔갑하므로 길이로 구분한다. 판독 불가면 원문을 그대로 돌려준다(지어내지 않음).
 */
function noticeTimeLabel(raw: string): string {
  const digits = raw.replace(/\D/g, "");
  const hhmmss = digits.length >= 14 ? digits.slice(8, 14) : digits.slice(0, 6);
  if (hhmmss.length === 6) {
    return `${hhmmss.slice(0, 2)}:${hhmmss.slice(2, 4)}:${hhmmss.slice(4, 6)}`;
  }
  return raw;
}

export function openKisNoticeStream(opts: {
  ctx: DeskNoticeContext;
  /** 실전/모의 TR id — 국장 H0STCNI0/9, 미장 H0GSCNI0/9. 어댑터가 정한다. */
  trId: string;
  /** 통보 심볼 → 데스크 코드 표기(국장 6자리 / 미장 심볼). */
  normalizeCode: (code: string) => string;
  onNotice: (notice: DeskOrderNotice) => void;
  onStatus: (connected: boolean) => void;
  /** 회귀 테스트용 재연결 노브. 제품 호출은 기본 1s→30s를 사용한다. */
  reconnectBaseMs?: number;
  reconnectMaxMs?: number;
}): () => void {
  let socket: { close: () => void } | null = null;
  let reconnectTimer: ReturnType<typeof setTimeout> | null = null;
  let cancelled = false;
  const reconnectBaseMs = Math.max(1, opts.reconnectBaseMs ?? 1_000);
  const reconnectMaxMs = Math.max(reconnectBaseMs, opts.reconnectMaxMs ?? 30_000);
  let backoffMs = reconnectBaseMs;

  const scheduleReconnect = () => {
    if (cancelled || reconnectTimer) return;
    // 세션 폐기 시 WS 는 1006 으로 닫힌다. status 로 확인하고 끝났으면 재연결하지 않는다.
    reportWebSessionSuspect();
    opts.onStatus(false);
    const delay = backoffMs;
    backoffMs = Math.min(backoffMs * 2, reconnectMaxMs);
    reconnectTimer = setTimeout(() => {
      reconnectTimer = null;
      if (webSessionEnded()) return;
      void setup();
    }, delay);
  };

  const setup = async () => {
    try {
      const { RealtimeSocket } = await import("@/lib/api/realtime");
      if (cancelled) return;
      const realtimeSocket = new RealtimeSocket({
        onOpen: () => {
          if (cancelled || socket !== realtimeSocket) return;
          backoffMs = reconnectBaseMs;
          realtimeSocket.subscribe(opts.trId, opts.ctx.realtimeUserId);
          opts.onStatus(true);
        },
        onClose: () => {
          if (cancelled || socket !== realtimeSocket) return;
          socket = null;
          scheduleReconnect();
        },
        onError: () => {
          if (cancelled || socket !== realtimeSocket) return;
          // 브라우저마다 error 뒤 close 보장이 다르다. 명시 close하고 바로
          // 스케줄하되 timer 단일화로 onclose와 중복 재접속하지 않는다.
          realtimeSocket.close();
          if (socket === realtimeSocket) socket = null;
          scheduleReconnect();
        },
        onMessage: (message) => {
          if (cancelled || socket !== realtimeSocket) return;
          if (
            message.type !== "notice" ||
            typeof message.data !== "object" ||
            !message.data
          ) {
            return;
          }
          const raw = message.data as Record<string, unknown>;
          const code = opts.normalizeCode(String(raw.symbol ?? ""));
          if (!code) return;
          // side 는 코어엔진 정규화(kis_ws.rs decode_notice)를 거친 원문 코드다 —
          // 국장 SELN_BYOV_CLS·미장 sll_buy_dvsn_cd 모두 01=매도(구 카드
          // sideFromCode 와 같은 판정), 라벨 문자열이 오는 경로도 함께 흡수한다.
          const side = String(raw.side ?? "");
          opts.onNotice({
            orderNo: String(raw.order_no ?? ""),
            code,
            name: String(raw.name ?? ""),
            side: side.includes("매도") || side.includes("01") ? "매도" : "매수",
            fillQty: Number(raw.fill_qty ?? 0),
            fillPrice: Number(raw.fill_price ?? 0),
            fillTime: noticeTimeLabel(String(raw.fill_time ?? "")),
            orderQty: Number(raw.order_qty ?? 0),
            isFill: Boolean(raw.is_fill),
            isRejected: Boolean(raw.is_rejected),
            isAccepted: Boolean(raw.is_accepted),
          });
        },
      });
      socket = realtimeSocket;
      realtimeSocket.connect(opts.ctx.mode);
    } catch {
      socket = null;
      scheduleReconnect();
    }
  };

  void setup();
  return () => {
    cancelled = true;
    if (reconnectTimer) {
      clearTimeout(reconnectTimer);
      reconnectTimer = null;
    }
    socket?.close();
    socket = null;
    opts.onStatus(false);
  };
}
