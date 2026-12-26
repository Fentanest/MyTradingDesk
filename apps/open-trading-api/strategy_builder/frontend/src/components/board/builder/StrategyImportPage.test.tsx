import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import test from "node:test";
import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { parseYamlToBuilderState } from "@/lib/builder/yamlImporter";
import type { StoredStrategy } from "@/types/builder";
import {
  ImportedStrategyCard,
  StrategyImportPage,
  StrategyImportWarnings,
  buildBacktestEditorUrl,
  clearStrategyHandoffHash,
  resolveStrategyHandoffHash,
  runStrategyHandoffEffect,
  type StrategyHandoffRefs,
} from "./StrategyImportPage";
import {
  applyThemeFromUrlQuery,
  encodeStrategyHandoffHash,
} from "@/generated/frontend-shared/utils/service-links";

const state = parseYamlToBuilderState(
  readFileSync(new URL("../../../lib/builder/fixtures/w6-desktop.kis.yaml", import.meta.url), "utf8"),
).state;
const item: StoredStrategy = {
  id: "custom_1", name: "테스트 전략", createdAt: "2026-12-20", updatedAt: "2026-12-20", state,
};

test("R4-P2-4 파일 선택 UI는 한국어 커스텀 버튼·숨긴 file input·드롭존을 쓴다", () => {
  const html = renderToStaticMarkup(createElement(StrategyImportPage));
  assert.match(html, /class="ds-builder-file-input"[^>]*type="file"[^>]*accept="\.yaml,\.yml"/);
  assert.match(html, /data-testid="strategy-file-drop"/);
  assert.match(html, /YAML 파일 선택/);
  assert.match(html, /선택된 파일 없음/);
  assert.doesNotMatch(html, /Choose File/);
  assert.match(html, /class="ds-builder-import-actions"/);
});

test("R4-P2-4 가져온 전략 카드는 검증 배지·YAML 미리보기·삭제 버튼을 가진다", () => {
  const html = renderToStaticMarkup(createElement(ImportedStrategyCard, {
    item, previewOpen: true, previewYaml: "version: \"1.2\"\nmetadata:\n  name: 테스트 전략\n",
    locked: false, itemBusy: false, onTogglePreview: () => {}, onDelete: () => {},
  }));
  assert.match(html, /검증됨/);
  assert.match(html, new RegExp(`지표 ${state.indicators.length}개`));
  assert.match(html, /타임프레임 1d/);
  assert.match(html, /모의 실행 가능/);
  assert.match(html, /YAML 닫기/);
  assert.match(html, /삭제/);
  assert.match(html, /data-testid="strategy-yaml-preview-custom_1"/);
  assert.match(html, /metadata:/);
});

test("D574-P1-1 편집기 링크는 env 미설정·LAN 에서도 /backtest/strategies + :8081 + ?theme= 로 향한다", () => {
  assert.equal(
    buildBacktestEditorUrl("dark", undefined, { protocol: "http:", hostname: "192.0.2.10" }),
    "http://192.0.2.10:8081/backtest/strategies?theme=dark",
  );
  assert.equal(
    buildBacktestEditorUrl("light", "https://192.0.2.10:8443", { protocol: "http:", hostname: "192.0.2.10" }),
    "http://192.0.2.10:8081/backtest/strategies?theme=light",
  );
  assert.equal(
    buildBacktestEditorUrl("dark", "http://localhost:8081", { protocol: "http:", hostname: "192.0.2.10" }),
    "http://192.0.2.10:8081/backtest/strategies?theme=dark",
  );
  assert.equal(
    buildBacktestEditorUrl("dark", undefined, undefined),
    "/backtest/strategies?theme=dark",
  );
  const html = renderToStaticMarkup(createElement(StrategyImportPage));
  assert.match(html, /백테스트 전략 편집기 열기/);
  assert.match(html, /href="\/backtest\/strategies\?theme=light"/);
});

