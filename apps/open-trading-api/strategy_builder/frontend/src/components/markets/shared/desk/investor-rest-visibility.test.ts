import "@/test-support/network-isolation";
import test from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import ts from 'typescript';

test('W1-F1 hidden transition stops the actual card poll, cancels its reservation and fences late callbacks', async () => {
  const source=readFileSync(new URL('./DeskInvestorRest.tsx',import.meta.url),'utf8');
  const start=source.indexOf('  useEffect(() => {',source.indexOf('function InvestorRestCard'));
  const end=source.indexOf('  if (!enabled)',source.indexOf('  }, [surface, query, enabled]);',start));
  const effect=ts.transpile(source.slice(start,end),{target:ts.ScriptTarget.ES2022,module:ts.ModuleKind.None});
  let completeLate!:(value:unknown)=>void;
  let calls=0,states=0,cleanup!:()=>void,scheduled!:()=>Promise<void>,signal!:AbortSignal,cleared=false;
  const doc={visibilityState:'visible'};
  const create=new Function('useEffect','enabled','surface','query','setState','apiGet','withDeskRequestTimeout','AbortController','setTimeout','clearTimeout','document',effect);
  create((fn:()=>()=>void)=>{cleanup=fn();},true,'program-time','code=005930&exchange=J',()=>states++,async()=>{calls++;if(calls>1)return new Promise(resolve=>{completeLate=resolve;});return {status:'success',data:{available:true,columns:[],rows:[]}};},(s:AbortSignal,fn:(s:AbortSignal)=>Promise<unknown>)=>{signal=s;return fn(s);},AbortController,(fn:()=>Promise<void>,ms:number)=>{assert.equal(ms,60000);scheduled=fn;return 1;},()=>{cleared=true;},doc);
  await new Promise<void>(resolve=>setImmediate(resolve));
  assert.equal(calls,1);assert.ok(scheduled);
  const inFlight=scheduled();await new Promise<void>(resolve=>setImmediate(resolve));assert.equal(calls,2);
  doc.visibilityState='hidden';const before=states;cleanup();assert.equal(signal.aborted,true);assert.equal(cleared,true);
  completeLate({status:'success',data:{available:true,columns:[],rows:[]}});await inFlight;await scheduled();
  assert.equal(calls,2,'hidden must not create any additional request');assert.equal(states,before,'late response/callback cannot apply or reserve again');
  assert.match(source,/\[surface, query, enabled\]/);
  const parent=readFileSync(new URL('./DeskFlowPanel.tsx',import.meta.url),'utf8');
  assert.match(parent,/<DeskInvestorRest[^>]+active=\{status.phase !== "idle"\}/);
});
