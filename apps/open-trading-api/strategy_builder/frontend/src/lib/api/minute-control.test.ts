import test from 'node:test';
import assert from 'node:assert/strict';
import { controlledMinuteRead, minuteTimes } from './minute-control';
import { endWebSession } from './web-session';
const flush=()=>new Promise<void>(r=>setImmediate(r));

test('minute anchor reacquisition subtracts its full wait/RTT, including negative elapsed',()=>{
 const saved=globalThis.performance;
 Object.defineProperty(globalThis,'performance',{configurable:true,value:{timeOrigin:1,now:()=>108000}});
 try {
  const c=minuteTimes({anchor_id:'a',server_ms:106000,m0:105000,m1:107000,origin:1},100000);
  assert.equal(c.elapsed_ms,-5000);assert.equal(c.rtt_ms,2000);assert.equal(c.started_at_ms,99000);assert.equal(c.deadline_ms,119000);
 } finally {Object.defineProperty(globalThis,'performance',{configurable:true,value:saved});}
});
test('controlled minute uses the authenticated anchor and abort sends the identical control independently; late anchor cannot restart',async()=>{
 const oldFetch=globalThis.fetch;let auth=0,cancels=0;let sent:Record<string,string>={};let cancelled:Record<string,unknown>={};let resolveStatus!:(r:Response)=>void;
 const status=()=>Response.json({authenticated:true,configured:true,expires_at:new Date(Date.now()+60000).toISOString(),time_anchor:{anchor_id:'a'.repeat(32),server_ms:Date.now()}});
 globalThis.fetch=async(input,init)=>{
  if(String(input)==='/auth/status'){auth++;return auth===1 ? status() : new Promise(r=>{resolveStatus=r;});}
  if(String(input).endsWith('/minute-candles/cancel')){cancels++;cancelled=JSON.parse(String(init?.body));assert.equal(init?.signal,undefined);return Response.json({state:'cancelled',gate_closed:true,core_ack:true});}
  throw Error('unexpected request');
 };
 try {
  const parent=new AbortController();let readStarted!:()=>void;const entered=new Promise<void>(r=>{readStarted=r;});
  const request=controlledMinuteRead('/api/markets/realtime/minute-candles/005930?market=J&period=3m',{signal:parent.signal},performance.now(),async(url,options)=>{
   sent=Object.fromEntries(new URL(url,'http://fixture').searchParams);readStarted();
   return new Promise((_resolve,reject)=>options.signal?.addEventListener('abort',()=>reject(Error('aborted')),{once:true}));
  });
  await entered;parent.abort();await assert.rejects(request);await flush();assert.equal(cancels,1);assert.equal(auth,1);
  for(const key of ['request_id','anchor_id','started_at_ms','deadline_ms','elapsed_ms','rtt_ms'])assert.equal(String(cancelled[key]),sent[key]);
  endWebSession('logout');const stopped=new AbortController();let lateReads=0;
  const late=controlledMinuteRead('/api/markets/realtime/minute-candles/005930?market=J&period=3m',{signal:stopped.signal},performance.now(),async()=>{lateReads++;return {};});
  await flush();stopped.abort();await assert.rejects(late);resolveStatus(status());await flush();await flush();assert.equal(lateReads,0);assert.equal(cancels,1);
 } finally {globalThis.fetch=oldFetch;}
});
