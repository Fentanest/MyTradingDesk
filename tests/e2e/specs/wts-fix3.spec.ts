/** WTS-FIX3: existing offline transport, cold index page + retryable member list. */
import {test,expect} from '../support/n13-offline';
import {installIndicesFixture,krRow} from '../support/n13-u9-fixture';
import path from 'node:path';
const base=process.env.WEB_GATEWAY_URL!;
const out=process.env.N13_ARTIFACT_DIR!;
const prefix=process.env.WTS_FIX3_PATH_PREFIX ?? '/trading';
test.use({serviceWorkers:'block',video:'off',trace:'off',launchOptions:process.env.WTS_FIX3_CHROMIUM_PATH ? {executablePath:process.env.WTS_FIX3_CHROMIUM_PATH} : {}});
test('FIX3 index daily page stays bounded and dragging extends history',async({page})=>{
 await page.clock.setFixedTime(new Date('2026-11-04T03:00:00Z'));
 await installIndicesFixture(page);
 const requests:string[]=[];
 const last=Date.parse('2026-11-03T00:00:00Z')/1000;
 await page.route('**/api/domestic-stock/quote/inquire-daily-indexchartprice*',async r=>{
  const u=new URL(r.request().url());const end=u.searchParams.get('FID_INPUT_DATE_2')!;
  const until=Math.min(last,Date.parse(end.slice(0,4)+'-'+end.slice(4,6)+'-'+end.slice(6,8))/1000);
  const rows=Array.from({length:100},(_,i)=>({...krRow('0001','153000',new Date((until-i*86400)*1000).toISOString().slice(0,10).replaceAll('-','')),bstp_nmix_prpr:String(3200-i)}));
  await r.fulfill({json:{output2:rows,cache_verified:true,cache_health:'healthy',freshness:'fresh'}});
 });
 await page.route('**/api/overseas-stock/quote/index-series/*',async r=>{
  const u=new URL(r.request().url());requests.push(u.pathname+u.search);
  const to=u.searchParams.get('to');const until=to?Date.parse(to.slice(0,4)+'-'+to.slice(4,6)+'-'+to.slice(6,8))/1000:last;
  const candles=Array.from({length:100},(_,i)=>({ts:until-(99-i)*86400,open:51000+i,high:51004+i,low:50998+i,close:51002+i,volume:100}));
  await r.fulfill({json:{source:'ls-t3518',candles}});
 });
 await page.goto(base+prefix+'/markets/indices');
 await page.getByRole('button',{name:'일',exact:true}).click();
 const kr=page.locator('[data-series-key="major:kospi"]');await expect(kr).toHaveAttribute('data-series-point-count','100');
 await page.screenshot({path:path.join(out,'F3-3-domestic-daily.png')});
 await page.getByRole('button',{name:/^Dow Jones 다우/}).click();
 const series=page.locator('[data-series-key="major:dji"]');await expect(series).toHaveAttribute('data-series-point-count','100');
 expect(requests.some(x=>x.includes('timeframe=1d')&&x.includes('count=100'))).toBeTruthy();
 const chart=page.locator('.ds-indices-chart');const box=(await chart.boundingBox())!;
 await page.getByRole('button',{name:'전체',exact:true}).click();
 await page.mouse.move(box.x+100,box.y+100);await page.mouse.down();await page.mouse.move(box.x+650,box.y+100,{steps:12});await page.mouse.up();
 await expect.poll(async()=>Number(await series.getAttribute('data-series-point-count'))).toBeGreaterThan(100);
 expect(requests.some(x=>x.includes('from=')&&x.includes('to='))).toBeTruthy();
 await page.screenshot({path:path.join(out,'F3-3-dow-after-drag.png')});
});
test('FIX3 member list failure can be retried and chosen by name',async({page})=>{
 let calls=0,fail=true;
 await page.route('**/api/domestic-stock/quote/member-master',async r=>{calls++;await r.fulfill({status:fail?502:200,json:fail?{message:'목록 조회 실패'}:{data:{members:[{code:'00003',name:'한국증권',foreign:false}]}}});});
 await page.route('**/api/domestic-stock/quote/investor-rest/member-daily*',r=>{
  const member=new URL(r.request().url()).searchParams.get('member');
  return r.fulfill({json:{status:'success',data:{available:!!member,columns:[{key:'stck_bsop_date',label:'거래일'},{key:'total_shnu_qty',label:'총매수수량'},{key:'total_seln_qty',label:'총매도수량'},{key:'ntby_qty',label:'순매수수량'}],rows:member?[{stck_bsop_date:'20261104',total_shnu_qty:12,total_seln_qty:4,ntby_qty:8}]:[]}}});
 });
 await page.route('**/api/domestic-stock/quote/investor-flow/*',r=>r.fulfill({json:{status:'success',data:{history:[],member_snapshot:{basis_date:'20261104',foreign_net_qty:8,foreign_total_buy_qty:12,foreign_total_sell_qty:4,buyers:[{name:'한국증권',qty:12}],sellers:[{name:'검증증권',qty:4}]}}}}));
 await page.goto(base+prefix+'/markets');
 await page.getByRole('button',{name:'종목수급',exact:true}).click();
 await expect(page.getByRole('option',{name:'회원사 목록 조회 실패',exact:true})).toBeAttached();
 const beforeRetry=calls;fail=false;
 await page.getByRole('button',{name:'다시 시도',exact:true}).click();
 const select=page.getByRole('combobox',{name:'회원사',exact:true});await select.selectOption('00003');await expect(select).toHaveValue('00003');
 expect(calls).toBeGreaterThan(beforeRetry);
 await expect(page.getByRole('cell',{name:'2026-11-04',exact:true})).toBeVisible();
 await expect(page.getByText('2026-11-04 거래일 기준',{exact:true})).toBeVisible();
 await page.getByText('회원사 합산 현재치',{exact:true}).scrollIntoViewIfNeeded();
 await page.screenshot({path:path.join(out,'F3-2-member-totals-basis.png')});
 await select.scrollIntoViewIfNeeded();await page.screenshot({path:path.join(out,'F3-2-member-picker-retry.png')});
});
