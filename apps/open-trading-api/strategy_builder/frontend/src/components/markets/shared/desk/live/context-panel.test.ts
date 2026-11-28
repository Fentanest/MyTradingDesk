import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import test from "node:test";

/** 모듈 레벨 캐시/카운터가 테스트끼리 새지 않도록 매번 새 인스턴스를 만든다. */
let n = 0;
async function freshModule() {
  n += 1;
  return (await import(`./context-panel.ts?v=${n}`)) as typeof import("./context-panel");
}

type Pending = { resolve: () => void; reject: () => void };

function installFetch() {
  const state = { inflight: 0, peak: 0, started: 0, pending: [] as Pending[] };
  (globalThis as unknown as { fetch: unknown }).fetch = (_url: string, init: RequestInit) =>
    new Promise((resolve, reject) => {
      state.started += 1;
      state.inflight += 1;
      state.peak = Math.max(state.peak, state.inflight);
      const done = () => {
        state.inflight -= 1;
      };
      init?.signal?.addEventListener(
        "abort",
        () => {
          done();
          reject(Object.assign(new Error("aborted"), { name: "AbortError" }));
        },
        { once: true },
      );
      state.pending.push({
        resolve: () => {
          done();
          resolve({ ok: true, status: 200, json: async () => ({ status: "ok", markdown: "" }) });
        },
        reject: () => {
          done();
          reject(new Error("boom"));
        },
      });
    });
  return state;
}

/** 마이크로태스크 + 타이머 한 바퀴. `requestPanel` 이 async 라 fetch 는 다음 틱에 뜬다. */
const tick = () => new Promise((r) => setTimeout(r, 5));

const PANELS = ["company-overview", "official", "reports", "financials"] as const;

test("동시 요청은 2건을 넘지 않는다(HTTP/1.1 커넥션 상한 방어)", async () => {
  const { loadContextPanel } = await freshModule();
  const fx = installFetch();
  const c = new AbortController();
  const jobs = PANELS.map((p) => loadContextPanel("kr", "AAA", p, c.signal));

  await tick();
  assert.equal(fx.started, 2, "상한만큼만 먼저 나간다");
  fx.pending.shift()?.resolve();
  await tick();
  assert.equal(fx.started, 3, "하나 끝나면 대기열에서 하나 올라온다");
  while (fx.pending.length > 0) {
    fx.pending.shift()?.resolve();
    await tick();
  }
  await Promise.all(jobs);
  assert.equal(fx.peak, 2, `최대 동시 ${fx.peak}건`);
  assert.equal(fx.started, 4);
});

test("StrictMode mount→cleanup→remount 가 죽은 프라미스를 물려받지 않는다", async () => {
  const { loadContextPanel } = await freshModule();
  const fx = installFetch();

  const first = new AbortController();
  const p1 = loadContextPanel("kr", "BBB", "financials", first.signal);
  p1.catch(() => {});
  // cleanup — 거절이 마이크로태스크로 전달되기 **전에** remount 가 동기로 이어진다.
  first.abort();
  const second = new AbortController();
  const p2 = loadContextPanel("kr", "BBB", "financials", second.signal);

  await tick();
  fx.pending.forEach((j) => j.resolve());
  const out = await p2;
  assert.equal(out.status, "ok", "remount 가 남의 취소를 뒤집어쓰지 않는다");
  // 취소된 1회차는 큐 통과 시점에 이미 죽어 있어 소켓조차 잡지 않는다.
  assert.equal(fx.started, 1);
});

test("소비자 하나가 취소해도 남은 소비자의 응답은 살아 있다", async () => {
  const { loadContextPanel } = await freshModule();
  const fx = installFetch();

  const a = new AbortController();
  const b = new AbortController();
  const pa = loadContextPanel("kr", "CCC", "financials", a.signal);
  pa.catch(() => {});
  const pb = loadContextPanel("kr", "CCC", "financials", b.signal);
  await tick();
  assert.equal(fx.started, 1, "캐시가 합쳐 HTTP 는 1회(규칙 7)");

  a.abort();
  await tick();
  assert.equal(fx.inflight, 1, "남은 소비자가 있으니 끊지 않는다");
  fx.pending.forEach((j) => j.resolve());
  const out = await pb;
  assert.equal(out.status, "ok");
});

