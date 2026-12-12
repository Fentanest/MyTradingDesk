import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import { readdirSync, readFileSync, statSync } from "node:fs";
import { join } from "node:path";
import test from "node:test";
import { randomUUID } from "./random-uuid";

const V4 = /^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/;

function withCrypto(value: unknown, run: () => void) {
  const descriptor = Object.getOwnPropertyDescriptor(globalThis, "crypto");
  Object.defineProperty(globalThis, "crypto", { value, configurable: true, writable: true });
  try { run(); } finally {
    if (descriptor) Object.defineProperty(globalThis, "crypto", descriptor); else delete (globalThis as { crypto?: unknown }).crypto;
  }
}

test("randomUUID 는 crypto.randomUUID 가 없으면 getRandomValues 로 v4 UUID 를 만든다", () => {
  withCrypto({ getRandomValues: (bytes: Uint8Array) => { for (let i = 0; i < bytes.length; i += 1) bytes[i] = (i * 37 + Math.floor(Math.random() * 256)) & 255; return bytes; } }, () => {
    const seen = new Set<string>();
    for (let i = 0; i < 50; i += 1) {
      const id = randomUUID();
      assert.match(id, V4);
      seen.add(id);
    }
    assert.equal(seen.size, 50);
  });
});

test("randomUUID 는 보안 난수가 전혀 없으면 Math.random 폴백 없이 예외를 던진다", () => {
  const original = Math.random;
  let used = 0;
  Math.random = () => { used += 1; return 0.5; };
  try {
    withCrypto({}, () => assert.throws(() => randomUUID(), /getRandomValues/));
    withCrypto(undefined, () => assert.throws(() => randomUUID(), /getRandomValues/));
  } finally { Math.random = original; }
  assert.equal(used, 0);
});

test("프로덕션 소스에 무보호 crypto.randomUUID( · crypto.subtle 호출이 없다", () => {
  const root = new URL("../", import.meta.url).pathname;
  const offenders: string[] = [];
  const walk = (dir: string) => {
    for (const name of readdirSync(dir)) {
      const path = join(dir, name);
      if (statSync(path).isDirectory()) { walk(path); continue; }
      if (!/\.(ts|tsx)$/.test(name) || /\.test\./.test(name) || path.endsWith("/random-uuid.ts")) continue;
      const text = readFileSync(path, "utf8");
      // typeof ... randomUUID === "function" 가드가 있는 파일의 호출만 허용한다.
      const guarded = /typeof\s+[\w.?]*randomUUID\s*===\s*["']function["']/.test(text);
      text.split("\n").forEach((line, index) => {
        if (/\bcrypto\.subtle\b/.test(line) || (!guarded && /\b(?:crypto\??|cryptoApi)\.randomUUID\(/.test(line))) offenders.push(`${path}:${index + 1}`);
      });
    }
  };
  walk(root);
  assert.deepEqual(offenders, []);
});
