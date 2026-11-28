import "@/test-support/network-isolation";
import test from 'node:test';
import assert from 'node:assert/strict';
import { controlledMinuteRead } from './minute-control';
const flush=()=>new Promise<void>(r=>setImmediate(r));

test('controlled minute sends only its request id; abort cancels with the identical control; an abort before sending sends nothing',async()=>{
 const oldFetch=globalThis.fetch;let auth=0,cancels=0;let sent:Record<string,string>={};let cancelled:Record<string,unknown>={};
 globalThis.fetch=async(input,init)=>{
  if(String(input)==='/auth/status'){auth++;throw Error('the read must not wait for a status/anchor fetch');}
  if(String(input).endsWith('/minute-candles/cancel')){cancels++;cancelled=JSON.parse(String(init?.body));assert.equal(init?.signal,undefined);return Response.json({state:'cancelled',gate_closed:true,core_ack:true});}
  throw Error('unexpected request');
 };
 try {
  const parent=new AbortController();let readStarted!:()=>void;const entered=new Promise<void>(r=>{readStarted=r;});
  const request=controlledMinuteRead('/api/markets/realtime/minute-candles/005930?market=J&period=3m',{signal:parent.signal},performance.now(),async(url,options)=>{
   sent=Object.fromEntries(new URL(url,'http://fixture').searchParams);readStarted();
   return new Promise((_resolve,reject)=>options.signal?.addEventListener('abort',()=>reject(Error('aborted')),{once:true}));
  });
  await entered;parent.abort();await assert.rejects(request);await flush();assert.equal(cancels,1);assert.equal(auth,0);
  assert.deepEqual(Object.keys(cancelled),['request_id']);assert.equal(String(cancelled.request_id),sent.request_id);
  for(const key of ['anchor_id','started_at_ms','deadline_ms','elapsed_ms','rtt_ms'])assert.equal(sent[key],undefined);
  const stopped=new AbortController();stopped.abort();let lateReads=0;
  await assert.rejects(controlledMinuteRead('/api/markets/realtime/minute-candles/005930?market=J&period=3m',{signal:stopped.signal},performance.now(),async()=>{lateReads++;return {};}));
  await flush();assert.equal(lateReads,0);assert.equal(cancels,1);
 } finally {globalThis.fetch=oldFetch;}
});

test('first-page lifetime keeps one control/signal through the response gap; cancellation is sent once and unconfirmed ACK never retries', async () => {
 const { createMinuteAcquisition } = await import('./minute-control');
 const oldFetch=globalThis.fetch; let cancels=0; const bodies: unknown[]=[];
 globalThis.fetch=async (input,init)=>{
  if(String(input).endsWith('/minute-candles/cancel')){cancels++;bodies.push(JSON.parse(String(init?.body)));return Response.json({message:'취소 확인 필요'},{status:503});}
  throw Error('unexpected request');
 };
 try {
  for (const during of [false,true]) {
   const parent=new AbortController();let removes=0;
   const remove=parent.signal.removeEventListener.bind(parent.signal);
   parent.signal.removeEventListener=(type:string,listener:EventListenerOrEventListenerObject,options?:boolean|EventListenerOptions)=>{removes++;remove(type,listener,options);};
   const acquisition=createMinuteAcquisition(parent.signal,performance.now(),7);
   let first!:URL, signal!:AbortSignal;
   const response=await acquisition.read('/api/markets/realtime/minute-candles/005930?period=1m',{},async(url,options)=>{
    first=new URL(url,'http://fixture');signal=options!.signal!;
    return {chart_acquisition:{contract:'minute_first_page_v1',state:'partial',acquisition_id:'same',revision:1,
     continuation:'c'.repeat(64),request_generation:7,deadline_ms:20000,
     api_authority_before:6000,provider_calls_total:1,display_rows:[],complete:false,pagination_complete:false}};
   });
   assert.equal(response.chart_acquisition.state,'partial');assert.equal(removes,0);
   if(during){
    let entered!:()=>void;const started=new Promise<void>(r=>{entered=r;});
    const next=acquisition.read('/api/markets/realtime/minute-candles/005930?period=1m',{},async(url,options)=>{
     const second=new URL(url,'http://fixture');assert.equal(options!.signal,signal);
     for(const [k,v]of first.searchParams)assert.equal(second.searchParams.get(k),v);
     assert.equal(second.searchParams.get('continuation'),'c'.repeat(64));entered();return new Promise(()=>{});
    });
    await started;parent.abort();await assert.rejects(next);
   }else parent.abort();
   await flush();assert.equal(removes,1);assert.equal(signal.aborted,true);
   await assert.rejects(acquisition.read('/never',{},async()=>{assert.fail('no restart');}));
   acquisition.cancel();parent.abort();await flush();assert.equal(removes,1);
   assert.equal(String((bodies.at(-1) as Record<string,unknown>).request_id),first.searchParams.get('request_id'));
  }
  const completedParent=new AbortController();let completedRemoves=0;
  const completedRemove=completedParent.signal.removeEventListener.bind(completedParent.signal);
  completedParent.signal.removeEventListener=(type:string,listener:EventListenerOrEventListenerObject,options?:boolean|EventListenerOptions)=>{completedRemoves++;completedRemove(type,listener,options);};
  const completed=createMinuteAcquisition(completedParent.signal,performance.now(),8);
  await completed.read('/api/markets/realtime/minute-candles/005930?period=1m',{},async url=>({chart_acquisition:{
   contract:'minute_first_page_v1',state:'finished',acquisition_id:'finished',revision:1,continuation:null,
   request_generation:8,deadline_ms:20000,
   api_authority_before:6000,provider_calls_total:1,display_rows:[],complete:false,pagination_complete:false}}));
  assert.equal(completedRemoves,1);completed.cancel();completedParent.abort();assert.equal(completedRemoves,1);
  assert.equal(cancels,2);
 }finally{globalThis.fetch=oldFetch;}
});