test("D574-P1-2 핸드오프 해시는 유효 YAML·별칭·무효 fail-closed 상태를 구분한다", () => {
  const yaml = 'version: "1.2"\nmetadata:\n  name: 한글 전략\n';
  const hash = encodeStrategyHandoffHash(yaml);
  assert.deepEqual(resolveStrategyHandoffHash(hash), { kind: "yaml", yaml });
  assert.deepEqual(
    resolveStrategyHandoffHash(hash.replace("#bt_yaml=", "#bt_import_yaml=")),
    { kind: "yaml", yaml },
  );
  assert.deepEqual(resolveStrategyHandoffHash("#other=1"), { kind: "none" });
  const invalid = resolveStrategyHandoffHash("#bt_yaml=@@@");
  assert.equal(invalid.kind, "invalid");
  if (invalid.kind === "invalid") assert.match(invalid.error, /base64url/);
  const empty = resolveStrategyHandoffHash("#bt_yaml=");
  assert.equal(empty.kind, "invalid");
});

function installWindowMock(
  initialUrl: string,
  options?: { state?: unknown; storage?: Record<string, string> },
) {
  let current = new URL(initialUrl);
  const storageMap = new Map<string, string>(Object.entries(options?.storage ?? {}));
  const replaceCalls: { state: unknown; unused: string; url: string }[] = [];
  const storage = {
    get length() { return storageMap.size; },
    clear() { storageMap.clear(); },
    getItem(key: string) { return storageMap.has(key) ? storageMap.get(key)! : null; },
    key(index: number) { return [...storageMap.keys()][index] ?? null; },
    removeItem(key: string) { storageMap.delete(key); },
    setItem(key: string, value: string) { storageMap.set(key, String(value)); },
  };
  const history: {
    state: unknown;
    replaceState: (state: unknown, unused: string, url?: string | URL | null) => void;
  } = {
    state: options?.state ?? null,
    replaceState(state, unused, url) {
      replaceCalls.push({ state, unused, url: String(url ?? "") });
      history.state = state;
      if (url != null) current = new URL(String(url), current.href);
    },
  };
  const location = {
    get href() { return current.href; },
    get origin() { return current.origin; },
    get protocol() { return current.protocol; },
    get host() { return current.host; },
    get hostname() { return current.hostname; },
    get port() { return current.port; },
    get pathname() { return current.pathname; },
    get search() { return current.search; },
    get hash() { return current.hash; },
  };
  const windowMock = { location, history, localStorage: storage };
  const windowDescriptor = Object.getOwnPropertyDescriptor(globalThis, "window");
  Object.defineProperty(globalThis, "window", { configurable: true, value: windowMock });
  return {
    windowMock,
    history,
    storage,
    replaceCalls,
    restore() {
      if (windowDescriptor) Object.defineProperty(globalThis, "window", windowDescriptor);
      else Reflect.deleteProperty(globalThis, "window");
    },
  };
}

test("D575 P3 ?theme= 정리와 핸드오프 해시 소비는 순서와 무관하게 YAML·테마·URL을 정리한다", () => {
  const yaml = 'version: "1.2"\nmetadata:\n  name: 순서 무관\n';
  const encoded = encodeStrategyHandoffHash(yaml);
  const variants = [
    { theme: "dark", url: `http://localhost:3000/builder/import?theme=dark${encoded}` },
    {
      theme: "light",
      url: `http://localhost:3000/builder/import?theme=light${encoded.replace("#bt_yaml=", "#bt_import_yaml=")}`,
    },
  ] as const;

  for (const order of ["theme-first", "handoff-first"] as const) {
    for (const variant of variants) {
      const mock = installWindowMock(variant.url);
      try {
        const decoded: string[] = [];
        const refs: StrategyHandoffRefs = { handled: false, pendingYaml: null };
        const runHandoff = () => runStrategyHandoffEffect(refs, {
          onInvalid: () => assert.fail("유효한 핸드오프가 무효로 판정됐다"),
          onYaml: (value) => decoded.push(value),
        });
        if (order === "theme-first") {
          assert.equal(applyThemeFromUrlQuery(), variant.theme);
          assert.equal(runHandoff(), "yaml");
        } else {
          assert.equal(runHandoff(), "yaml");
          assert.equal(applyThemeFromUrlQuery(), variant.theme);
        }
        assert.deepEqual(decoded, [yaml]);
        assert.equal(mock.windowMock.location.search, "");
        assert.equal(mock.windowMock.location.hash, "");
        assert.equal(mock.storage.getItem("ds-theme"), variant.theme);
      } finally {
        mock.restore();
      }
    }
  }
});

