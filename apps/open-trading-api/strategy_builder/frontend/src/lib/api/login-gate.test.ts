import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import test from "node:test";
import vm from "node:vm";

const SOURCE = readFileSync(new URL("../../../../../../web-gateway/html/login.js", import.meta.url), "utf8");

type Reply = { status: number; body?: unknown };
type El = { value: string; disabled: boolean; hidden: boolean; textContent: string; children: El[]; listeners: Record<string, (e: unknown) => void>;
  focus(): void; setAttribute(): void; appendChild(c: El): void; addEventListener(n: string, f: (e: unknown) => void): void };

function element(): El {
  const el: El = { value: "", disabled: false, hidden: false, textContent: "", children: [], listeners: {},
    focus() {}, setAttribute() {}, appendChild(c) { this.children.push(c); }, addEventListener(n, f) { this.listeners[n] = f; } };
  Object.defineProperty(el, "textContent", {
    get() { return (el as unknown as { _t: string })._t ?? ""; },
    set(v: string) { (el as unknown as { _t: string })._t = v; if (v === "") el.children = []; },
  });
  return el;
}

function boot(location: { origin: string; protocol: string }, statuses: Reply[], loginReply: Reply = { status: 204 }) {
  const ids = ["form", "password", "submit", "notice", "setup", "access-mode", "access-mode-badge", "access-mode-summary", "access-risk-details"];
  const els: Record<string, El> = Object.fromEntries(ids.map((id) => [id, element()]));
  els.form.hidden = true; els.password.disabled = true; els.submit.disabled = true;
  const calls = { status: 0, login: 0 };
  const queue = [...statuses];
  const fetchStub = (url: string, init?: { method?: string }) => {
    let reply: Reply;
    if (url === "/auth/login") { calls.login += 1; reply = loginReply; }
    else { calls.status += 1; reply = queue.shift() ?? { status: 500 }; }
    void init;
    return Promise.resolve({ status: reply.status, ok: reply.status >= 200 && reply.status < 300, headers: { get: () => null }, json: () => Promise.resolve(reply.body) });
  };
  const win = { location: { ...location, search: "", replace() {} }, localStorage: { getItem: () => null }, addEventListener() {} };
  const context = {
    window: win, fetch: fetchStub, URLSearchParams, Promise, JSON, parseInt, Math,
    window_: undefined,
    document: { getElementById: (id: string) => els[id], querySelector: () => element(), createElement: () => element() },
    BroadcastChannel: undefined,
  };
  (win as { setTimeout?: unknown }).setTimeout = setTimeout; (win as { clearTimeout?: unknown }).clearTimeout = clearTimeout;
  vm.runInNewContext(SOURCE, context);
  return { els, calls, win };
}
const settle = async () => { for (let i = 0; i < 20; i += 1) await new Promise<void>((r) => setImmediate(r)); };
const LAN = { configured: true, authenticated: false, access_mode: "lan", public_origin: "http://192.168.10.20:8080" };
const DOMAIN = { configured: true, authenticated: false, access_mode: "domain", public_origin: "https://wts.example" };
const lanLoc = { origin: "http://192.168.10.20:8080", protocol: "http:" };

test("초기 상태는 폼 잠금, 응답 전에는 열리지 않는다", async () => {
  const { els } = boot(lanLoc, []);
  assert.equal(els.form.hidden, true);
  assert.equal(els.password.disabled, true);
  assert.equal(els.submit.disabled, true);
  await settle();
});

test("lan 일치: 폼 활성 + 평문 고지 5항목 + 정상 제출 1회", async () => {
  const { els, calls } = boot(lanLoc, [{ status: 200, body: LAN }, { status: 200, body: { ...LAN, authenticated: true } }]);
  await settle();
  assert.equal(els.form.hidden, false);
  assert.equal(els.password.disabled, false);
  assert.equal(els["access-mode-badge"].textContent, "LAN 모드 · 암호화되지 않은 연결");
  assert.equal(els["access-mode-summary"].textContent, "비밀번호·세션·화면 데이터가 평문으로 전송됩니다.");
  assert.equal(els["access-risk-details"].children.length, 5);
  assert.equal(els["access-risk-details"].hidden, false);
  els.password.value = "secret";
  els.form.listeners.submit({ preventDefault() {} });
  await settle();
  assert.equal(calls.login, 1);
});

test("domain 일치: 폼 활성 + 도메인 모드 · HTTPS", async () => {
  const { els } = boot({ origin: "https://wts.example", protocol: "https:" }, [{ status: 200, body: DOMAIN }]);
  await settle();
  assert.equal(els.form.hidden, false);
  assert.equal(els["access-mode-badge"].textContent, "도메인 모드 · HTTPS");
  assert.equal(els["access-mode-summary"].textContent, "브라우저와 프록시 사이 연결이 암호화됩니다.");
});

