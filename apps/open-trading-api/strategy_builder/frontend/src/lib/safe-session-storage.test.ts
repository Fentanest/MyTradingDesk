import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import test from "node:test";
import { getSafeSessionStorage, sessionStore } from "./safe-session-storage";

function withWindow(descriptor: PropertyDescriptor | undefined, run: () => void) {
  const had = Object.getOwnPropertyDescriptor(globalThis, "window");
  if (descriptor) Object.defineProperty(globalThis, "window", { configurable: true, ...descriptor });
  else delete (globalThis as { window?: unknown }).window;
  try {
    run();
  } finally {
    if (had) Object.defineProperty(globalThis, "window", had);
    else delete (globalThis as { window?: unknown }).window;
  }
}

test("getSafeSessionStorage returns null outside a browser", () => {
  withWindow(undefined, () => {
    assert.equal(getSafeSessionStorage(), null);
    assert.equal(sessionStore(), null);
  });
});

test("getSafeSessionStorage returns window.sessionStorage when accessible", () => {
  const storage = { getItem: () => null, setItem: () => undefined };
  withWindow({ value: { sessionStorage: storage }, writable: true }, () => {
    assert.equal(getSafeSessionStorage(), storage);
  });
});

test("getSafeSessionStorage swallows blocked-storage access errors", () => {
  const windowValue = {
    get sessionStorage(): Storage {
      throw new DOMException("blocked", "SecurityError");
    },
  };
  withWindow({ value: windowValue, writable: true }, () => {
    assert.equal(getSafeSessionStorage(), null);
  });
});
