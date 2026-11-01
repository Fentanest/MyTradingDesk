// cd tests/e2e && WTS_OUT=/absolute/result WTS_PRODUCT_SHA=... WTS_IMAGE_REVISION=... node .qa-walk/trace1.mjs
// Same tool/settings as five tabs, with the fixed 005930 single-tab sample.
import { run } from './measure.mjs';
await run(1, 'trace1');
