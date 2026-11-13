import "@/test-support/network-isolation";
import test from "node:test";
import assert from "node:assert/strict";
import fs from "node:fs";

const page = fs.readFileSync(new URL("../../app/markets/investor-aggregates/page.tsx", import.meta.url), "utf8");
