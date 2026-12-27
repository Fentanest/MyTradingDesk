/**
 * 국장 봉 권위 — D/W/M/Y는 선택 축 하나만 조회하고, 분봉은 기존 문맥 확장을 유지한다.
 *
 * 종전 동작(실측 2026-08-17, 002990/NX): `daily-candles?market=NX` 가 0행 +
 * `error:""` 를 주면 kr.ts 가 아무 표식 없이 UN 으로, 다시 J 로 내려갔다. UN/J 의
 * candles 배열은 sha256 이 같았다 — 즉 NXT 탭에 정확히 KRX 곡선이 그려졌다
 * (CLAUDE.md 11·12). 백엔드가 5dec338b 에서 없앤 축 혼입이 프론트 폴백으로
 * 되살아난 형태다.
 *
 * N0 기간봉 규칙: `axis_empty`·`not_ingested`·오류 모두 다른 거래소의 봉으로
 * 대체하지 않는다. 같은 축의 store-only 호환 경로는 장애 때만 허용한다.
 *
 * 분봉 규칙(서버 `empty_kind` 어휘, 국장·미장 공용):
 *   `axis_empty`   → 폴백을 **멈추고** 고지한다.
 *   `not_ingested` → 우리 적재 결손이라 폴백을 **계속**한다(규칙 15) —
 *                    실측 nxt/1m 빈 파일 3,758개 중 1,132개는 조회조차 안 됐다.
 *   `fetch_failed` → 장애라 더 넓은 문맥으로 폴백한다(규칙 13).
 * HTTP fixture는 실제 Response를 사용한다. json 전용 객체는 원문 byte 소비를 검증하지 못한다.
 */
import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import test from "node:test";

import { krDeskLiveAdapter } from "./kr";

type FetchCall = { url: string };

function installFetch(route: (url: string) => unknown): FetchCall[] {
  const calls: FetchCall[] = [];
  globalThis.fetch = ((input: RequestInfo | URL) => {
    const url = String(input);
    calls.push({ url });
    const payload = route(url);
    return Promise.resolve(new Response(JSON.stringify(payload), {
      status: 200,
      headers: { "content-type": "application/json" },
    }));
  }) as typeof fetch;
  return calls;
}

const WATCHLIST = {
  status: "success",
  data: { market: "domestic", configured: true, count: 0, entries: [] },
};

function bars(n: number, base = 1_700_000_000) {
  return Array.from({ length: n }, (_, i) => ({
    ts: base + i * 86_400,
    date: "20260814",
    o: 100,
    h: 110,
    l: 90,
    c: 105,
    v: 1_000,
    unsettled: false,
  }));
}

const marketOf = (url: string) => new URL(url, "http://x").searchParams.get("market");

const ctx = (session: string, timeframe = "D") => ({
  code: "002990",
  session,
  timeframe,
});

/* ── 일봉 ──────────────────────────────────────────────────────────────── */

test("N0: NXT D axis_empty는 NXT 빈 계열로 끝나며 다른 축을 표시하지 않는다", async () => {
  const calls = installFetch((url) => {
    if (url.includes("/api/markets/watchlists")) return WATCHLIST;
    if (url.includes("/api/markets/realtime/daily-candles/")) {
      if (marketOf(url) === "NX") {
        return {
          source: "store+ls-today",
          venue: "nxt",
          period: "D",
          unsettled_count: 0,
          unsettled_source: null,
          error: "",
          empty_reason:
            "NXT 구간에 일봉이 없습니다 — 이 종목의 NXT 체결 기록이 조회되지 않습니다",
          empty_kind: "axis_empty",
          candles: [],
        };
      }
      // UN/J 는 풍부하다 — 종전이라면 여기로 조용히 내려갔다.
      return { venue: "unified", period: "D", error: "", candles: bars(30) };
    }
    return {};
  });

  const patch = await krDeskLiveAdapter.fetchCandles(ctx("NX"));
  assert.equal(patch.overlay?.candles?.length, 0);
  assert.equal(patch.overlay?.candleAxis, "NX");
  assert.equal(patch.overlay?.liveBarPolicy, "off");
  assert.match(String(patch.partialNote), /NXT/);
  const daily = calls.filter((c) => c.url.includes("/daily-candles/"));
  assert.equal(daily.length, 1, daily.map((c) => c.url).join("\n"));
  assert.equal(marketOf(daily[0].url), "NX");
  assert.equal(
    calls.filter((c) => c.url.includes("/api/domestic-stock/quote/daily/")).length,
    0,
    "1차가 이미 봉 없음이라 답했는데 2차를 부르면 안 된다(실측 0.39~0.42초)",
  );
});

