import "@/test-support/network-isolation";
import test, { type TestContext } from 'node:test';
import assert from 'node:assert/strict';
import { controlledMinuteRead, createMinuteAcquisition } from './minute-control';
import type { MinuteAcquisition } from './chart-observation';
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

const minuteURL = '/api/markets/realtime/minute-candles/005930?market=J&period=1m';
const token = (revision: number) => revision.toString(16).padStart(64, 'a');
function page(revision: number, override: Partial<MinuteAcquisition> = {}) {
  return {chart_acquisition: {
    contract: 'minute_first_page_v1', state: 'partial', acquisition_id: 'paged', revision,
    continuation: token(revision), request_generation: 7, deadline_ms: 100_000 + revision * 3_200,
    api_authority_before: 6_000, provider_calls_total: revision, display_rows: [], complete: false,
    pagination_complete: false, ...override,
  } satisfies MinuteAcquisition};
}

function fakeClock(t: TestContext) {
  let elapsed = 0;
  t.mock.method(performance, 'now', () => elapsed);
  t.mock.timers.enable({apis: ['setTimeout']});
  return (ms: number) => { elapsed += ms; t.mock.timers.tick(ms); };
}

function cancelRequests(t: TestContext) {
  const bodies: {request_id: string}[] = [];
  t.mock.method(globalThis, 'fetch', async (input: RequestInfo | URL, init?: RequestInit) => {
    assert.ok(String(input).endsWith('/minute-candles/cancel'));
    assert.equal(init?.method, 'POST');
    bodies.push(JSON.parse(String(init?.body)));
    return Response.json({state: 'cancelled', gate_closed: true, core_ack: true});
  });
  return bodies;
}

test('eight minute responses finish after 25.6 seconds with increasing page deadlines', async t => {
  const tick = fakeClock(t);
  const cancels = cancelRequests(t);
  const parent = new AbortController();
  const removes = t.mock.method(parent.signal, 'removeEventListener');
  const acquisition = createMinuteAcquisition(parent.signal, performance.now(), 7);
  let requestID: string | null = null;
  for (let revision = 1; revision <= 8; revision++) {
    const expected = page(revision, revision === 8 ? {state: 'finished', continuation: null} : {});
    const result = acquisition.read(minuteURL, undefined, url => {
      const q = new URL(url, 'http://fixture').searchParams;
      assert.ok(q.get('request_id'));
      requestID ??= q.get('request_id');
      assert.equal(q.get('request_id'), requestID);
      assert.equal(q.get('acquisition'), 'first_page_v1');
      assert.equal(q.get('request_generation'), '7');
      assert.equal(q.get('continuation'), revision === 1 ? null : token(revision - 1));
      assert.equal(q.get('market'), 'J');
      assert.equal(q.get('period'), '1m');
      return new Promise(resolve => setTimeout(() => resolve(expected), 3_200));
    });
    tick(3_200);
    assert.deepEqual(await result, expected);
    assert.equal(removes.mock.callCount(), revision === 8 ? 1 : 0);
  }
  assert.equal(performance.now(), 25_600);
  tick(20_000);
  parent.abort(); acquisition.cancel();
  assert.equal(removes.mock.callCount(), 1);
  assert.deepEqual(cancels, []);
});

