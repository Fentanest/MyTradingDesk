import { test, expect } from '../support/n13-offline';
import { mkdirSync, writeFileSync } from 'node:fs';
import path from 'node:path';
const output=process.env.N13_ARTIFACT_DIR!;
const before=process.env.LIVE3_BASELINE==='1';
test.use({serviceWorkers:'block',trace:'off',video:'off',launchOptions:{executablePath:'/home/better0101/.cache/ms-playwright/chromium_headless_shell-1243/chrome-headless-shell-linux64/chrome-headless-shell'}});
for(const theme of ['light','dark']) test(`LIVE3 daily request sharing ${theme}`,async({page,isMobile})=>{
 test.setTimeout(90000);
 await page.setViewportSize(isMobile?{width:390,height:844}:{width:1440,height:900});
 await page.addInitScript(t=>localStorage.setItem('ds-theme',t),theme);
 const requests:{url:string;at:number}[]=[];
 await page.route('**/api/markets/realtime/daily-candles/*',async route=>{
  const u=new URL(route.request().url());requests.push({url:u.pathname+u.search,at:Date.now()});
  await new Promise(resolve=>setTimeout(resolve,1000));
  const candles=Array.from({length:300},(_,i)=>({ts:Date.UTC(2025,0,1+i)/1000,date:new Date(Date.UTC(2025,0,1+i)).toISOString().slice(0,10).replaceAll('-',''),o:70000+i*10,h:71500+i*10,l:69000+i*10,c:71000+i*10,v:1000000,unsettled:false}));
  await route.fulfill({status:200,contentType:'application/json',body:JSON.stringify({source:'history-cache:KIS',venue:'unified',period:'D',candles,error:'',empty_reason:''})});
 });
 await page.goto(process.env.WEB_GATEWAY_URL+'/trading/markets',{waitUntil:'domcontentloaded'});
 if(isMobile) await page.locator('button[data-desk-symbol]').first().click();
 await expect(page.locator('[data-desk-chart-count="300"]')).toBeAttached();
 await page.waitForTimeout(2000);
 const daily=requests.filter(r=>r.url.includes('/005930?')&&r.url.includes('period=D')&&!r.url.includes('from='));
 expect(daily.length).toBe(before?2:1);
 await expect(page.locator('html')).toHaveAttribute('data-theme',theme);
 mkdirSync(output,{recursive:true});
 const name=`${before?'before':'after'}-${isMobile?'M':'D'}-${theme}`;
 await page.screenshot({path:path.join(output,name+'.png')});
 writeFileSync(path.join(output,name+'.json'),JSON.stringify({requests,body:await page.locator('body').innerText(),viewport:page.viewportSize()},null,2));
});