test("N0: not_ingested도 요청 NX 안에서만 재확인하고 UN/J로 내리지 않는다", async () => {
  const calls = installFetch((url) => {
    if (url.includes("/api/markets/watchlists")) return WATCHLIST;
    if (url.includes("/api/markets/realtime/daily-candles/")) {
      if (marketOf(url) === "NX") {
        return {
          venue: "nxt",
          period: "D",
          error: "",
          empty_reason: "NXT 일봉이 아직 적재되지 않았습니다",
          empty_kind: "not_ingested",
          candles: [],
        };
      }
      return { venue: "unified", period: "D", error: "", candles: bars(30) };
    }
    if (url.includes("/api/domestic-stock/quote/daily/")) return { output2: [] };
    return {};
  });

  const patch = await krDeskLiveAdapter.fetchCandles(ctx("NX"));
  assert.equal(patch.overlay?.candles?.length, 0);
  assert.equal(patch.overlay?.candleAxis, "NX");
  assert.equal(
    calls.filter((c) => c.url.includes("market=UN") || c.url.includes("market=J")).length,
    0,
    "적재 결손을 다른 거래소 봉으로 대체하면 안 된다",
  );
  assert.ok(calls.some((c) => c.url.includes("market=NX")));
});

test("N0: 국장 D/W/M/Y는 세 탭의 exact HTTP 축과 관측성을 그대로 보존한다", async () => {
  const calls = installFetch((url) => {
    if (url.includes("/api/markets/watchlists")) return WATCHLIST;
    if (url.includes("/api/markets/realtime/daily-candles/")) {
      const period = new URL(url, "http://x").searchParams.get("period") ?? "D";
      const market = marketOf(url) as "J" | "NX" | "UN";
      const axis = market === "J" ? "K" : market === "NX" ? "N" : "U";
      const offset = market === "J" ? 0 : market === "NX" ? 100_000 : 200_000;
      return {
        venue: market === "J" ? "krx" : market === "NX" ? "nxt" : "unified",
        period,
        error: "",
        current_bar_state: "present",
        current_bar_ts: bars(3, 1_700_000_000 + offset).at(-1)!.ts,
        expected_bucket: "20260814",
        state_as_of: "2026-08-14T05:00:00Z",
        retry_at: "2026-08-14T05:00:30Z",
        current_bar_source: `ls_t8451_exchgubun_${axis}`,
        trading_date: "2026-08-14",
        expected_source_axis: axis,
        live_leg_outcome: "bars",
        live_leg_rows: 1,
        skipped_reason: "",
        provider_error_class: "",
        provider_error_message: "",
        candles: bars(3, 1_700_000_000 + offset),
      };
    }
    return {};
  });

  for (const timeframe of ["D", "W", "M", "Y"] as const) {
    const patches = [];
    for (const session of ["J", "NX", "UN"] as const) {
      patches.push(await krDeskLiveAdapter.fetchCandles(ctx(session, timeframe)));
    }
    for (const [index, patch] of patches.entries()) {
      const session = (["J", "NX", "UN"] as const)[index];
      const axis = session === "J" ? "K" : session === "NX" ? "N" : "U";
      assert.equal(patch.overlay.candleAxis, session);
      assert.equal(patch.overlay.candleAuthority?.expectedSourceAxis, axis);
      assert.equal(patch.overlay.candleAuthority?.liveLegOutcome, "bars");
      assert.equal(patch.overlay.candleAuthority?.liveLegRows, 1);
      assert.equal(patch.overlay.liveBarPolicy, "exact_axis_period");
    }
    assert.notEqual(
      patches[0].overlay.candles?.[0]?.time,
      patches[1].overlay.candles?.[0]?.time,
      `${timeframe} KRX/NXT 배열이 같은 것으로 대체되면 안 된다`,
    );
  }

  const daily = calls.filter((call) => call.url.includes("/daily-candles/"));
  assert.equal(daily.length, 12);
  assert.deepEqual(
    daily.map((call) => marketOf(call.url)),
    ["J", "NX", "UN", "J", "NX", "UN", "J", "NX", "UN", "J", "NX", "UN"],
  );
  assert.equal(
    calls.filter((call) => call.url.includes("/api/domestic-stock/quote/daily/")).length,
    0,
  );
});

