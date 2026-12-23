import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import { createHash } from "node:crypto";
import { readdirSync, readFileSync, statSync } from "node:fs";
import { join } from "node:path";
import test from "node:test";
import {
  randomUUID,
  safeRandomUUID,
  sha256Hex,
} from "./random-uuid";

const V4 = /^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/;

function withCrypto(value: unknown, run: () => void) {
  const descriptor = Object.getOwnPropertyDescriptor(globalThis, "crypto");
  Object.defineProperty(globalThis, "crypto", { value, configurable: true, writable: true });
  try { run(); } finally {
    if (descriptor) Object.defineProperty(globalThis, "crypto", descriptor); else delete (globalThis as { crypto?: unknown }).crypto;
  }
}

test("randomUUID·safeRandomUUID 는 LAN HTTP(getRandomValues만 존재)에서 v4 UUID 를 만든다", () => {
  let counter = 0;
  withCrypto({
    getRandomValues: (bytes: Uint8Array) => {
      for (let i = 0; i < bytes.length; i += 1) {
        counter += 1;
        bytes[i] = (counter * 31 + i * 17 + Math.floor(Math.random() * 256)) & 255;
      }
      return bytes;
    },
  }, () => {
    const seen = new Set<string>();
    for (let i = 0; i < 50; i += 1) {
      const id = randomUUID();
      assert.match(id, V4);
      seen.add(id);
      const safe = safeRandomUUID();
      assert.match(safe, V4);
      seen.add(safe);
    }
    assert.equal(seen.size, 100);
  });
});

test("randomUUID 는 crypto 자체가 없어도 RFC 4122 v4 UUID 를 만든다", () => {
  withCrypto(undefined, () => {
    const seen = new Set<string>();
    for (let i = 0; i < 50; i += 1) {
      const id = randomUUID();
      assert.match(id, V4);
      seen.add(id);
    }
    assert.equal(seen.size, 50);
  });
});

test("sha256Hex 는 공용 safe-crypto 구현과 node:crypto 가 일치한다(fallback 포함)", async () => {
  const samples = ["", "abc", "한글 전략 해시 005930", "x".repeat(128)];
  for (const text of samples) {
    const expected = createHash("sha256").update(text, "utf8").digest("hex");
    assert.equal(await sha256Hex(text), expected);
  }
  const descriptor = Object.getOwnPropertyDescriptor(globalThis, "crypto");
  Object.defineProperty(globalThis, "crypto", {
    value: { getRandomValues: (bytes: Uint8Array) => bytes },
    configurable: true,
    writable: true,
  });
  try {
    for (const text of samples) {
      const expected = createHash("sha256").update(text, "utf8").digest("hex");
      assert.equal(await sha256Hex(text), expected, "crypto.subtle 없이도 pure SHA-256 으로 일치");
    }
  } finally {
    if (descriptor) Object.defineProperty(globalThis, "crypto", descriptor);
    else delete (globalThis as { crypto?: unknown }).crypto;
  }
});

test("프로덕션 소스에 무보호 crypto.randomUUID( · crypto.subtle 호출이 없다", () => {
  const root = new URL("../", import.meta.url).pathname;
  const offenders: string[] = [];
  const walk = (dir: string) => {
    for (const name of readdirSync(dir)) {
      const path = join(dir, name);
      if (statSync(path).isDirectory()) { walk(path); continue; }
      if (!/\.(ts|tsx)$/.test(name) || /\.test\./.test(name)) continue;
      // 공용 정본과 위임 모듈만 crypto API 를 직접 다룬다.
      if (path.endsWith("/safe-crypto.ts") || path.endsWith("/random-uuid.ts")) continue;
      const text = readFileSync(path, "utf8");
      text.split("\n").forEach((line, index) => {
        if (/\bcrypto\.subtle\b/.test(line) || /\b(?:crypto\??|cryptoApi)\.randomUUID\(/.test(line)) {
          offenders.push(`${path}:${index + 1}`);
        }
      });
    }
  };
  walk(root);
  assert.deepEqual(offenders, []);
});
