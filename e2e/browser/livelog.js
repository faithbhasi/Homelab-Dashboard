// Browser check for the live job log (P1). Needs the app served by TestServeForBrowser:
//   UPDMON_BROWSER_INFO=/tmp/info.txt UPDMON_BROWSER_SECS=40 go test ./internal/web -run ServeForBrowser &
//   node e2e/browser/livelog.js /tmp/info.txt docs/screenshots/p1
// Optional 3rd argument: the viewport width (default 1440; use 390 for a phone).
// It asserts that lines appear while the page never navigates, then screenshots the page.
const { chromium } = require('playwright');
const fs = require('fs');
(async () => {
  const [, , infoFile, outDir] = process.argv;
  const [base, id, ...cookies] = fs.readFileSync(infoFile, 'utf8').trim().split('\n');
  fs.mkdirSync(outDir, { recursive: true });
  const browser = await chromium.launch();
  let failed = false;
  const W = Number(process.argv[4] || 1440);
  for (const [w, h] of [[W, W < 600 ? 844 : 900]]) {
    const ctx = await browser.newContext({ viewport: { width: w, height: h } });
    await ctx.addCookies(cookies.filter(Boolean).map(c => { const [name, ...v] = c.split('='); return { name, value: v.join('='), url: base }; }));
    const page = await ctx.newPage();
    let navs = 0;
    page.on('framenavigated', () => navs++);
    const errors = [];
    page.on('console', m => { if (m.type() === 'error') errors.push(m.text()); });
    await page.goto(`${base}/jobs/${id}`);
    const count = () => page.locator('#joblog span').count();
    fs.writeFileSync(infoFile + '.go', '1'); // now the fake job starts printing
    await page.waitForTimeout(400);
    const a = await count();
    await page.waitForTimeout(1500);
    const b = await count();
    for (const th of ['dark', 'light', 'dev']) { // the three themes
      await page.evaluate(t => { document.documentElement.dataset.theme = t; }, th);
      await page.screenshot({ path: `${outDir}/job-live-${th}-${w}.png`, fullPage: true });
    }
    const scrollTop = await page.evaluate(() => document.getElementById('joblog').scrollTop);
    if (!(b > a)) { console.error(`${w}: no new lines appeared (${a} -> ${b})`); failed = true; }
    if (navs !== 1) { console.error(`${w}: the page navigated ${navs} times, want 1`); failed = true; }
    if (errors.length) { console.error(`${w}: console errors`, errors); failed = true; }
    // the job ends by itself: the pill flips without a reload
    await page.waitForFunction(() => document.getElementById('jobpill').textContent.trim() === 'done', null, { timeout: 20000 });
    if (navs !== 1) { console.error(`${w}: navigated while finishing`); failed = true; }
    await page.screenshot({ path: `${outDir}/job-done-dev-${w}.png`, fullPage: true });
    console.log(`${w}: lines ${a} -> ${b}, navigations ${navs}, scrollTop ${scrollTop}`);
    await ctx.close();
  }
  await browser.close();
  process.exit(failed ? 1 : 0);
})();