test("A3: 국장 W/M/Y 공식 봉 부재는 빈 계열이고 D 폴백 호출은 0이다", async () => {
  const calls = installFetch((url) => {
    if (url.includes("/api/markets/watchlists")) return WATCHLIST;
    if (url.includes("/api/markets/realtime/daily-candles/")) {
      // The answer names the axis it was asked for (the gateway echoes venueForMarket(market)).
      const asked = new URL(url, "http://x").searchParams;
      return {
        venue: ({ J: "krx", NX: "nxt", UN: "unified" } as Record<string, string>)[asked.get("market") ?? ""],
        period: asked.get("period"),
        error: "",
        empty_reason: "공식 기간봉 미수신",
        empty_kind: "axis_empty",
        current_bar_state: "missing_retryable",
        candles: [],
      };
    }
    return {};
  });

  for (const timeframe of ["W", "M", "Y"] as const) {
    const patch = await krDeskLiveAdapter.fetchCandles(ctx("NX", timeframe));
    assert.equal(patch.overlay.candles?.length, 0);
    assert.equal(patch.overlay.candleAuthority?.state, "missing_retryable");
    assert.equal(patch.overlay.liveBarPolicy, "off");
  }
  assert.equal(
    calls.filter((call) => call.url.includes("/api/domestic-stock/quote/daily/")).length,
    0,
  );
  assert.equal(
    calls.filter((call) => new URL(call.url, "http://x").searchParams.get("period") === "D")
      .length,
    0,
  );
});

test("조회 실패는 고지가 아니라 실패로 올라간다 — 장애가 참말로 둔갑하지 않는다", async () => {
  installFetch((url) => {
    if (url.includes("/api/markets/watchlists")) return WATCHLIST;
    if (url.includes("/api/markets/realtime/daily-candles/")) {
      return {
        venue: "nxt",
        period: "D",
        error: "코어엔진 응답 실패: timeout",
        empty_reason: "코어엔진 응답 실패: timeout",
        empty_kind: "fetch_failed",
        candles: [],
      };
    }
    if (url.includes("/api/domestic-stock/quote/daily/")) return { output2: [] };
    return {};
  });

  await assert.rejects(
    () => krDeskLiveAdapter.fetchCandles(ctx("NX")),
    /조회 실패/,
  );
});

/* ── 분봉 ──────────────────────────────────────────────────────────────── */

test("분봉도 같은 규칙 — axis_empty 면 통합 분봉으로 내려가지 않는다", async () => {
  const calls = installFetch((url) => {
    if (url.includes("/api/markets/watchlists")) return WATCHLIST;
    if (url.includes("/api/markets/realtime/minute-candles/")) {
      if (marketOf(url) === "NX") {
        return {
          source: "store",
          venue: "nxt",
          period: "3m",
          feed_venue: "unified",
          feed_overlay: false,
          error: "",
          empty_reason: "NXT 구간에 3분봉이 없습니다 — 적재된 봉이 없고 오늘 LS 조회도 0건입니다",
          empty_kind: "axis_empty",
          candles: [],
        };
      }
      return { venue: "unified", period: "3m", error: "", candles: bars(300) };
    }
    return {};
  });

  const patch = await krDeskLiveAdapter.fetchCandles(ctx("NX", "3m"));
  assert.equal(patch.overlay?.candles?.length, 0);
  assert.equal(patch.overlay?.candleAxis, "NX");
  assert.match(String(patch.partialNote), /3분봉/);
  assert.equal(calls.filter((c) => c.url.includes("/minute-candles/")).length, 1);
});

