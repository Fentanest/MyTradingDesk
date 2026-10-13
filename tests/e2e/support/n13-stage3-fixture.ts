/** Stage3 UI inputs extend the exact Go page/projection goldens only with a
 * verified empty second account and known performance points. All endpoints are
 * page-local mocks. No source completeness is inferred from a broker response. */
import { readFileSync } from "node:fs";
import path from "node:path";
import type { Page } from "@playwright/test";
const root=path.resolve(__dirname,"../../..");
const load=(name:string)=>JSON.parse(readFileSync(path.join(root,"tests/fixtures/n13-stage3",name),"utf8"));
export const stage3At=new Date("2026-09-02T20:11:00Z");
export const emptyRef="acct_ABCDEFGHIJKLMNOPQRSTUVWX";
export function stage3Page(){
 const page=load("page-v3.json"),empty=structuredClone(page.valuations[0]);empty.account_ref=emptyRef;empty.broker="ls";empty.broker_label="LS증권";empty.nav_krw=0;empty.holding_count=0;
 empty.native_currency_totals=empty.native_currency_totals.map((v:Record<string,unknown>)=>{for(const key of ["purchase_amount","display_purchase_amount","evaluation_amount","cash_amount","gross_profit_loss"]){const m=v[key] as Record<string,unknown>;m.amount="0";m.status="available";}for(const key of ["gross_return_pct","projected_after_cost_return_pct"]){const m=v[key] as Record<string,unknown>;m.value_pct=null;m.status="unavailable";}return v;});page.valuations.push(empty);
 page.twr=[{broker:"ls",account_ref:emptyRef,points:[{date:"2026-09-01",daily_return_pct:null,cumulative_return_pct:0,status:"unavailable",adjusted:false,reason:"no_prior_snapshot"},{date:"2026-09-02",daily_return_pct:1,cumulative_return_pct:1,status:"available",adjusted:false,reason:"cashflow_unavailable_unadjusted"}]}];
 page.performance_state={status:"unavailable",reason:"partial",logical_date:"2026-09-02",expected_accounts:2,complete_accounts:1,unrecorded_accounts:1,recorded_points:1};
 return page;
}
export function stage3Projection(page:ReturnType<typeof stage3Page>,axis="UN"){
 const projection=load("projection-v2.json");projection.holding_generation=page.holding_generation;projection.venue_axis=axis==="J"?"KRX":axis==="NX"?"NXT":"UN";
 projection.account_valuations.push({account_ref:emptyRef,broker:"ls",native_currency_totals:page.valuations[1].native_currency_totals});return projection;
}
export async function stage3ReadRoutes(page:Page,data:ReturnType<typeof stage3Page>){
 const envelope=(data:unknown)=>JSON.stringify({status:"success",tr_id:"N13-STAGE3-FIXTURE",warnings:[],data});
 for(const endpoint of ["snapshots","overview","performance"]){await page.route(`**/api/portfolio/${endpoint}`,r=>r.fulfill({status:200,contentType:"application/json",body:envelope(data)}));}
 await page.route("**/api/portfolio/public-performance",r=>r.fulfill({status:200,contentType:"application/json",body:JSON.stringify({schema_version:2,status:"unavailable",as_of_date:"",curve:[],period_returns_pct:{one_day:null,one_month:null,ytd:null,all:null}})}));
 await page.route("**/api/markets/realtime/prices?**",r=>r.fulfill({status:200,contentType:"application/json",body:JSON.stringify({quotes:[{code:"AAPL",present:true,price:33.333,change_pct:0.009,date:"20260902",trade_time:"161100",tz:"America/New_York",session_code:"after",session:"after",recv_ts:stage3At.getTime(),open:33.33,high:34,low:33,acc_volume:100}]})}));
}