test("프로토콜·origin 불일치: 접속 주소 확인 필요 + 잠금", async () => {
  for (const [loc, body] of [
    [{ origin: "https://192.168.10.20:8080", protocol: "https:" }, LAN],
    [{ origin: "http://other:8080", protocol: "http:" }, LAN],
  ] as const) {
    const { els, calls } = boot(loc, [{ status: 200, body }]);
    await settle();
    assert.equal(els["access-mode-badge"].textContent, "접속 주소 확인 필요");
    assert.equal(els.form.hidden, true);
    assert.equal(els.password.disabled, true);
    assert.equal(calls.login, 0);
  }
});

test("제출 시점에 주소가 달라지면 비밀번호 소거 + POST 0회", async () => {
  const { els, calls, win } = boot(lanLoc, [{ status: 200, body: LAN }]);
  await settle();
  els.password.value = "secret";
  win.location.origin = "http://evil:8080";
  els.form.listeners.submit({ preventDefault() {} });
  await settle();
  assert.equal(els.password.value, "");
  assert.equal(els["access-mode-badge"].textContent, "접속 주소 확인 필요");
  assert.equal(els.form.hidden, true);
  assert.equal(calls.login, 0);
});

test("configured:false: 접속 설정 필요 + 잠금 + POST 0회", async () => {
  const { els, calls } = boot(lanLoc, [{ status: 200, body: { configured: false, authenticated: false } }]);
  await settle();
  assert.equal(els["access-mode-badge"].textContent, "접속 설정 필요");
  assert.equal(els.setup.hidden, false);
  assert.equal(els.form.hidden, true);
  assert.equal(els.password.disabled, true);
  assert.equal(calls.login, 0);
});

test("/auth/status 401 은 정확히 1회만 재조회한다", async () => {
  const ok = boot(lanLoc, [{ status: 401 }, { status: 200, body: LAN }]);
  await settle();
  assert.equal(ok.calls.status, 2);
  assert.equal(ok.els.form.hidden, false);
  const bad = boot(lanLoc, [{ status: 401 }, { status: 401 }, { status: 200, body: LAN }]);
  await settle();
  assert.equal(bad.calls.status, 2);
  assert.equal(bad.els.form.hidden, true);
  assert.equal(bad.els.password.disabled, true);
  assert.equal(bad.els.notice.textContent, "잠시 후 다시 시도하세요");
});

test("confirmLogin 실패 문구는 모드별로 다르다", async () => {
  const lan = boot(lanLoc, [{ status: 200, body: LAN }, { status: 200, body: LAN }]);
  await settle();
  lan.els.password.value = "pw";
  lan.els.form.listeners.submit({ preventDefault() {} });
  await settle();
  assert.equal(lan.els.notice.textContent, "로그인을 유지하지 못했습니다 · 접속 주소와 쿠키 설정을 확인하세요");
  const dom = boot({ origin: "https://wts.example", protocol: "https:" }, [{ status: 200, body: DOMAIN }, { status: 200, body: DOMAIN }]);
  await settle();
  dom.els.password.value = "pw";
  dom.els.form.listeners.submit({ preventDefault() {} });
  await settle();
  assert.equal(dom.els.notice.textContent, "로그인을 유지하지 못했습니다 · HTTPS 주소로 접속하세요");
});

test("configured:true 이나 access_mode 가 비었거나 미지면 접속 설정 필요", async () => {
  for (const mode of [undefined, "weird"]) {
    const { els, calls } = boot(lanLoc, [{ status: 200, body: { configured: true, authenticated: false, access_mode: mode, public_origin: lanLoc.origin } }]);
    await settle();
    assert.equal(els["access-mode-badge"].textContent, "접속 설정 필요");
    assert.equal(els.form.hidden, true);
    assert.equal(calls.login, 0);
  }
});

test("로그인 403 은 접속 주소 확인 필요로 잠그고 반복 제출을 막는다", async () => {
  const { els, calls } = boot(lanLoc, [{ status: 200, body: LAN }], { status: 403 });
  await settle();
  els.password.value = "pw";
  els.form.listeners.submit({ preventDefault() {} });
  await settle();
  assert.equal(els["access-mode-badge"].textContent, "접속 주소 확인 필요");
  assert.equal(els.form.hidden, true);
  assert.equal(els.password.disabled, true);
  els.form.listeners.submit({ preventDefault() {} });
  await settle();
  assert.equal(calls.login, 1);
});

test("로그인 503 에서 status 가 configured:true 가 아니면 접속 설정 필요", async () => {
  const { els } = boot(lanLoc, [{ status: 200, body: LAN }, { status: 200, body: { configured: false } }], { status: 503 });
  await settle();
  els.password.value = "pw";
  els.form.listeners.submit({ preventDefault() {} });
  await settle();
  assert.equal(els["access-mode-badge"].textContent, "접속 설정 필요");
  assert.equal(els.form.hidden, true);
});

test("LAN 위험 목록에 인증 끄기 LAN 전용·클라우드 VM 금지 경고가 있다", () => {
  assert.match(SOURCE, /인증 끄기\(WTS_AUTH_DISABLED=true\)는 신뢰하는 집·사무실 LAN 전용이며 클라우드 VM\(1:1 NAT 포함\)에서는 금지입니다/);
});
