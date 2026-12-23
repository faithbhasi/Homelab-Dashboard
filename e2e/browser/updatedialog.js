// Browser check for the update popup (P3). Serve with:
//   UPDMON_BROWSER_INFO=/tmp/ud.txt UPDMON_BROWSER_SECS=60 go test ./internal/web -run ServeUpdateDialogForBrowser &
//   node e2e/browser/updatedialog.js /tmp/ud.txt docs/screenshots/p3 [width]
const { chromium } = require('playwright');
const fs = require('fs');
(async () => {
  const [, , infoFile, outDir] = process.argv;
  const W = Number(process.argv[4] || 1440);
  const [base, id, ...cookies] = fs.readFileSync(infoFile, 'utf8').trim().split('\n');
  fs.mkdirSync(outDir, { recursive: true });
  const browser = await chromium.launch();
  const ctx = await browser.newContext({ viewport: { width: W, height: W < 600 ? 844 : 900 } });
  await ctx.addCookies(cookies.filter(Boolean).map(c => { const [name, ...v] = c.split('='); return { name, value: v.join('='), url: base }; }));
  const page = await ctx.newPage();
  let navs = 0, failed = false;
  page.on('framenavigated', f => { if (f === page.mainFrame()) navs++; });
  const errors = [];
  page.on('console', m => { if (m.type() === 'error') errors.push(m.text()); });
  const bad = m => { console.error(W + ': ' + m); failed = true; };
  await page.goto(`${base}/systems`);
  // a link into the dialog, as the badges render it
  await page.evaluate(i => { const a = document.createElement('a'); a.id = 'go'; a.href = '/updates/start?sel=' + i + ':c:web'; a.textContent = 'update'; document.querySelector('main').prepend(a); }, id);
  const before = navs;
  await page.click('#go');
  await page.waitForSelector('#updlayer .updlg');
  if (navs !== before) bad('opening the popup navigated');
  for (const th of ['dark', 'light', 'dev']) {
    await page.evaluate(t => { document.documentElement.dataset.theme = t; }, th);
    await page.screenshot({ path: `${outDir}/popup-now-${th}-${W}.png`, fullPage: true });
  }
  if (!(await page.locator('#updlayer .armpane').count())) bad('no arm pane');
  const dis = await page.evaluate(() => getComputedStyle(document.querySelector('.armpane')).opacity);
  if (Number(dis) >= 1) bad('arm pane is not greyed while Update now is chosen');
  await page.check('input[name=pane][value=at]');
  await page.screenshot({ path: `${outDir}/popup-arm-dark-${W}.png`, fullPage: true });
  await page.check('input[name=pane][value=now]');
  await page.fill('input[name^=ssh_user_]', 'faith');
  await page.fill('input[name^=ssh_password_]', 'pw');
  await page.click('button.donow');
  await page.waitForSelector('#updlayer pre.joblog, #updlayer .jobcard', { timeout: 10000 });
  await page.waitForSelector('#updlayer .pill.ok', { timeout: 20000 });
  await page.screenshot({ path: `${outDir}/popup-done-dark-${W}.png`, fullPage: true });
  if (!(await page.locator('#updlayer h4', { hasText: 'Commands' }).count())) bad('no Commands section');
  if (!(await page.locator('#updlayer summary', { hasText: 'Log' }).count())) bad('no Log section');
  if (navs !== before) bad(`the page navigated ${navs - before} times`);
  await page.keyboard.press('Escape');
  if (await page.locator('#updlayer').count()) bad('Escape did not close the popup');
  if (errors.length) bad('console errors ' + errors.join('|'));
  console.log(`${W}: popup ok, navigations ${navs - before}`);
  await browser.close();
  process.exit(failed ? 1 : 0);
})();
