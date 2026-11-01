// cd tests/e2e && WTS_OUT=/absolute/result WTS_PRODUCT_SHA=... WTS_IMAGE_REVISION=... node .qa-walk/walk.mjs
// W4b execution belongs to the orchestrator. Fixed actual five-tab sample; no arbitrary N.
import { run } from './measure.mjs';
await run(5, 'walk');
