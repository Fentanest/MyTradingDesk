import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import test from "node:test";
import { formatRiskNumber } from "./format";
import {
  pendingDryActionFor,
  watchBotDryActionLabel,
} from "@/components/board/watch-bot/useWatchBotConfirmation";
import { hostnameFromOrigin } from "@/generated/frontend-shared/utils/service-links";

test("formatRiskNumber matches the shared WatchBot risk display rule", () => {
  assert.equal(formatRiskNumber(0), "0");
  assert.equal(formatRiskNumber(1234.56), "1,234.6");
  assert.equal(formatRiskNumber(100), "100");
});

test("pending dry actions carry job id, action and label", () => {
  assert.equal(watchBotDryActionLabel("start"), "작업을 시작할까요?");
  assert.equal(watchBotDryActionLabel("run-now"), "이 작업을 지금 실행할까요?");
  assert.deepEqual(pendingDryActionFor("job-1", "run-now"), {
    jobId: "job-1",
    action: "run-now",
    label: "이 작업을 지금 실행할까요?",
  });
});

test("hostnameFromOrigin survives malformed links", () => {
  assert.equal(hostnameFromOrigin("https://finance.naver.com/item/1"), "finance.naver.com");
  assert.equal(hostnameFromOrigin("not a url"), "");
});
