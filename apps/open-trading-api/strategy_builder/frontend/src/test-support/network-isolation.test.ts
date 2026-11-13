import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import { readdirSync, readFileSync } from "node:fs";
import path from "node:path";
import test from "node:test";
import { fileURLToPath } from "node:url";
import ts from "typescript";

// 프런트 패키지의 모든 *.test.ts(x) 는 시험 공통 초기화를 **첫 문장**으로 import 해야 한다 — 그래야 어떤 실행
// 방법(npm test·node --test·--test 없는 직접 실행)에서도 제품 API·스트림 모듈보다 먼저 주소가 닫힌 값으로 고정된다.
// src/generated 는 frontend-shared 에서 동기화되는 사본이라(이 패키지의 시험 대상 아님, 생성물 검사로 보호) 제외한다.
const FRONTEND = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "../..");
const INIT = "@/test-support/network-isolation";

function testFiles(dir: string, out: string[] = []): string[] {
  for (const entry of readdirSync(dir, { withFileTypes: true })) {
    const full = path.join(dir, entry.name);
    if (entry.isDirectory()) {
      if (!["node_modules", ".next"].includes(entry.name) && full !== path.join(FRONTEND, "src", "generated")) testFiles(full, out);
    } else if (/\.test\.tsx?$/.test(entry.name)) out.push(full);
  }
  return out;
}

test("every frontend test file imports the network-isolation init as its first statement", () => {
  const files = testFiles(FRONTEND);
  assert.ok(files.length > 100, `test discovery found only ${files.length} files`);
  const missing = files.filter(file => {
    const source = ts.createSourceFile(file, readFileSync(file, "utf8"), ts.ScriptTarget.Latest, false,
      file.endsWith(".tsx") ? ts.ScriptKind.TSX : ts.ScriptKind.TS);
    const first = source.statements[0];
    return !(first && ts.isImportDeclaration(first) && !first.importClause &&
      ts.isStringLiteral(first.moduleSpecifier) && first.moduleSpecifier.text === INIT);
  }).map(file => path.relative(FRONTEND, file));
  assert.deepEqual(missing, [], `첫 문장이 import "${INIT}"; 가 아닌 시험 파일`);
});