test("분봉 홉 실패(error)는 축을 바꾸지 않고 실패로 올린다", async () => {
  installFetch((url) => {
    if (url.includes("/api/markets/watchlists")) return WATCHLIST;
    if (url.includes("/api/markets/realtime/minute-candles/")) {
      return {
        venue: "nxt",
        period: "3m",
        error: "코어엔진 HTTP 502",
        empty_reason: "코어엔진 HTTP 502",
        empty_kind: "fetch_failed",
        candles: [],
      };
    }
    return {};
  });

  await assert.rejects(
    () => krDeskLiveAdapter.fetchCandles(ctx("NX", "3m")),
    /조회 실패/,
  );
});

/* ── 얼어붙은 축 ───────────────────────────────────────────────────────── */

test("봉이 있어도 축이 얼어 있으면 그 사실을 고지한다 — 끊긴 차트가 최신인 척하지 않는다", async () => {
  installFetch((url) => {
    if (url.includes("/api/markets/watchlists")) return WATCHLIST;
    if (url.includes("/api/markets/realtime/daily-candles/")) {
      return {
        venue: "nxt",
        period: "D",
        error: "",
        empty_reason: null,
        empty_kind: null,
        latest_bar_date: "20251230",
        axis_stale_days: 230,
        candles: bars(124),
      };
    }
    return {};
  });

  const patch = await krDeskLiveAdapter.fetchCandles(ctx("NX"));
  assert.equal(patch.overlay?.candles?.length, 124);
  assert.match(String(patch.partialNote), /2025-12-30/);
  assert.match(String(patch.partialNote), /멈춰 있습니다/);
});

test("정상 신선도(주말 3일)에는 지연 고지가 붙지 않는다", async () => {
  installFetch((url) => {
    if (url.includes("/api/markets/watchlists")) return WATCHLIST;
    if (url.includes("/api/markets/realtime/daily-candles/")) {
      return {
        venue: "krx",
        period: "D",
        error: "",
        latest_bar_date: "20260814",
        axis_stale_days: 3,
        candles: bars(500),
      };
    }
    return {};
  });

  const patch = await krDeskLiveAdapter.fetchCandles(ctx("J"));
  assert.doesNotMatch(String(patch.partialNote ?? ""), /멈춰 있습니다/);
});

test("P3-c cache gap remains visible beside verified rows and keeps exact_axis_period policy", async () => {
  const calls=installFetch(url=>url.includes("/api/markets/watchlists")?WATCHLIST:{source:"history-cache:KIS",venue:"krx",period:"D",error:"",empty_reason:"시세 캐시 미확보: gap",empty_kind:"cache_unavailable",candles:bars(2)});
  const patch=await krDeskLiveAdapter.fetchCandles(ctx("J"));
  assert.equal(patch.overlay.candles?.length,2);assert.match(patch.partialNote??"",/미확보/);
  assert.equal(patch.overlay.liveBarPolicy,"exact_axis_period");
  assert.equal(calls.filter(c=>c.url.includes("/quote/daily/")).length,0);
});

test("UC-5 KR provider format uses the shared projection without minting official buckets", async () => {
  const ts=Date.parse('2026-11-04T00:00:00Z')/1000;
  const previous=globalThis.fetch;
  try {
    for (const complete of [true,false]) {
      installFetch(() => ({venue:'unified',period:'3m',error:'',candles:[],empty_reason:'일부 데이터 없음',provider_error_class:'gap',minute_display:{api_authority_before:ts+600,
        minutes:[{candle:{ts:ts+60,open:100,high:102,low:99,close:101,volume:5},session:'UN:regular',trading_date:'2026-11-04',finality:'final'}],
        sessions:[{session:'UN:regular',trading_date:'2026-11-04',window_start:ts,window_end:ts+600,first_trade_ts:ts+60,api_authority_before:ts+600,complete,pagination_complete:complete,session_start_reached:complete,supply_policy_clear:true,parsing_ok:true}]}}));
      const patch=await krDeskLiveAdapter.fetchCandles(ctx('UN','3m'));
      assert.equal(patch.overlay.officialCandles?.length,0);
      assert.equal(patch.overlay.candles?.filter(c=>c.estimate==='no_trade_display').length,complete?3:0);
      assert.ok(patch.overlay.indicators?.ma5.every(v=>v==null));
      assert.match(patch.partialNote??'',/일부 데이터 없음/);
    }
  } finally {globalThis.fetch=previous;}
});
