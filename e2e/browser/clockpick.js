// Browser check for the clock picker (P6). Serve the app with TestServeForBrowser (see livelog.js), then:
//   node e2e/browser/clockpick.js /tmp/info.txt docs/screenshots/p6 [1440|390]
const { chromium } = require('playwright');
const fs = require('fs');
const fail = [];
const check = (ok, msg) => { if (!ok) { fail.push(msg); console.error('FAIL ' + msg); } };
(async () => {
  const [, , infoFile, outDir, wArg] = process.argv;
  const W = Number(wArg || 1440);
  const [base, , ...cookies] = fs.readFileSync(infoFile, 'utf8').trim().split('\n');
  fs.mkdirSync(outDir, { recursive: true });
  const browser = await chromium.launch();
  const ctx = await browser.newContext({ viewport: { width: W, height: W < 600 ? 844 : 900 } });
  await ctx.addCookies(cookies.filter(Boolean).map(c => { const [name, ...v] = c.split('='); return { name, value: v.join('='), url: base }; }));
  const page = await ctx.newPage();
  const errors = [];
  page.on('console', m => { if (m.type() === 'error') errors.push(m.text()); });
  page.on('pageerror', e => errors.push(String(e)));

  // 1. a time of day: Settings, nightly check
  await page.goto(base + '/settings');
  const pick = page.locator('.tpick').first();
  const btn = pick.locator('.tpbtn');
  check(await btn.count() === 1, 'the picker button is there');
  check(await pick.locator('input[hidden]').count() >= 1, 'the native input is hidden once the picker is on');
  await btn.click();
  const dlg = page.locator('.tppop');
  check(await dlg.isVisible(), 'the popover opens');
  check(await dlg.getAttribute('role') === 'dialog', 'it is a dialog');
  await page.locator('.tpcol').nth(0).locator('.tpitem', { hasText: /^07$/ }).click();
  await page.locator('.tpcol').nth(1).locator('.tpitem', { hasText: /^45$/ }).click();
  check((await page.locator('.tpread').textContent()).includes('07:45'), 'the big readout follows: ' + await page.locator('.tpread').textContent());
  await page.screenshot({ path: `${outDir}/time-popover-${W}.png` });
  // free typing of a minute that is not a five-minute step
  const typed = page.locator('.tptype input'); await typed.fill('07:47'); await typed.press('Tab');
  check((await page.locator('.tpread').textContent()).includes('07:47'), 'free typing works');
  // focus stays inside; Escape closes and gives focus back; Cancel changes nothing
  for (let i = 0; i < 40; i++) await page.keyboard.press('Tab');
  check(await page.evaluate(() => !!document.activeElement.closest('.tppop')), 'Tab never leaves the popover');
  await page.keyboard.press('Escape');
  check(await dlg.count() === 0, 'Escape closes it');
  check(await page.evaluate(() => document.activeElement.classList.contains('tpbtn')), 'focus returns to the button');
  const before = await pick.locator('input[type=time]').inputValue();
  check(before !== '07:47', 'closing without OK leaves the value alone (' + before + ')');
  await btn.click(); await page.locator('.tptype input').fill('07:47'); await page.locator('.tptype input').press('Tab');
  await page.locator('.tpacts button', { hasText: 'OK' }).click();
  check(await pick.locator('input[type=time]').inputValue() === '07:47', 'OK writes HH:MM into the form field');
  check((await btn.textContent()).includes('07:47'), 'the button shows the new time');
  // 12-hour display
  await page.evaluate(() => { document.documentElement.dataset.clock = '12'; });
  // 2. date and time: a system's maintenance window
  await page.goto(base + '/systems/1/updates');
  await page.check('[name=when][value=once]'); // the date shows only for this choice
  const p2 = page.locator('.tpick[data-kind=datetime]').first();
  await p2.locator('.tpbtn').click();
  const today = page.locator('.tpday.today');
  check(await today.count() === 1 && await today.isDisabled() === false, 'today is marked and can be chosen');
  const days = page.locator('.tpday');
  const first = await days.first().isDisabled();
  check(await page.locator('.tpday:disabled').count() === await page.evaluate(() => new Date().getDate() - 1), 'days before today are disabled (' + await page.locator('.tpday:disabled').count() + ')');
  await page.locator('.tpmonth button').last().click(); // next month
  await page.locator('.tpday:not(:disabled)', { hasText: /^15$/ }).click();
  await page.keyboard.press('ArrowRight');
  await page.screenshot({ path: `${outDir}/datetime-popover-${W}.png` });
  await page.locator('.tpacts button', { hasText: 'OK' }).click();
  const d = await p2.locator('input[type=date]').inputValue(), t = await p2.locator('input[type=time]').inputValue();
  check(/^\d{4}-\d\d-\d\d$/.test(d) && /^\d\d:\d\d$/.test(t), `date and time are posted as YYYY-MM-DD and HH:MM (${d} ${t})`);
  check(!errors.length, 'no console errors: ' + errors.join(' | '));
  for (const th of ['dark', 'light', 'dev']) {
    await page.evaluate(x => { document.documentElement.dataset.theme = x; }, th);
    await p2.locator('.tpbtn').click();
    await page.screenshot({ path: `${outDir}/picker-${th}-${W}.png` });
    await page.keyboard.press('Escape');
  }
  await browser.close();
  console.log(fail.length ? fail.length + ' checks failed' : 'all checks passed');
  process.exit(fail.length ? 1 : 0);
})();
