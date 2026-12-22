// Browser check for the Systems table (P2 + P9). Serve with:
//   UPDMON_BROWSER_INFO=/tmp/sy.txt UPDMON_BROWSER_SECS=60 go test ./internal/web -run ServeSystemsForBrowser &
//   node e2e/browser/systems.js /tmp/sy.txt docs/screenshots/p2 [width]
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
  await page.goto(base + '/systems');
  const heads = (await page.locator('.syshead span').allInnerTexts()).map(t => t.toLowerCase());
  for (const h of ['Name', 'Type', 'Where', 'Status', 'CPU', 'RAM', 'Updates', 'Last checked', 'Last reboot']) if (!heads.includes(h.toLowerCase())) bad('missing column ' + h);
  const sections = await page.locator('section.cat h3').allInnerTexts();
  if (sections.length < 2) bad('expected category sections, got ' + sections);
  await page.locator('.rowmenu summary').first().click();
  if (!(await page.locator('.rowmenu[open] .menubox a').count())) bad('the row menu did not open');
  await page.screenshot({ path: `${outDir}/systems-menu-dark-${W}.png`, fullPage: true });
  await page.keyboard.press('Escape');
  for (const th of ['dark', 'light', 'dev']) {
    await page.evaluate(t => { document.documentElement.dataset.theme = t; }, th);
    await page.screenshot({ path: `${outDir}/systems-${th}-${W}.png`, fullPage: true });
  }
  await page.goto(base + '/');
  await page.screenshot({ path: `${outDir}/overview-dark-${W}.png`, fullPage: true });
  if (errors.length) bad('console errors ' + errors.join('|'));
  console.log(`${W}: systems ok, sections ${sections.join(',')}`);
  await browser.close(); process.exit(failed ? 1 : 0);
})();