test("D575 P3 해시 정리는 타 쿼리·타 해시·history.state를 보존하고 대상 키가 없으면 replaceState를 호출하지 않는다", () => {
  const yaml = 'version: "1.2"\nmetadata:\n  name: 조각 보존\n';
  const handoffHash = encodeStrategyHandoffHash(yaml);
  const importedHash = handoffHash.replace("#bt_yaml=", "#bt_import_yaml=");
  const cases = [
    {
      initial: `http://localhost:3000/builder?foo=1&bar=2#section&${handoffHash.slice(1)}&tab=2`,
      expectedSearch: "?foo=1&bar=2",
      expectedHash: "#section&tab=2",
    },
    {
      initial: `http://localhost:3000/builder?foo=1&bar=2${importedHash}&section`,
      expectedSearch: "?foo=1&bar=2",
      expectedHash: "#section",
    },
  ];

  for (const scenario of cases) {
    const state = { keep: scenario.expectedHash };
    const mock = installWindowMock(scenario.initial, { state });
    try {
      const refs: StrategyHandoffRefs = { handled: false, pendingYaml: null };
      const decoded: string[] = [];
      assert.equal(runStrategyHandoffEffect(refs, {
        onInvalid: () => assert.fail("유효한 핸드오프가 무효로 판정됐다"),
        onYaml: (value) => decoded.push(value),
      }), "yaml");
      assert.deepEqual(decoded, [yaml]);
      assert.equal(mock.windowMock.location.search, scenario.expectedSearch);
      assert.equal(mock.windowMock.location.hash, scenario.expectedHash);
      assert.equal(mock.replaceCalls.length, 1);
      assert.equal(mock.replaceCalls[0].unused, "");
      assert.deepEqual(mock.replaceCalls[0].state, state);
      assert.deepEqual(mock.history.state, state);
      assert.equal(clearStrategyHandoffHash(), false);
      assert.equal(mock.replaceCalls.length, 1);
    } finally {
      mock.restore();
    }
  }

  const noopMock = installWindowMock("http://localhost:3000/builder?foo=1&bar=2#section", {
    state: { untouched: true },
  });
  try {
    const refs: StrategyHandoffRefs = { handled: false, pendingYaml: null };
    assert.equal(runStrategyHandoffEffect(refs, {
      onInvalid: () => assert.fail("핸드오프 없는 해시가 무효로 판정됐다"),
      onYaml: () => assert.fail("핸드오프 없는 해시가 YAML로 판정됐다"),
    }), "none");
    assert.equal(refs.handled, true);
    assert.equal(clearStrategyHandoffHash(), false);
    assert.equal(noopMock.replaceCalls.length, 0);
    assert.equal(noopMock.windowMock.location.search, "?foo=1&bar=2");
    assert.equal(noopMock.windowMock.location.hash, "#section");
    assert.deepEqual(noopMock.history.state, { untouched: true });
  } finally {
    noopMock.restore();
  }
});