test("모든 소비자가 떠나면 실제로 끊는다", async () => {
  const { loadContextPanel } = await freshModule();
  const fx = installFetch();

  const a = new AbortController();
  const b = new AbortController();
  const pa = loadContextPanel("kr", "DDD", "financials", a.signal);
  const pb = loadContextPanel("kr", "DDD", "financials", b.signal);
  pa.catch(() => {});
  pb.catch(() => {});
  await tick();
  assert.equal(fx.started, 1);

  a.abort();
  b.abort();
  await assert.rejects(pb, (e: Error) => e.name === "AbortError");
  await tick();
  assert.equal(fx.inflight, 0, "네트워크도 끊긴다");
});

test("큐에서 기다리는 동안 취소된 요청은 커넥션을 잡지 않는다", async () => {
  const { loadContextPanel } = await freshModule();
  const fx = installFetch();

  const busy = new AbortController();
  const hold = [
    loadContextPanel("kr", "EEE", "company-overview", busy.signal),
    loadContextPanel("kr", "EEE", "official", busy.signal),
  ];
  const late = new AbortController();
  const pLate = loadContextPanel("kr", "EEE", "reports", late.signal);
  pLate.catch(() => {});

  await tick();
  assert.equal(fx.started, 2, "상한 때문에 3번째는 아직 대기열이다");
  late.abort();
  fx.pending.forEach((j) => j.resolve());
  await Promise.all(hold);
  await tick();
  assert.equal(fx.started, 2, "취소된 대기 요청은 fetch 로 나가지 않는다");
});

test("실패한 응답은 캐시에 남지 않는다(다음 회차가 새로 조회한다)", async () => {
  const { loadContextPanel } = await freshModule();
  const fx = installFetch();

  const a = new AbortController();
  const p1 = loadContextPanel("kr", "FFF", "financials", a.signal);
  p1.catch(() => {});
  await tick();
  fx.pending.forEach((j) => j.reject());
  await assert.rejects(p1);

  const b = new AbortController();
  const p2 = loadContextPanel("kr", "FFF", "financials", b.signal);
  await tick();
  assert.equal(fx.started, 2, "거절된 프라미스를 재사용하지 않는다");
  fx.pending.forEach((j) => j.resolve());
  assert.equal((await p2).status, "ok");
});

/* ── 시각 파싱/표시: 타임존 고정 ──────────────────────────────────────────
 * 패널 시각은 접미사 없는 KST(국내 매체·네이버·씽크풀·DART)와 명시 UTC(해외
 * 와이어·StockTwits)가 한 배열에 섞여 온다. 접미사 없는 값을 브라우저 로컬로
 * 해석하던 시절엔 KST 머신에서만 맞고 그 밖에서는 시각이 통째로 밀렸다 —
 * 그래서 이 테스트들은 **일부러 KST 가 아닌 타임존**을 전제로 읽어야 한다.
 * (파일 전체를 `TZ=America/New_York` 로 돌려도 아래 기대값은 그대로다.)      */
test("접미사 없는 시각은 KST 로 해석한다(브라우저 로컬이 아니라)", async () => {
  const { parsePanelTime } = await freshModule();

  // 국내 매체 헤드라인 표기: 2026.08.04 00:39 KST == 2026-08-03T15:39Z
  assert.equal(parsePanelTime("2026.08.04 00:39"), Date.UTC(2026, 7, 3, 15, 39, 0));
  // 네이버·씽크풀 글 표기(하이픈): 2026-08-03 16:08 KST == 07:08Z
  assert.equal(parsePanelTime("2026-08-03 16:08"), Date.UTC(2026, 7, 3, 7, 8, 0));
  // DART 공시일(날짜만): KST 자정 == 전날 15:00Z
  assert.equal(parsePanelTime("2026-08-03"), Date.UTC(2026, 7, 2, 15, 0, 0));
});

test("UTC 가 명시된 시각은 그대로 UTC 로 읽는다", async () => {
  const { parsePanelTime } = await freshModule();

  assert.equal(parsePanelTime("2026-08-03 13:39 UTC"), Date.UTC(2026, 7, 3, 13, 39, 0));
  assert.equal(parsePanelTime("2026-08-03T15:52:43Z"), Date.UTC(2026, 7, 3, 15, 52, 43));
});

