import { test, expect } from '../support/n13-offline';
import { readFileSync, mkdirSync, writeFileSync } from 'node:fs';
import path from 'node:path';
const output = process.env.N13_ARTIFACT_DIR!;
const phase = process.env.WTS_CARRYOVER_PHASE ?? 'after';
const newsReplay = process.env.WTS_CARRYOVER_NEWS_REPLAY ? JSON.parse(readFileSync(process.env.WTS_CARRYOVER_NEWS_REPLAY,'utf8')) : null;
const posts = (source: string, host: string, count: number) => `## ${source} community for 005930\n` + Array.from({length:count},(_,i)=>`### ${source} 게시글 ${i+1}\n- Written at: 2026-11-05 11:25\n- Link: https://${host}/community/posts/${i+1}\n- Content excerpt: 수집된 게시글 내용`).join('\n\n');
const neighbours='\n\n## Naver stock discussion for 005930\n### 네이버 게시글\n- Link: https://stock.naver.com/post/1\n\n## ThinkPool stock discussion for 005930\n### 씽크풀 게시글\n- Link: https://m.thinkpool.com/post/1';
const recovered = {status:'ok', last_refresh_at:'2026-11-05T02:25:00Z', markdown:posts('Toss Securities','www.tossinvest.com',4)+neighbours, sources:[{source:'Toss 커뮤니티',status:'ok'}]};
const failed = {...recovered, markdown:'## Toss Securities community\nStatus: unavailable'+neighbours,sources:[{source:'Toss 커뮤니티',status:'empty'}]};
test.use({video:'off', trace:'off', launchOptions:{executablePath:process.env.PLAYWRIGHT_CHROMIUM_EXECUTABLE_PATH}});
test('community recovers on the next minute poll in both markets', async ({page}) => {
  test.setTimeout(120_000);
  mkdirSync(path.join(output,'shots'),{recursive:true});
  await page.addInitScript(() => localStorage.setItem('ds-theme','light'));
  await page.clock.install({time:new Date('2026-11-05T02:25:00Z')});
  await page.route('**/api/auth/status',r=>r.fulfill({json:{authenticated:true,mode:'prod'}}));
  const counts: Record<string,number> = {};
  const mutations: string[]=[];
  page.on('request',r=>{if(!['GET','HEAD'].includes(r.method()) && !(r.method()==='POST' && new URL(r.url()).pathname==='/api/markets/realtime/minute-candles/cancel'))mutations.push(r.method()+' '+new URL(r.url()).pathname);});
  await page.route('**/*',r=>{const req=r.request();if(req.method()==='POST' && new URL(req.url()).pathname==='/api/markets/realtime/minute-candles/cancel'){expect(req.postDataJSON().request_id).toMatch(/.+/);return r.fallback();}return ['GET','HEAD'].includes(req.method())?r.fallback():r.abort();});
  await page.route('**/api/context/**',r=>{
    const url = new URL(r.request().url());
    if(!url.pathname.endsWith('/community'))return r.fulfill({json:{status:'empty',markdown:'',meta:{}}});
    const us = url.pathname.includes('/us/'); const market=us?'us':'kr';
    counts[market]=(counts[market]??0)+1;
    const ok=counts[market]>1;
    return r.fulfill({json:us?{market:'us',ticker:'AAPL',status:'ok',last_refresh_at:'2026-11-05T02:25:00Z',sources:[{source:'Reddit',status:ok?'ok':'empty'}],community_entries:[{title:'Apple community post',excerpt:'StockTwits discussion',published_at:'2026-11-05T02:25:00Z'}],markdown:ok?'r/stocks — 1 recent posts mentioning AAPL (via RSS feed):\n  [2026-11-05] Apple discussion recovered\n    body excerpt: Collected after rate limit':'<Reddit unavailable for AAPL: feed request failed>'}:{...(ok?recovered:failed),market:'kr',ticker:decodeURIComponent(url.pathname.split('/').at(-2)!)}});
  });
  for(const market of ['kr','us']){
    await page.goto(`${process.env.WEB_GATEWAY_URL}/trading/markets${market==='us'?'/overseas-stock':''}`);
    await expect(page.getByTestId('market-desk')).toBeVisible();
    await page.getByRole('button',{name:'커뮤니티',exact:true}).click();
    await expect.poll(()=>counts[market]??0).toBeGreaterThan(0);
    await expect(page.locator('.ds-desk-community')).toBeVisible();
    await page.screenshot({path:path.join(output,'shots',`${phase}-${market}-initial.png`)});
    const initial=counts[market];
    await page.clock.fastForward(61_000);
    if(phase==='after'){
      await expect.poll(()=>counts[market]).toBeGreaterThan(initial);
      await expect(page.locator('.ds-desk-community')).toContainText(market==='us'?'Apple discussion recovered':recovered.markdown.split('### ')[1].split('\n')[0]);
    }else expect(counts[market]).toBe(initial);
    await page.screenshot({path:path.join(output,'shots',`${phase}-${market}-after-minute.png`)});
  }
  expect(mutations).toEqual([]);
  writeFileSync(path.join(output,`${phase}-browser-counts.json`),JSON.stringify({counts,mutations},null,2));
});