test("D575 P3 StrictMode 이중 mount는 중단된 자동 검사를 pendingYaml로 재개하고 새로고침 시 중복 실행하지 않는다", () => {
  const yaml = 'version: "1.2"\nmetadata:\n  name: StrictMode 재개\n';
  const mock = installWindowMock(`http://localhost:3000/builder/import${encodeStrategyHandoffHash(yaml)}`);
  try {
    const refs: StrategyHandoffRefs = { handled: false, pendingYaml: null };
    let source = "";
    const checked: string[] = [];
    const errors: string[] = [];
    type StartedCheck = {
      seq: number;
      yaml: string;
      controller: AbortController;
      succeed: () => void;
      fail: (error: Error) => void;
    };
    const starts: StartedCheck[] = [];
    let seq = 0;
    let activeController: AbortController | null = null;

    // 컴포넌트 check() 의 seq/AbortController 수명과 pendingYaml 해제 시점을 재현한다.
    const startCheck = (handoffYaml: string): StartedCheck => {
      seq += 1;
      activeController?.abort();
      activeController = null;
      const controller = new AbortController();
      activeController = controller;
      const checkSeq = seq;
      const started: StartedCheck = {
        seq: checkSeq,
        yaml: handoffYaml,
        controller,
        succeed() {
          if (checkSeq !== seq) return;
          refs.pendingYaml = null;
          checked.push(handoffYaml);
          activeController = null;
        },
        fail(error: Error) {
          if (checkSeq !== seq) return;
          refs.pendingYaml = null;
          errors.push(error.message);
          activeController = null;
        },
      };
      starts.push(started);
      return started;
    };
    const callbacks = {
      onInvalid: (message: string) => errors.push(message),
      onYaml: (handoffYaml: string) => {
        source = handoffYaml;
        startCheck(handoffYaml);
      },
    };

    // Mount 1: 해시를 읽어 source 반영·자동 검사(seq 1) 시작 직후 URL 해시가 제거된다.
    assert.equal(runStrategyHandoffEffect(refs, callbacks), "yaml");
    const mount1 = starts[0];
    assert.equal(mount1.seq, 1);
    assert.equal(mount1.yaml, yaml);
    assert.equal(source, yaml);
    assert.equal(refs.pendingYaml, yaml);
    assert.equal(mock.windowMock.location.hash, "");
    assert.equal(mock.replaceCalls.length, 1);

    // Cleanup 1(검사 완료 전): seq 증가 + abort. 구 검사의 abort 오류는 무시되고 pendingYaml 유지.
    seq += 1;
    mount1.controller.abort();
    activeController = null;
    const abortError = new Error("The operation was aborted.");
    abortError.name = "AbortError";
    mount1.fail(abortError);
    assert.equal(mount1.controller.signal.aborted, true);
    assert.deepEqual(errors, []);
    assert.deepEqual(checked, []);
    assert.equal(refs.pendingYaml, yaml);

    // Remount 2: 이미 비워진 해시 대신 보존된 YAML로 검사를 재개한다.
    assert.equal(runStrategyHandoffEffect(refs, callbacks), "resumed");
    assert.equal(starts.length, 2);
    const mount2 = starts[1];
    assert.ok(mount2.seq > mount1.seq);
    assert.equal(mount2.yaml, yaml);
    assert.equal(source, yaml);
    assert.equal(mock.replaceCalls.length, 1);
    assert.equal(mock.windowMock.location.hash, "");
    mount2.succeed();
    assert.deepEqual(checked, [yaml]);
    assert.equal(refs.pendingYaml, null);
    assert.deepEqual(errors, []);

    // 검사 완료 뒤 재마운트는 중복 검사 없이 건너뛴다.
    assert.equal(runStrategyHandoffEffect(refs, callbacks), "skipped");
    assert.equal(starts.length, 2);
    assert.deepEqual(checked, [yaml]);

    // 새로고침: 정리된 URL과 새 refs 로 다시 시작하면 중복 핸드오프가 없다.
    const reloadedRefs: StrategyHandoffRefs = { handled: false, pendingYaml: null };
    assert.equal(runStrategyHandoffEffect(reloadedRefs, callbacks), "none");
    assert.equal(reloadedRefs.handled, true);
    assert.equal(reloadedRefs.pendingYaml, null);
    assert.equal(starts.length, 2);
    assert.equal(mock.replaceCalls.length, 1);
  } finally {
    mock.restore();
  }
});

