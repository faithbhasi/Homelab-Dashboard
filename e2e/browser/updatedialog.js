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
  page.on('console', m => { if (m.type() === 'error' && !/status of 502/.test(m.text())) errors.push(m.text()); }); // the 502s are sent on purpose below
  const bad = m => { console.error(W + ': ' + m); failed = true; };
  await page.goto(`${base}/systems`);
  // a link into the dialog, as the badges render it
  await page.evaluate(i => { const a = document.createElement('a'); a.id = 'go'; a.href = '/updates/start?sel=' + i + ':c:web&sel=' + i; a.textContent = 'update'; document.querySelector('main').prepend(a); }, id);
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
  // the container and its machine, one after the other, each followed to its end
  await page.waitForFunction(() => document.querySelectorAll('#updlayer .jobcard .pill.ok').length === 2, null, { timeout: 40000 });
  await page.screenshot({ path: `${outDir}/popup-done-dark-${W}.png`, fullPage: true });
  if (!(await page.locator('#updlayer h4', { hasText: 'Commands' }).count())) bad('no Commands section');
  if (!(await page.locator('#updlayer summary', { hasText: 'Log' }).count())) bad('no Log section');
  if (navs !== before) bad(`the page navigated ${navs - before} times`);
  await page.keyboard.press('Escape');
  if (await page.locator('#updlayer').count()) bad('Escape did not close the popup');
  // when it does not work, the popup says what Lighthouse said, not only a number
  for (const [body, want] of [['<main><p class="msg bad">Could not sign in to VM: login refused.</p></main>', 'login refused'], ['<h1>Bad gateway</h1>', '(502)']]) {
    await page.route('**/updates/start?*', r => r.fulfill({ status: 502, contentType: 'text/html', body }));
    await page.evaluate(i => { const a = document.createElement('a'); a.href = '/updates/start?sel=' + i + ':c:web'; document.querySelector('main').prepend(a); a.click(); a.remove(); }, id);
    await page.waitForSelector('#updlayer .msg');
    const said = await page.locator('#updlayer .msg').innerText();
    if (!said.includes(want)) bad(`a refused update says "${said}", not "${want}"`);
    await page.unroute('**/updates/start?*');
    await page.keyboard.press('Escape');
  }
  // a container that Lighthouse may not update: one press in the popup allows it and puts it in the update
  await page.goto(`${base}/systems`);
  await page.evaluate(async i => {
    const csrf = document.querySelector('input[name=csrf]').value;
    await fetch('/systems/' + i + '/policy', { method: 'POST', body: new URLSearchParams({ csrf, item: 'c:web', policy: 'never', confirm: '1' }) });
    const a = document.createElement('a'); a.id = 'go'; a.href = '/updates/start?sel=' + i + ':c:web'; a.textContent = 'update'; document.querySelector('main').prepend(a);
  }, id);
  await page.click('#go');
  await page.click('#updlayer button:text-is("Allow Lighthouse to update it")');
  await page.waitForSelector('#updlayer .updrow', { timeout: 5000 }).catch(() => bad('Allow Lighthouse to update it did not put the container in the update'));
  await page.screenshot({ path: `${outDir}/allowed-${W}.png` });
  await page.keyboard.press('Escape');
  // Update all: eight logs on one page, all followed live, and the server still answers meanwhile
  await page.goto(`${base}/updates/eight?page=1`);
  if (await page.locator('.jobcard .pill', { hasText: 'waiting' }).count() !== 8) bad('the updates do not say that they wait');
  await page.screenshot({ path: `${outDir}/all-waiting-${W}.png`, fullPage: true });
  const quick = await page.evaluate(() => Promise.race([fetch('/systems').then(r => r.ok), new Promise(r => setTimeout(() => r(false), 3000))]));
  if (!quick) bad('the logs use up every connection');
  fs.writeFileSync(infoFile + '.go', '1');
  await page.waitForFunction(() => /Pulling/.test(document.querySelectorAll('.jobcard')[2].textContent), null, { timeout: 8000 }).catch(() => bad('no live lines of the third update'));
  await page.screenshot({ path: `${outDir}/all-running-${W}.png`, fullPage: true });
  await page.waitForFunction(() => document.querySelectorAll('.jobcard .pill.ok').length === 8, null, { timeout: 15000 }).catch(() => bad('not every update shows its end'));
  if (errors.length) bad('console errors ' + errors.join('|'));
  console.log(`${W}: popup ok, navigations ${navs - before}`);
  await browser.close();
  process.exit(failed ? 1 : 0);
})();