test('handover: NAVER news, small stock, symbol switching and chart right edge', async ({page}) => {
  test.setTimeout(120_000);
  await page.addInitScript(()=>localStorage.setItem('ds-theme','light'));
  await page.clock.setFixedTime(new Date('2026-11-05T02:25:00Z'));
  await page.route('**/*',r=>{const req=r.request();if(req.method()==='POST' && new URL(req.url()).pathname==='/api/markets/realtime/minute-candles/cancel'){expect(req.postDataJSON().request_id).toMatch(/.+/);return r.fallback();}return ['GET','HEAD'].includes(req.method())?r.fallback():r.abort();});
  await page.route('**/api/markets/watchlists/domestic',r=>r.fulfill({json:{status:'success',data:{market:'domestic',configured:true,entries:[{code:'035420',name:'NAVER',exchange:'kospi'},{code:'006880',name:'신송홀딩스',exchange:'kospi'}]}}}));
  await page.route('**/api/context/**',r=>{
    const u=new URL(r.request().url()); const code=decodeURIComponent(u.pathname.split('/').at(-2)!);
    const community=u.pathname.endsWith('/community');
    if(u.pathname.endsWith('/headlines') && newsReplay?.[code]) return r.fulfill({json:{...newsReplay[code],market:'kr',ticker:code}});
    return r.fulfill({json:{market:'kr',ticker:code,status:'ok',last_refresh_at:'2026-11-05T02:25:00Z',sources:community?recovered.sources:[],markdown:community?recovered.markdown.replaceAll('005930',code):'',meta:community?{}:{headline_entries:[{title:`${code} 네이버 뉴스`,source:'Naver 금융',link:'https://n.news.naver.com/article/001/1',published_at:'2026-11-05 11:25',excerpt:'종목별 기사'}]}}});
  });
  const first=Date.parse('2026-07-01T00:00:00Z')/1000;
  await page.route('**/api/markets/realtime/daily-candles/*',r=>{
    const code=new URL(r.request().url()).pathname.split('/').at(-1);
    return r.fulfill({json:{stock_code:code,period:'D',source:'fixture',venue:'unified',current_bar_state:'not_expected',current_bar_ts:null,expected_source_axis:'U',candles:Array.from({length:100},(_,i)=>({ts:first+i*86400,o:100+i,h:105+i,l:98+i,c:102+i,v:100,finality:'final'}))}});
  });
  await page.goto(`${process.env.WEB_GATEWAY_URL}/trading/markets`);
  for(const code of ['035420','006880','035420']){
    await page.locator(`button[data-desk-symbol="${code}"]`).click();
    await page.getByRole('button',{name:'종목 정보',exact:true}).click();
    const expectedTitle = newsReplay ? newsReplay[code].headline_entries?.[0]?.title : `${code} 네이버 뉴스`;
    if(expectedTitle) await expect(page.getByText(expectedTitle,{exact:true}).first()).toBeVisible();
    else await expect(page.getByText('등록된 뉴스가 없습니다.',{exact:true})).toBeVisible();
    await page.screenshot({path:path.join(output,'shots',`${phase}-news-${code}.png`)});
    await page.getByRole('button',{name:'커뮤니티',exact:true}).click();
    await expect(page.locator('.ds-desk-community')).toContainText('Toss Securities 게시글 1');
    await page.getByRole('button',{name:'차트',exact:true}).click();
    await expect(page.locator(`[data-desk-chart-code="${code}"]`)).toHaveAttribute('data-desk-chart-count','100');
  }
  const input=page.getByPlaceholder('봉수',{exact:true});
  await input.fill('30'); await input.press('Enter');
  const chart=page.locator('[data-desk-chart-code="035420"]');
  await page.mouse.move(20,20);
  const chartCanvas=page.locator('[data-desk-chart-canvas]');
  const initial=await chartCanvas.screenshot();
  const box=(await page.locator('[data-desk-chart-canvas]').boundingBox())!;
  await page.mouse.move(box.x+box.width*.8,box.y+box.height*.4); await page.mouse.down();
  await page.mouse.move(box.x+box.width*.2,box.y+box.height*.4,{steps:15}); await page.mouse.up();
  // Dragging beyond the newest bar cannot move the visible right edge past it.
  await page.mouse.move(20,20);
  await expect.poll(async()=>(await chartCanvas.screenshot()).equals(initial)).toBe(true);
  await page.screenshot({path:path.join(output,'shots',`${phase}-chart-right-edge.png`)});
  await page.route('**/api/markets/overseas/candles/*',r=>r.fulfill({json:{symbol:'AAPL',exchange:'NAS',period:'D',timezone:'America/New_York',session:'all',session_exact:true,current_bar_state:'not_expected',candles:Array.from({length:100},(_,i)=>({ts:first+i*86400,o:100+i,h:105+i,l:98+i,c:102+i,v:100,finality:'final'}))}}));
  await page.goto(`${process.env.WEB_GATEWAY_URL}/trading/markets/overseas-stock`);
  const usChart=page.locator('[data-desk-chart-code="AAPL"]');
  await expect(usChart).toHaveAttribute('data-desk-chart-count','100');
  const usInput=page.getByPlaceholder('봉수',{exact:true});await usInput.fill('30');await usInput.press('Enter');
  await page.mouse.move(20,20);
  const usRight=await page.locator('[data-desk-chart-canvas]').screenshot();
  const usBox=(await page.locator('[data-desk-chart-canvas]').boundingBox())!;
  await page.mouse.move(usBox.x+usBox.width*.8,usBox.y+usBox.height*.4);await page.mouse.down();
  await page.mouse.move(usBox.x+usBox.width*.2,usBox.y+usBox.height*.4,{steps:15});await page.mouse.up();
  await page.mouse.move(20,20);
  await expect.poll(async()=>(await page.locator('[data-desk-chart-canvas]').screenshot()).equals(usRight)).toBe(true);
  await page.screenshot({path:path.join(output,'shots',`${phase}-us-chart-right-edge.png`)});
});

