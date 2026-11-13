import "@/test-support/network-isolation";
import assert from 'node:assert/strict';
import test from 'node:test';
import {readFileSync} from 'node:fs';
import {apiGetIntraday} from './intraday-http';
import {decodeTodayMinute} from './today-minute';
import {todayIntradayPatch} from '../../components/markets/shared/desk/live/today-intraday';
const decodeWire=async(p:unknown)=>{const previous=globalThis.fetch;globalThis.fetch=(async()=>new Response(JSON.stringify(p),{status:200,headers:{'content-type':'application/json'}})) as typeof fetch;try{return await apiGetIntraday<never>('/api/x')}finally{globalThis.fetch=previous}};
const original=()=>JSON.parse(readFileSync(new URL('./fixtures/n13-u11-today.json',import.meta.url),'utf8'));
test('N17 Rust expired today retains validated historical rows',async()=>{const p=original();delete p.intraday_evidence;p.intraday_evidence_result={error:'cache_authority_expired',evidence:null};Object.assign(p,{current_bar_state:'missing_retryable',current_bar_ts:null,expected_bucket:null,day_final:false,coverage_status:'partial',window_status:'partial'});const dto=decodeTodayMinute(await decodeWire(p),'005930','J');assert.equal(todayIntradayPatch(dto).overlay.intraday?.points?.length,128);assert.deepEqual(dto.candles,p.candles)});

test('N17 expiry cannot bypass day, coverage, row or positive-current validation',async()=>{
 for(const kind of ['wrong_date','count','ohlcv','current','final','complete','unrelated','old_server']){
  const p=original();delete p.intraday_evidence;p.intraday_evidence_result={error:'cache_authority_expired',evidence:null};Object.assign(p,{current_bar_state:'missing_retryable',current_bar_ts:null,expected_bucket:null,day_final:false,coverage_status:'partial',window_status:'partial'});
  if(kind==='wrong_date')p.trading_date='2026-09-03';if(kind==='count')p.coverage.observed_count=0;if(kind==='ohlcv')p.candles[0].h=0;if(kind==='current')p.current_bar_state='present';if(kind==='final')p.day_final=true;if(kind==='complete')p.coverage_status='complete';if(kind==='unrelated')p.intraday_evidence_result.error='generation_changed';if(kind==='old_server')delete p.intraday_evidence_result;
  const wire=await decodeWire(p);assert.throws(()=>decodeTodayMinute(wire,'005930','J'),kind);
 }
});

test('N17 actual Rust-to-Go HTTP golden reaches frontend today adapter',async()=>{
 const {getTodayMinuteCandles}=await import('./market');const previous=globalThis.fetch;let calls=0;
 const raw=readFileSync(new URL('./fixtures/n17-rust-today-expired.json',import.meta.url),'utf8');
 globalThis.fetch=(async(input:RequestInfo|URL)=>{calls++;assert.match(String(input),/minute-candles\/005930\?/);return new Response(raw,{status:200,headers:{'content-type':'application/json'}})}) as typeof fetch;
 try{const dto=await getTodayMinuteCandles('005930','J');assert.equal(dto.current_bar_ts,null);assert.equal(dto.day_final,false);const patch=todayIntradayPatch(dto);assert.equal(patch.overlay.intraday?.points?.length,1);assert.equal(patch.overlay.intraday?.points?.[0].value,102);assert.equal(patch.overlay.intraday?.today?.coverage,'partial');assert.equal(calls,1);}finally{globalThis.fetch=previous;}
});
test('N17 detailed minute adapter keeps accepting live ticks after cache expiry or a generation change',async()=>{
 const {krDeskLiveAdapter}=await import('../../components/markets/shared/desk/live/kr');const {liveSampleGateForPolicy}=await import('../../components/markets/shared/desk/live/chart-bar');const previous=globalThis.fetch;
 try{for(const reason of ['cache_authority_expired','generation_changed']){
  const row={ts:1788480180,o:100,h:103,l:99,c:102,v:10,finality:'forming',capture_coverage:'complete',source:'fixture'};
  const p={source:'history-cache:KIS',venue:'krx',period:'3m',cache_health:'healthy',cache_verified:true,candles:[row],current_bar_state:'missing_retryable',current_bar_ts:null,expected_bucket:'',intraday_evidence_result:{error:reason,evidence:null}};
  globalThis.fetch=(async(input:RequestInfo|URL)=>{const url=new URL(String(input),'http://fixture');assert.equal(url.pathname,'/api/markets/realtime/minute-candles/005930');assert.equal(url.searchParams.get('market'),'J');assert.equal(url.searchParams.get('period'),'3m');return new Response(JSON.stringify(p),{status:200,headers:{'content-type':'application/json'}})}) as typeof fetch;
  const patch=await krDeskLiveAdapter.fetchCandles({code:'005930',session:'J',timeframe:'3m'});assert.equal(patch.overlay.candles?.[0].close,102);assert.equal(patch.overlay.candles?.[0].finality,'forming');assert.equal(patch.overlay.liveBarPolicy,'server_authority');assert.equal(liveSampleGateForPolicy(patch.overlay.liveBarPolicy!,'J','J'),'full');
 }}finally{globalThis.fetch=previous;}
});

test('today DTO rejects malformed numeric rows without coercion', () => {
 assert.doesNotThrow(()=>decodeTodayMinute(original(),'005930','J'));
 for(const [field,value] of [['o','priceOops'],['o',String(original().candles[0].o)+'oops'],['h',String(original().candles[0].h)+'oops'],['v',-1],['ts',String(original().candles[0].ts)],['ts',original().candles[0].ts+0.5]] as const){
  const p=original();p.candles[0][field]=value;
  assert.throws(()=>decodeTodayMinute(p,'005930','J'),`${field}=${value}`);
 }
});

test('N160a malformed outer syntax preserves the legacy parse failure',async()=>{
 const previous=globalThis.fetch;
 globalThis.fetch=(async()=>new Response('{"candles":[}',{status:200,headers:{'content-type':'application/json'}})) as typeof fetch;
 try{await assert.rejects(apiGetIntraday('/api/x'),SyntaxError);}finally{globalThis.fetch=previous;}
});
