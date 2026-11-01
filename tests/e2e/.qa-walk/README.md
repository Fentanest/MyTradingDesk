# WTS KR entry measurement (W4a)

W4b is run by the orchestrator. Both samples use the same `measure.mjs` and the
same viewport/session/period/default-selection policy. Install the existing locked
E2E dependencies with `npm ci` in `tests/e2e`; no additional framework is needed.

```bash
cd tests/e2e
WTS_OUT=/absolute/evidence/before/single WTS_PRODUCT_SHA=<deployed-source-sha> WTS_IMAGE_REVISION=<image-revision> node .qa-walk/trace1.mjs
WTS_OUT=/absolute/evidence/before/five WTS_PRODUCT_SHA=<deployed-source-sha> WTS_IMAGE_REVISION=<image-revision> node .qa-walk/walk.mjs
```

The default origin is `https://10.20.10.229:8443`; `WTS_BASE` must be an origin.
`WTS_TOKEN_FILE` may select the existing local operator-token file; its content
is used only in the login form. Never enable HAR, storageState serialization,
Playwright tracing or login screenshots. `WTS_HEADED=1` selects headed Chromium
when visibility needs an actual-window check. No app visibility override is used.

The before image must include only the W4a diagnostic attributes, before W1/W2
behavior changes. Old images lacking those attributes fail closed. Use the same
measurement hashes for before and after. Single sample is 005930; five sample is
005930/009150/035420/079550/086520 in five independent contexts, all retained.
Missing targets, login failure, hidden pages, failed/unfinished target requests,
old generations, wrong context, non-live charts and zero requests never pass.
Target selection uses actual click-capture timestamps, with a 40-second observation
window, separate daily/price display times and intermediate errors. Single display
limits are three seconds; the five-tab daily limit is 40 seconds. Five tabs do not
inherit a new three-second limit. This script does not execute orders or cancel APIs.

The JSON preserves pre-click traffic and unfinished connections. Request IDs are
local observation IDs, not a server correlation ID. Requests contain only allowed
market coordinates, status/lifecycle/numeric timing; unrelated paths are redacted.
JS chunk path-set hash identifies the loaded bundle set, not the deployed source.
CDP protocol and ResourceTiming cannot isolate proxy/Next or app slot wait by
themselves; those fields stay unknown. Normal open SSE differs from transport
failure; WebSockets are listed without payloads.

`passed` is the browser sample verdict. `comparisonReady` deliberately stays false:
W4b must separately bind the actual deployed SHA/image/bundle, server page/lease
drain, cold/warm coordinates, server one-minute load/CPU/IO and other concurrent
work. Host load snapshots concern the measurement host only. `WTS_EVIDENCE_REF`
is a nonsecret reference to that external evidence; it is not parsed as proof.
Do not delete production caches or stop other work to manufacture cold/idle results.
No browser run or operating-performance claim is included in W4a.

Offline minimum checks:

```bash
node --test .qa-walk/measure.test.mjs
```
