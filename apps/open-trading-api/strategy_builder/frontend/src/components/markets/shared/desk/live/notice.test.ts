import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import test from "node:test";

import { openKisNoticeStream } from "./notice";

class FakeWebSocket {
  static readonly CONNECTING = 0;
  static readonly OPEN = 1;
  static readonly CLOSING = 2;
  static readonly CLOSED = 3;
  static instances: FakeWebSocket[] = [];

  readyState = FakeWebSocket.CONNECTING;
  onopen: (() => void) | null = null;
  onclose: ((event: CloseEvent) => void) | null = null;
  onerror: ((event: Event) => void) | null = null;
  onmessage: ((event: MessageEvent) => void) | null = null;
  sent: string[] = [];

  constructor(readonly url: string) {
    FakeWebSocket.instances.push(this);
  }

  send(payload: string) {
    this.sent.push(payload);
  }

  close() {
    if (this.readyState === FakeWebSocket.CLOSED) return;
    this.readyState = FakeWebSocket.CLOSED;
    this.onclose?.({} as CloseEvent);
  }

  open() {
    this.readyState = FakeWebSocket.OPEN;
    this.onopen?.();
  }

  serverClose() {
    this.close();
  }
}

async function waitFor(predicate: () => boolean, timeoutMs = 200): Promise<void> {
  const deadline = Date.now() + timeoutMs;
  while (!predicate()) {
    if (Date.now() >= deadline) throw new Error("condition timed out");
    await new Promise((resolve) => setTimeout(resolve, 1));
  }
}

test("체결통보 WS가 비정상 종료되면 같은 TR과 HTS ID로 재연결하고 cleanup은 재시도를 취소한다", async () => {
  const originalWebSocket = globalThis.WebSocket;
  FakeWebSocket.instances = [];
  globalThis.WebSocket = FakeWebSocket as unknown as typeof WebSocket;
  const statuses: boolean[] = [];
  // The stream loads its socket module with a dynamic import. Load it first so the waits below measure the
  // stream's own behaviour, not module loading time under host load (that made the first 200ms wait expire).
  await import("@/lib/api/realtime");
  let close: (() => void) | null = null;

  try {
    close = openKisNoticeStream({
      ctx: { mode: "prod", realtimeUserId: "HTS-USER" },
      trId: "H0STCNI0",
      normalizeCode: (code) => code,
      onNotice: () => undefined,
      onStatus: (connected) => statuses.push(connected),
      reconnectBaseMs: 1,
      reconnectMaxMs: 2,
    });

    await waitFor(() => FakeWebSocket.instances.length === 1);
    const first = FakeWebSocket.instances[0];
    first.open();
    assert.deepEqual(JSON.parse(first.sent[0]), {
      action: "subscribe",
      tr_id: "H0STCNI0",
      tr_key: "HTS-USER",
    });

    first.serverClose();
    await waitFor(() => FakeWebSocket.instances.length === 2);
    const second = FakeWebSocket.instances[1];
    second.open();
    assert.deepEqual(JSON.parse(second.sent[0]), {
      action: "subscribe",
      tr_id: "H0STCNI0",
      tr_key: "HTS-USER",
    });
    assert.deepEqual(statuses.slice(-2), [false, true]);

    close!();
    await new Promise((resolve) => setTimeout(resolve, 5));
    assert.equal(FakeWebSocket.instances.length, 2);
    assert.equal(statuses.at(-1), false);
  } finally {
    // Always cancel the stream before restoring the real WebSocket: a failed assertion used to leave it alive, and
    // its pending reconnect then opened a real socket (ws://127.0.0.1:2997 in Node) that kept the run from exiting.
    close?.();
    globalThis.WebSocket = originalWebSocket;
  }
});
