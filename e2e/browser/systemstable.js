// Browser check for the Systems table at the bottom of the Overview, its columns, trends and row menu (T1). Serve with:
//   UPDMON_BROWSER_INFO=/tmp/sy.txt UPDMON_BROWSER_SECS=300 go test ./internal/web -run ServeSystemsForBrowser &
//   NODE_PATH=$(npm root -g) node e2e/browser/systemstable.js /tmp/sy.txt docs/screenshots/t1 [width]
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
  await page.goto(base + '/');
  const list = page.locator('.syslist');
  if (!(await list.count())) bad('the Overview has no systems table');
  // it is the last thing on the page
  const after = await page.evaluate(() => {
    const l = document.querySelector('.syslist'); const w = l.closest('.card, section, .wg') || l;
    const r = w.getBoundingClientRect();
    return [...document.querySelectorAll('.board > *')].filter(e => e !== w && !w.contains(e) && e.getBoundingClientRect().top > r.bottom - 2).length;
  });
  if (after) bad('something sits below the systems table (' + after + ' blocks)');
  if (await page.evaluate(() => document.documentElement.scrollWidth > innerWidth + 1)) bad('the Overview scrolls sideways');
  const heads = (await page.locator('.syshead span').allInnerTexts()).map(t => t.toLowerCase());
  const want = W >= 1100 ? ['Name', 'CPU', 'RAM', 'Disk', 'Updates', 'Last updated', 'Last checked'] : ['Name', 'Updates'];
  for (const h of want) if (!heads.includes(h.toLowerCase()) && !(await page.locator('.syshead span', { hasText: h }).isVisible().catch(() => false))) bad('missing column ' + h + ' in ' + heads);
  if (W >= 640 && !(await page.locator('.sysln .c-num svg.spark').count())) bad('no CPU trend graph in the rows');
  if (await page.locator('.syslist .rowmenu').count()) bad('the Overview list must be read-only: it has a row menu');
  if (W >= 1100) for (const h of ['Name', 'Type', 'Where', 'Status', 'CPU', 'RAM', 'Updates', 'Last updated', 'Uptime']) if (!heads.includes(h.toLowerCase())) bad('Overview list lacks the column ' + h + ' in ' + heads);
  await page.screenshot({ path: `${outDir}/overview-list-${W}.png`, fullPage: true });

  // Systems page: the same columns, a row menu, and a popup with the details of a container
  await page.goto(base + '/systems');
  const sheads = (await page.locator('.syshead span').allInnerTexts()).map(t => t.toLowerCase());
  if (W >= 1100) for (const h of ['Name', 'Type', 'Where', 'Status', 'CPU', 'RAM', 'Updates', 'Last updated', 'Uptime']) if (!sheads.includes(h.toLowerCase())) bad('Systems lacks the column ' + h + ' in ' + sheads);
  await page.locator('.syslist .sysln.container .rowmenu summary').first().click();
  const items = (await page.locator('.rowmenu[open] .menubox a').allInnerTexts()).join('|');
  if (!/Restart/.test(items) || !/Stop/.test(items)) bad('the container menu lacks Restart or Stop: ' + items);
  await page.screenshot({ path: `${outDir}/systems-menu-${W}.png` });
  await page.keyboard.press('Escape');
  await page.locator('.syslist .sysrow.container .nmt').first().click();
  const dlg = page.locator('dialog.sysdlg[open]');
  if (!(await dlg.count())) bad('clicking a container did not open a popup');
  else {
    if (!(await dlg.locator('header h3').first().innerText()).trim()) bad('the popup has no title');
    if (!(await dlg.locator('.sysx').count())) bad('the popup shows no details');
    if (page.url().indexOf('/systems') < 0 || /\/systems\/\d/.test(page.url())) bad('the popup changed the page');
    await page.screenshot({ path: `${outDir}/systems-popup-${W}.png` });
    await page.keyboard.press('Escape');
    if (await page.locator('dialog.sysdlg[open]').count()) bad('Escape did not close the popup');
  }
  await page.goto(base + '/systems');
  await page.locator('.syslist .sysln.container .rowmenu summary').first().click();
  await page.locator('.rowmenu[open] .menubox a', { hasText: 'Restart' }).first().click();
  await page.waitForURL(/\/restart/);
  if (!(await page.locator('input[name=lh_password]').count()) || !(await page.locator('input[name=lh_code]').count())) bad('Restart does not ask for the password and a code');
  await page.screenshot({ path: `${outDir}/restart-page-${W}.png` });
  for (const th of ['light', 'dark', 'dev']) {
    await page.goto(base + '/');
    await page.evaluate(t => { document.documentElement.dataset.theme = t; }, th);
    await page.locator('.syslist').first().scrollIntoViewIfNeeded();
    await page.screenshot({ path: `${outDir}/overview-table-${th}-${W}.png`, fullPage: true });
  }
  if (errors.length) bad('console errors ' + errors.join('|'));
  console.log(`${W}: systems table ok`);
  await browser.close(); process.exit(failed ? 1 : 0);
})();