test('invalid minute envelopes cancel once using the logical request id', async t => {
  const cancels = cancelRequests(t);
  const cases: [string, (MinuteAcquisition | undefined)[]][] = [
    ['same token', [page(2, {continuation: token(1)}).chart_acquisition]],
    ['older token', [page(2).chart_acquisition, page(3, {continuation: token(1)}).chart_acquisition]],
    ['short token', [page(2, {continuation: 'short'}).chart_acquisition]],
    ['whitespace in token', [page(2, {continuation: 'a'.repeat(63) + '\n'}).chart_acquisition]],
    ['acquisition ID', [page(2, {acquisition_id: 'other'}).chart_acquisition]],
    ['generation', [page(2, {request_generation: 8}).chart_acquisition]],
    ['B0', [page(2, {api_authority_before: 6_060}).chart_acquisition]],
    ['deadline regression', [page(2, {deadline_ms: 103_199}).chart_acquisition]],
    ['revision replay', [page(2, {revision: 1}).chart_acquisition]],
    ['missing continuation envelope', [undefined]],
  ];
  for (const [name, pages] of cases) {
    const count = cancels.length;
    const parent = new AbortController();
    const acquisition = createMinuteAcquisition(parent.signal, performance.now(), 7);
    let requestID: string | null = null;
    await acquisition.read(minuteURL, undefined, async url => {
      requestID = new URL(url, 'http://fixture').searchParams.get('request_id');
      return page(1);
    });
    for (const next of pages.slice(0, -1)) {
      await acquisition.read(minuteURL, undefined, async () => ({chart_acquisition: next}));
    }
    await assert.rejects(acquisition.read(minuteURL, undefined, async () => ({chart_acquisition: pages.at(-1)})), /분봉 응답 확인 실패/, name);
    parent.abort(); acquisition.cancel();
    assert.deepEqual(cancels.slice(count), [{request_id: requestID}], name);
  }
});

test('the first page uses the remaining intent budget and an in-flight duplicate leaves it running', async t => {
  const tick = fakeClock(t);
  const cancels = cancelRequests(t);
  const parent = new AbortController();
  const acquisition = createMinuteAcquisition(parent.signal, performance.now(), 7);
  tick(19_000);
  let signal: AbortSignal | undefined;
  const read = acquisition.read(minuteURL, undefined, (_url, options) => {
    signal = options?.signal;
    return new Promise(() => {});
  });
  await assert.rejects(acquisition.read(minuteURL, undefined, async () => assert.fail('duplicate dispatched')), /진행 중/);
  tick(999);
  assert.equal(signal?.aborted, false);
  const expired = assert.rejects(read, {name: 'AbortError'});
  tick(1);
  await expired;
  assert.equal(signal?.aborted, true);
  assert.equal(cancels.length, 1);
  for (const mq of [0, Number.NaN]) {
    const parent = new AbortController();
    const removes = t.mock.method(parent.signal, 'removeEventListener');
    const expiredBeforeSend = createMinuteAcquisition(parent.signal, mq, 7);
    assert.equal(removes.mock.callCount(), 1);
    await assert.rejects(expiredBeforeSend.read(minuteURL, undefined, async () => assert.fail('expired first page dispatched')));
    assert.equal(cancels.length, 1);
  }
});

test('a partial response gives an idle budget and the next request has its own 20 second cap', async t => {
  const tick = fakeClock(t);
  const cancels = cancelRequests(t);
  for (const resume of [false, true]) {
    const count = cancels.length;
    const parent = new AbortController();
    const removes = t.mock.method(parent.signal, 'removeEventListener');
    const acquisition = createMinuteAcquisition(parent.signal, performance.now(), 7);
    let signal: AbortSignal | undefined;
    let requestID: string | null = null;
    tick(3_200);
    await acquisition.read(minuteURL, undefined, async (url, options) => {
      signal = options?.signal;
      requestID = new URL(url, 'http://fixture').searchParams.get('request_id');
      return page(1, {deadline_ms: Date.now() + 60_000});
    });
    tick(19_999);
    assert.equal(signal?.aborted, false);
    assert.equal(removes.mock.callCount(), 0);
    if (resume) {
      const read = acquisition.read(minuteURL, undefined, () => new Promise(() => {}));
      tick(19_999);
      assert.equal(signal?.aborted, false);
      const expired = assert.rejects(read, {name: 'AbortError'});
      tick(1);
      await expired;
    } else {
      tick(1);
      await assert.rejects(acquisition.read(minuteURL, undefined, async () => assert.fail('idle acquisition resumed')));
    }
    assert.equal(signal?.aborted, true);
    parent.abort(); acquisition.cancel();
    assert.equal(removes.mock.callCount(), 1);
    assert.deepEqual(cancels.slice(count), [{request_id: requestID}]);
  }
});