test("D575 P3 무효 핸드오프 해시는 오류를 알리고 theme·bt_yaml만 제거하며 재마운트에서 반복하지 않는다", () => {
  const mock = installWindowMock(
    "http://localhost:3000/builder?foo=1&theme=light#section&bt_yaml=@@@",
    { state: { keep: 1 } },
  );
  try {
    const refs: StrategyHandoffRefs = { handled: false, pendingYaml: null };
    const invalid: string[] = [];
    let yamlStarts = 0;
    const callbacks = {
      onInvalid: (message: string) => invalid.push(message),
      onYaml: () => { yamlStarts += 1; },
    };

    assert.equal(runStrategyHandoffEffect(refs, callbacks), "invalid");
    assert.equal(invalid.length, 1);
    assert.match(invalid[0], /base64url/);
    assert.equal(mock.windowMock.location.search, "?foo=1&theme=light");
    assert.equal(mock.windowMock.location.hash, "#section");
    assert.deepEqual(mock.history.state, { keep: 1 });
    assert.equal(refs.pendingYaml, null);

    assert.equal(applyThemeFromUrlQuery(), "light");
    assert.equal(mock.windowMock.location.search, "?foo=1");
    assert.equal(mock.windowMock.location.hash, "#section");
    assert.deepEqual(mock.history.state, { keep: 1 });
    assert.equal(mock.storage.getItem("ds-theme"), "light");

    assert.equal(runStrategyHandoffEffect(refs, callbacks), "skipped");
    assert.equal(invalid.length, 1);
    assert.equal(yamlStarts, 0);
  } finally {
    mock.restore();
  }
});

test("D575 P1-1/P2-3 검사 경고는 강조 박스에 모든 항목을 누락 없이 표시하고 빈 경고는 숨긴다", () => {
  const warnings = [
    "MINUTE_REPRODUCIBILITY: 분봉 워치봇에서 재현하지 못하는 지표가 포함되어 있습니다.",
    "direction 파라미터는 분봉에서 지원되지 않습니다.",
    "시간대 보호 지표는 장중 분봉에서만 동작합니다.",
  ];
  const html = renderToStaticMarkup(createElement(StrategyImportWarnings, { warnings }));
  assert.match(html, /data-testid="strategy-import-warnings"/);
  assert.match(html, /role="status"/);
  assert.match(html, /ds-alert--warning/);
  assert.match(html, /주의사항 \(3건\)/);
  for (const warning of warnings) {
    assert.ok(html.includes(warning), `missing warning: ${warning}`);
  }

  const empty = renderToStaticMarkup(createElement(StrategyImportWarnings, { warnings: [] }));
  assert.equal(empty, "");
  assert.ok(!empty.includes("strategy-import-warnings"));
});

test("D575 P1-1/P2-3 StrategyImportPage 는 checked.warnings 를 StrategyImportWarnings 로 렌더한다", () => {
  const pageSource = readFileSync(new URL("./StrategyImportPage.tsx", import.meta.url), "utf8");
  assert.match(pageSource, /<StrategyImportWarnings warnings=\{checked\.warnings\} \/>/);
  assert.ok(!pageSource.includes("checked.warnings.map"));
});

test("BB-WTS-UI-017/019 & BB-FE-043: 오류 경고색 배너·locked 경합 방지·단일 h1 계약을 지킨다", () => {
  const html = renderToStaticMarkup(createElement(StrategyImportPage));
  const h1Matches = html.match(/<h1\b[^>]*class="ds-topbar-title"/g) ?? [];
  assert.equal(h1Matches.length, 1, "BoardShell 이 단일 h1.ds-topbar-title 을 렌더한다");
  assert.equal((html.match(/<h1\b/g) ?? []).length, 1, "내부 중복 h1 이 없다");

  const pageSource = readFileSync(new URL("./StrategyImportPage.tsx", import.meta.url), "utf8");
  assert.match(pageSource, /if \(!checked \|\| locked\) return;/);
  assert.match(pageSource, /aria-label="보관 방식"[\s\S]*?disabled=\{locked\}/);
  assert.match(pageSource, /disabled=\{locked\} onClick=\{receive\}/);
  assert.match(pageSource, /role="alert"[\s\S]*?var\(--ds-danger\)/);
});