test('settings renders legacy and current unverified responses in user wording',async({page})=>{
  await page.addInitScript(()=>localStorage.setItem('ds-theme','light'));
  await page.route('**/api/portfolio/pricing/settings*',r=>r.fulfill({json:{status:'success',data:{schema_version:1,accounts:[],accounts_status:'available',selected_account_ref:'',pricing_profile:null,runtime_policy:{},pricing_revision:'carryover',writes_locked:false,warnings:[],rows:[{row_id:'toss.us.stock',owner_array:'broker_pricing',component_id:'broker_commission',broker:'toss',market:'US',instrument_type:'STOCK',side:'both',editable:true,current:null,calculation_badge:phase==='before'?'미검증 · 계산 미사용':'수수료를 입력해 주세요',calculation_badge_code:'unverified',default:{currency:'USD',notional_rate:'0.001',calculation_unit:'order',calculation_order:[],rounding_mode:'floor',rounding_increment:'0.01',resolution_status:'unverified',resolver_eligible:false}}]}}}));
  await page.goto(`${process.env.WEB_GATEWAY_URL}/trading/settings`);
  await expect(page.getByTestId('pricing-settings-panel')).toBeVisible();
  await expect(page.getByText('수수료를 입력해 주세요',{exact:true})).toBeVisible();
  await expect(page.getByText('미검증 · 계산 미사용',{exact:true})).toHaveCount(0);
  await page.screenshot({path:path.join(output,'shots',`${phase}-settings.png`)});
});
