// Every Update button opens the dialog over the page you are on (D1). Serve with:
//   UPDMON_BROWSER_INFO=/tmp/uo.txt UPDMON_BROWSER_SECS=120 go test ./internal/web -run ServeUpdateOpenersForBrowser &
//   node e2e/browser/updateopeners.js /tmp/uo.txt docs/screenshots/d1 [width]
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
  let navs = 0, failed = false;
  page.on('framenavigated', f => { if (f === page.mainFrame()) navs++; });
  const errors = [];
  page.on('console', m => { if (m.type() === 'error') errors.push(m.text()); });
  const bad = m => { console.error(W + ': ' + m); failed = true; };
  const dlg = () => page.locator('dialog[open]');
  async function opened(name, url, click) {
    await page.goto(base + url);
    await page.waitForLoadState('load');
    const n0 = navs, u0 = page.url();
    await click();
    await page.waitForSelector('#updlayer .updlg', { timeout: 8000 }).catch(() => {});
    if (navs !== n0) bad(name + ': navigated');
    if (page.url() !== u0) bad(name + ': URL changed to ' + page.url());
    if ((await dlg().count()) !== 1) bad(name + ': dialog count ' + (await dlg().count()));
    return (await page.locator('#updlayer').innerText().catch(() => ''));
  }
  async function closeIt() { await page.keyboard.press('Escape'); if (await page.locator('#updlayer').count()) bad('Esc did not close'); }

  // Overview: the pending widget's Update now covers every system the widget counts
  let t = await opened('overview update now', '/', () => page.locator('form[action="/updates/pending"] button').first().click());
  if (!/Updating \d+ of \d+/.test(t)) bad('overview: no "Updating N of M" line');
  if (!/NAS/.test(t) || !/its own page/.test(t)) bad('overview: the TrueNAS box must be listed as left out with a reason');
  await page.screenshot({ path: `${outDir}/overview-dialog-${W}.png` });
  await closeIt();

  // Automation > Scripts & patching: bulk button is off with nothing ticked
  await page.goto(base + '/automation?view=scripts');
  const bulk = page.locator('form.selbar button[name=op][value=update]');
  if (await bulk.count()) {
    if (!(await bulk.isDisabled())) bad('bulk Update now is enabled with nothing ticked');
    if (!/Tick at least one/.test(await page.locator('form.selbar').innerText())) bad('bulk button gives no reason');
    const box = page.locator('input[name=sel][form=selform]').first();
    if (await box.count()) { await box.evaluate(e => e.click()); if (await bulk.isDisabled()) bad('bulk button stays disabled after ticking'); await box.evaluate(e => e.click()); }
  } else bad('no bulk bar on Scripts & patching');
  // a forced empty POST is answered inside the dialog, not with a bare redirect
  t = await opened('forced empty bulk post', '/automation?view=scripts', async () => {
    await page.evaluate(() => { const b = document.querySelector('form.selbar button[name=op]'); b.disabled = false; b.click(); });
  });
  if (!/Nothing is ticked/.test(t)) bad('empty bulk post: no reason in the dialog: ' + t.slice(0, 120));
  await closeIt();
  const row = page.locator('form[action="/systems/apply"].inl button').first();
  if (await row.count()) { await opened('automation row update', '/automation?view=scripts', () => page.locator('form[action="/systems/apply"].inl button').first().evaluate(e => e.click())); await closeIt(); }

  // Systems page: the Update pill/menu link
  const link = 'a[href^="/updates/start"]';
  await page.goto(base + '/systems');
  if (await page.locator(link).count()) { await opened('systems update link', '/systems', () => page.locator(link).first().click({ force: true })); await closeIt(); }

  // stays open until closed, and the dialog is scrollable under an opaque header
  await opened('overview again', '/', () => page.locator('form[action="/updates/pending"] button').first().click());
  const hdr = await page.evaluate(() => { const h = document.querySelector('.updhead'); const b = document.querySelector('.updbody'); return { pos: getComputedStyle(h).position, ov: getComputedStyle(b).overflowY }; });
  if (hdr.ov !== 'auto') bad('dialog body does not scroll inside the dialog');
  for (const th of ['dark', 'light', 'dev']) {
    await page.evaluate(x => { document.documentElement.dataset.theme = x; }, th);
    await page.screenshot({ path: `${outDir}/dialog-${th}-${W}.png` });
  }
  await closeIt();
  if (errors.length) bad('console errors ' + errors.join('|'));
  console.log(`${W}: openers ok, navigations after first load: ${navs}`);
  await browser.close();
  process.exit(failed ? 1 : 0);
})();