test("섞인 두 포맷이 같은 축에서 올바른 순서로 정렬된다", async () => {
  const { parsePanelTime } = await freshModule();

  // 09:00 UTC(=18:00 KST) 기사가 17:00 KST 기사보다 뒤에 와야 한다.
  const kst = parsePanelTime("2026.08.03 17:00")!;
  const utc = parsePanelTime("2026-08-03 09:00 UTC")!;
  assert.ok(kst < utc, "KST 17:00 < UTC 09:00(=KST 18:00)");
});

test("표시도 KST 로 고정된다 — 접속 타임존이 달라도 같은 값", async () => {
  const { parsePanelTime, formatShortClock, formatShortDate } = await freshModule();

  const ms = parsePanelTime("2026.08.04 00:39")!;
  assert.equal(formatShortClock(ms), "08-04 00:39 KST", "KST 로 넣은 값이 KST 로 돌아온다");
  assert.equal(formatShortDate(parsePanelTime("2026-08-03")!), "08-03");
  // UTC 표기 기사는 KST 로 변환돼 보인다: 13:39 UTC → 22:39 KST
  assert.equal(formatShortClock(parsePanelTime("2026-08-03 13:39 UTC")!), "08-03 22:39 KST");
});

/* ── HTML 엔티티 ────────────────────────────────────────────────────────── */
test("엔티티는 문자로 되돌리되 마크업 실행 경로를 만들지 않는다", async () => {
  const { decodeEntities } = await freshModule();

  // 실측 us/NVDA 커뮤니티 원문.
  assert.equal(decodeEntities("$SPY &lt;&lt;&lt;Iran"), "$SPY <<<Iran");
  assert.equal(decodeEntities("Trump&#39;s"), "Trump's");
  assert.equal(decodeEntities("a &amp;&amp; b"), "a && b");
  assert.equal(decodeEntities("&#x1F680; 발사"), "\u{1F680} 발사");

  // `&` 가 없으면 원본 그대로(불필요한 순회 없음).
  assert.equal(decodeEntities("링크 없음"), "링크 없음");
  // 모르는 엔티티는 손대지 않는다 — 지어내지 않는다.
  assert.equal(decodeEntities("&notreal; &copy;"), "&notreal; &copy;");
  // 제어문자·서로게이트·범위 밖은 되돌리지 않는다.
  assert.equal(decodeEntities("&#0;&#x7f;&#xD800;&#x110000;"), "&#0;&#x7f;&#xD800;&#x110000;");

  // 디코드 결과는 **문자열일 뿐** — React 가 텍스트로 그리므로 태그가 되지 않는다.
  // (이 테스트는 innerHTML 로 푸는 구현으로 되돌아가는 걸 막는 표식이다.)
  assert.equal(decodeEntities("&lt;script&gt;x&lt;/script&gt;"), "<script>x</script>");
});

test("cancelled shared-panel consumer rejects while the other consumer succeeds", async () => {
  const { loadContextPanel } = await freshModule();
  const fx = installFetch();
  const a = new AbortController(), b = new AbortController();
  const first = loadContextPanel("us", "AAPL", "company-overview", a.signal);
  const rejected = assert.rejects(first, { name: "AbortError" });
  const second = loadContextPanel("us", "AAPL", "company-overview", b.signal);
  await tick();
  a.abort();
  await rejected;
  assert.equal(fx.inflight, 1);
  fx.pending.forEach(job => job.resolve());
  assert.equal((await second).status, "ok");
});

test("panel response with another symbol is rejected before mapping", async () => {
  const { loadContextPanel } = await freshModule();
  const original = globalThis.fetch;
  globalThis.fetch = (async () => new Response(JSON.stringify({
    market: "us", ticker: "AAPL", status: "ok", markdown: "Apple Inc.",
  }), { headers: { "content-type": "application/json" } })) as typeof fetch;
  try {
    await assert.rejects(loadContextPanel("us", "SPCX", "community"), /다른 자료/);
  } finally { globalThis.fetch = original; }
});
