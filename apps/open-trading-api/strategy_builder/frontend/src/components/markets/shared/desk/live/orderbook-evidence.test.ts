import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import test from "node:test";
import { mergeDeskOrderbook } from "./orderbook";
import { orderbookClock, orderbookScope, type OrderbookEvidence } from "./orderbook-evidence";
import type { DeskLiveBookSnapshot, DeskLiveOverlay } from "./types";

const clock = (market: "kr" | "us", ms: number) => `${market === "kr" ? "Asia/Seoul" : "America/New_York"}:${new Date(Date.UTC(2026,10,12,10,0)+ms).toISOString().slice(0,19).replaceAll(/[-:T]/g,"")}`;
function native(market: "kr" | "us", at: number, px=100): DeskLiveBookSnapshot {
 return { code: market === "kr" ? "005930" : "AAPL", scopeKey: orderbookScope(market,market === "kr" ? "UN" : "regular",market === "kr" ? "005930" : "AAPL"), clockKey: clock(market,at),
  asks:[{px: px+1,qty:7}],bids:[{px,qty:6}],totalAsk:7,totalBid:6,orderbookStrength:85.7,tradeStrength:null,spread:1,syncedAt:"2026-11-12 10:00:00",ts:100000+at,receivedAt:at };
}
function poll(book: DeskLiveBookSnapshot, receivedAt: number, requestedAt=receivedAt-10): Pick<DeskLiveOverlay,"asks"|"bids"|"orderbookMeta"> {
 return { asks:book.asks,bids:book.bids,orderbookMeta:{scopeKey:book.scopeKey,clockKey:book.clockKey,requestedAt,totalAsk:book.totalAsk,totalBid:book.totalBid,tradeStrength:null,tradeStrengthStatus:"idle",orderbookStrength:book.orderbookStrength,expectedPrice:null,expectedVolume:null,spread:1,origin:"live",connected:false,displayOnly:true,orderEntryOnly:false,syncedAt:book.syncedAt,ts:book.ts,receivedAt} };
}
for(const market of ["kr","us"] as const)for(const interval of [5000,9000,30000])test(`${market} sparse ${interval/1000}s: 60 simulated seconds produce zero badge transitions; missed value and recovery produce one each`,()=>{
 let book=native(market,0),cached=poll(book,1),evidence:OrderbookEvidence|null=null,last="live",changes=0;
 const run=(now:number)=>{const result=mergeDeskOrderbook(book,cached,{connected:now-book.receivedAt<2000,pipeAlive:true,hasFrame:true,scopeKey:book.scopeKey,disconnectNote:null},evidence);evidence=result.evidence;const state=result.meta?.dataState ?? "live";if(state!==last){changes++;last=state;}return result;};
 for(let now=0;now<=60000;now+=500){
  if(now%interval===0){book=native(market,now,100+now/interval);cached=poll(book,now+1,now);}
  if(now%2000===0)cached=poll(book,now+10,now+1);
  assert.equal(run(now).meta?.dataState,"live");
 }
 assert.equal(changes,0);
 cached=poll(native(market,61000,777),61010,61001);assert.equal(run(61020).meta?.dataState,"stalled");assert.equal(changes,1);
 cached=poll(native(market,59000,99),62000,61990);assert.equal(run(62010).meta?.dataState,"stalled","an older cache cannot erase the missed version");assert.equal(changes,1);
 book=native(market,63000,777);assert.equal(run(63000).meta?.dataState,"live");assert.equal(changes,2);
});

test("equal-clock revisions, late replies, missing source clocks and context switches have explicit evidence",()=>{
 const a=native("us",100),conn={connected:false,pipeAlive:true,hasFrame:true,scopeKey:a.scopeKey,disconnectNote:null};
 let cached=poll({...native("us",100,200),clockKey:a.clockKey},300,200);
 let result=mergeDeskOrderbook(a,cached,conn);assert.equal(result.meta?.dataState,"stalled");
 result=mergeDeskOrderbook({...a,receivedAt:400,asks:[{px:201,qty:7}],bids:[{px:200,qty:6}]},cached,conn,result.evidence);assert.equal(result.meta?.dataState,"live");
 cached=poll({...native("us",100,200),clockKey:a.clockKey},300,50);assert.equal(mergeDeskOrderbook(a,cached,conn).meta?.dataState,"live","an in-flight old query cannot accuse the stream");
 const oldSameClock=poll({...native("us",100,200),ts:a.ts!-1},300,200);assert.equal(mergeDeskOrderbook(a,oldSameClock,conn).meta?.dataState,"live");
 const missing={...a,clockKey:null,ts:1000};cached=poll({...missing,asks:[{px:301,qty:7}],bids:[{px:300,qty:6}],ts:1001},300,200);
 assert.equal(mergeDeskOrderbook(missing,cached,conn).meta?.dataState,"stalled");
 assert.equal(mergeDeskOrderbook({...missing,ts:undefined},{...cached,orderbookMeta:{...cached.orderbookMeta!,ts:undefined}},conn).meta?.dataState,"fallback","unknown ordering is not claimed live or missed");
 const nx=orderbookScope("kr","NX","005930");const switched=mergeDeskOrderbook(a,cached,{...conn,scopeKey:nx});assert.equal(switched.asks,undefined);assert.equal(switched.evidence.missed,null);
 const first=poll({...native("kr",100),scopeKey:nx},300,200);assert.equal(mergeDeskOrderbook(null,first,{...conn,scopeKey:nx,hasFrame:false}).meta?.dataState,"fallback");
 assert.equal(mergeDeskOrderbook(a,poll(a,300,200),{...conn,hasFrame:false}).meta?.dataState,"fallback","a new connection needs its own native frame");
 assert.equal(orderbookClock({date:"20261111",hotime:"235959",tz:"America/New_York"},"us"),orderbookClock({},"us","2026-11-12T04:59:59Z"));
 assert.equal(orderbookClock({hotime:"000001"},"us"),null);
});

test("a native packet already received but waiting for rendering is not called missed",()=>{
 const applied=native("us",100,100),raw=native("us",1000,200);
 const cached=poll(raw,1100,1050);cached.orderbookMeta={...cached.orderbookMeta!,streamEvidence:raw};
 const result=mergeDeskOrderbook(applied,cached,{connected:false,pipeAlive:true,hasFrame:true,scopeKey:raw.scopeKey,disconnectNote:null});
 assert.equal(result.meta?.dataState,"live");assert.equal(result.asks?.[0].px,201);
});

test("retained auxiliary data is still compared and its query failure remains visible",()=>{
 const a=native("us",100),cached=poll(a,300,200);cached.orderbookMeta={...cached.orderbookMeta!,queryFailed:true,error:"호가 조회 실패"};
 const connection={connected:false,pipeAlive:true,hasFrame:true,scopeKey:a.scopeKey,disconnectNote:null};
 assert.equal(mergeDeskOrderbook(a,cached,connection).meta?.dataState,"live");
 assert.equal(mergeDeskOrderbook(a,cached,connection).meta?.error,"호가 조회 실패");
 assert.equal(mergeDeskOrderbook(a,cached,{...connection,connected:true}).meta?.dataState,"live");
});
