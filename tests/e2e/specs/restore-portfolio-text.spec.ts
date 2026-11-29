/** 요구 15(복원): 포트폴리오 화면에 실제로 렌더된 한국어 문구에 개발자 메모·변명·내부 용어가 없다.
 * 원문: dc2216ec^ portfolio-twr.test.ts 「SW-P5 portfolio screen text has no developer notes…」(소스 리터럴 검사)를
 * 실제 렌더 결과 검사로 바꾼 것. 같은 N13 고정 입력(국내외 보유·수익률·비용)이 그린 화면의 innerText 를 본다. */
import { test, expect } from "../support/n13-offline";
import { stage3At, stage3Page, stage3Projection, stage3ReadRoutes } from "../support/n13-stage3-fixture";
const gateway = process.env.WEB_GATEWAY_URL ?? "http://127.0.0.1:18080";
const forbidden = /통화별 증거금 조회|세션 파일|웹 보강|HTTP|근거|미상|단일|요율 유형|다를 수|계산에서 제외|설정에서 지정|보수적|가정|스냅샷|2일치|TWR|NAV|운영자|토큰|scripts\/|게이트웨이|피드|캐시|축 |분모|동결|반올림|유관기관|1센트|미게시|왜곡|공식 일봉|재평가|구간 부족|추정 ·|좁은 화면/;

test("rendered portfolio screen text has no developer notes, excuses or internal terms", async ({ page }) => {
  await page.clock.install({ time: stage3At });
  const data = stage3Page();
  await stage3ReadRoutes(page, data);
  await page.route("**/api/portfolio/projection", r => r.fulfill({ status: 200, contentType: "application/json",
    body: JSON.stringify({ status: "success", tr_id: "N13-STAGE3-FIXTURE", warnings: [], data: stage3Projection(data, r.request().postDataJSON().venue_axis) }) }));
  await page.goto(`${gateway}/trading/portfolio`, { waitUntil: "domcontentloaded" });
  await expect(page.getByTestId("portfolio-holding-row")).toHaveCount(1);
  await page.clock.fastForward(1100);
  await expect(page.getByTestId("portfolio-native-USD")).toBeVisible();
  const text = await page.locator("body").innerText();
  const lines = text.split("\n").filter(line => /[가-힣]/.test(line));
  expect(lines.length).toBeGreaterThan(5);
  const offending = lines.filter(line => forbidden.test(line));
  expect(offending, `forbidden terms rendered: ${JSON.stringify(offending)}`).toEqual([]);
});
