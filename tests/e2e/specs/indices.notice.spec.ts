/** 정식 검수(RV-WTS-UNCOVER-INDEX) 브라우저 반례: 서버의 마지막 확인 시각·부분 연도 안내가 최종 화면에 보이고, 반복 갱신 동안 DOM 이 바뀌지 않는다. 가짜 서버만. */
import {writeFileSync,mkdirSync} from "node:fs";
import path from "node:path";
import {test,expect} from "../support/n13-offline";
import {installIndicesFixture,DAILY,US_START} from "../support/n13-u9-fixture";
test.use({ serviceWorkers: "block" });
const root = process.env.N13_ARTIFACT_DIR ?? "/tmp/n1-forming-artifacts";
const gateway = process.env.WEB_GATEWAY_URL ?? "http://127.0.0.1:18080";
for(const scenario of ["failure","partial"]){
test(`N1 notice on the actual screen: ${scenario}`,async({page})=>{
 await page.clock.install({time:new Date("2026-09-07T03:00:00Z")});
 await installIndicesFixture(page,{forming:true});
 let requests=0;const observed="2026-09-03T15:00:00Z";
 await page.route("**/api/overseas-stock/quote/index-series/**",async route=>{
  requests++;let u=new URL(route.request().url());const intraday=u.searchParams.get("timeframe")==="15m";
  const candle={ts:intraday?US_START:scenario==="partial"?Date.parse("2026-01-01T00:00:00Z")/1000:DAILY,open:5500,high:5503,low:5499,close:5502,volume:0};
  const common={source:"ls-t3518",stale:true,observed_at:observed,forming_bars:[candle]};
  const body=scenario==="failure"?{...common,candles:[],display_bars:[candle],unavailable:true,stale_reason:`조회 실패 · 마지막 확인 ${observed}`}:
   {...common,candles:[candle],partial_periods:["2026"],stale_reason:"연봉 2026 은(는) 받은 월봉만으로 만든 부분값입니다(일부 월 누락)"};
  await route.fulfill({status:200,contentType:"application/json",body:JSON.stringify(body)});
 });
 await page.goto(gateway+"/trading/markets/indices",{waitUntil:"networkidle"});
 await page.getByRole("button",{name:/^S&P 500 미국 대형주/}).click();
 await page.getByRole("button",{name:scenario==="failure"?"일":"년",exact:true}).click();
 const state=page.getByTestId("indices-data-state");await expect(state).toContainText(scenario==="failure"?"조회 실패":"부분값");
 const text=await state.innerText();const node=await state.elementHandle();
 const samples=[];for(let i=0;i<6;i++){samples.push(await state.innerText());await page.waitForTimeout(500)}
 const beforePoll=requests;
 let pollEvidence:any=null;
 if(scenario==="failure"){
  await page.getByRole("button",{name:"당일",exact:true}).click();
  await expect(state).toContainText("조회 실패");
  await state.evaluate(el=>{const e=el as any;e.__rvChanges=0;e.__rvObserver=new MutationObserver(()=>e.__rvChanges++);e.__rvObserver.observe(el,{childList:true,characterData:true,subtree:true})});
  const pollText=await state.innerText();const pollNode=await state.elementHandle();
  for(let i=0;i<2;i++){await page.clock.runFor(61000);await page.waitForTimeout(100);await expect(state).toContainText("조회 실패")}
  pollEvidence={before:pollText,after:await state.innerText(),sameNode:await state.evaluate((el,old)=>el===old,pollNode),mutations:await state.evaluate(el=>(el as any).__rvChanges),requestsBefore:beforePoll,requestsAfter:requests};
 }

 const sameNode=await state.evaluate((el,old)=>el===old,node);
 mkdirSync(root,{recursive:true});await page.screenshot({path:path.join(root,scenario+".png")});
 writeFileSync(path.join(root,scenario+".json"),JSON.stringify({text,samples,sameNode,requests,observed,pollEvidence},null,2));
 expect(new Set(samples).size).toBe(1);expect(sameNode).toBe(true);
 // This assertion expresses the task's actual user-visible requirement.
 if(scenario==="failure")expect(text).toContain(observed);else expect(text).toContain("부분값");
});}
