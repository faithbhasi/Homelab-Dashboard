// Browser check for the Automation "+ New" flow (P4). Serve with:
//   UPDMON_BROWSER_INFO=/tmp/nf.txt UPDMON_BROWSER_SECS=60 go test ./internal/web -run ServeUpdateDialogForBrowser &
//   node e2e/browser/newflow.js /tmp/nf.txt docs/screenshots/p4 [width]
const { chromium } = require('playwright');
const fs = require('fs');
(async () => {
  const [, , infoFile, outDir] = process.argv;
  const W = Number(process.argv[4] || 1440);
  const [base, , ...cookies] = fs.readFileSync(infoFile, 'utf8').trim().split('\n');
  fs.mkdirSync(outDir, { recursive: true });
  const browser = await chromium.launch();
  const ctx = await browser.newContext({ viewport: { width: W, height: W < 600 ? 844 : 900 } });
  await ctx.addCookies(cookies.filter(Boolean).map(c => { const [name, ...v] = c.split('='); return { name, value: v.join('='), url: base }; }));
  const page = await ctx.newPage();
  const errors = []; page.on('console', m => { if (m.type() === 'error') errors.push(m.text()); });
  let failed = false; const bad = m => { console.error(W + ': ' + m); failed = true; };
  await page.goto(`${base}/automation`);
  await page.screenshot({ path: `${outDir}/automation-dark-${W}.png`, fullPage: true });
  await page.click('a:text("+ New")');
  await page.check('input[value=power]');
  await page.screenshot({ path: `${outDir}/new-what-dark-${W}.png`, fullPage: true });
  await page.click('button:text("Next: where")');
  await page.check('input[name=where]');
  await page.screenshot({ path: `${outDir}/new-where-dark-${W}.png`, fullPage: true });
  await page.click('button:text("Next: when")');
  await page.fill('input[name=name]:visible', 'Restart web');
  await page.screenshot({ path: `${outDir}/new-when-dark-${W}.png`, fullPage: true });
  await page.click('button:text("Next: review")');
  if (!(await page.locator('h4', { hasText: 'Commands' }).count())) bad('review lacks Commands');
  for (const th of ['dark', 'light', 'dev']) {
    await page.evaluate(t => { document.documentElement.dataset.theme = t; }, th);
    await page.screenshot({ path: `${outDir}/new-review-${th}-${W}.png`, fullPage: true });
  }
  await page.click('a:text("Next: confirm")'); await page.waitForURL(/step=confirm/);
  await page.waitForSelector('input[name=lh_code]', { timeout: 5000 }).catch(() => bad('confirm lacks the code field')); await page.waitForTimeout(400);
  await page.screenshot({ path: `${outDir}/new-confirm-dark-${W}.png`, fullPage: true });
  if (errors.length) bad('console errors ' + errors.join('|'));
  console.log(`${W}: new flow ok`);
  await browser.close(); process.exit(failed ? 1 : 0);
})();
