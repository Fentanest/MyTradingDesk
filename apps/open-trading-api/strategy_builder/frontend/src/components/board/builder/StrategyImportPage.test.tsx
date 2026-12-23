import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import test from "node:test";
import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { parseYamlToBuilderState } from "@/lib/builder/yamlImporter";
import type { StoredStrategy } from "@/types/builder";
import { ImportedStrategyCard, StrategyImportPage, buildBacktestEditorUrl, resolveStrategyHandoffHash } from "./StrategyImportPage";
import { encodeStrategyHandoffHash } from "@/generated/frontend-shared/utils/service-links";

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
