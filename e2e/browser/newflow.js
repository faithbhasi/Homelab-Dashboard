// Browser check for Automation: the four tabs and the New popup (Where, When, Login, Review, Confirm).
//   e2e/browser/run.sh <folder> newflow
const { chromium } = require('playwright');
const fs = require('fs');
(async () => {
  const [, , infoFile, outDir] = process.argv;
  const W = Number(process.argv[4] || 1440), H = W < 600 ? 844 : 900;
  const [base, id, ...cookies] = fs.readFileSync(infoFile, 'utf8').trim().split('\n');
  fs.mkdirSync(outDir, { recursive: true });
  const browser = await chromium.launch();
  const ctx = await browser.newContext({ viewport: { width: W, height: H }, deviceScaleFactor: Number(process.env.SCALE || 1) });
  await ctx.addCookies(cookies.filter(Boolean).map(c => { const [name, ...v] = c.split('='); return { name, value: v.join('='), url: base }; }));
  const page = await ctx.newPage(); page.setDefaultTimeout(8000);
  const errors = []; page.on('console', m => { if (m.type() === 'error') errors.push(m.text()); }); page.on('pageerror', e => errors.push(String(e)));
  let failed = false;
  const ok = (c, m) => { if (c) console.log('ok ' + m); else { console.error(W + ': FAILED ' + m); failed = true; } };
  const shot = n => page.screenshot({ path: `${outDir}/${n}-${W}.png` });
  const step = () => page.textContent('.nfsteps [aria-current]');
  const next = async want => { await page.click('.nfnav button:not([type=button])'); await page.waitForFunction(w => (document.querySelector('.nfsteps [aria-current]') || {}).textContent === w, want); };
  const open = async what => { await page.click('#pageact [popovertarget=newauto]'); await page.click('#newauto a[href$="what=' + what + '"]'); await page.waitForSelector('dialog[open] form.nf[data-ready]'); };
  const wide = () => page.evaluate(() => document.documentElement.scrollWidth <= innerWidth);

  await page.goto(`${base}/automation`);
  for (const [name, view] of [['Armed & schedules', 'schedules'], ['Jobs', 'jobs'], ['Scripts', 'scripts'], ['Updates', '']]) {
    await page.click(`nav[aria-label="Automation views"] a:text-is("${name}")`);
    await page.waitForSelector(`nav[aria-label="Automation views"] a[aria-current]:text-is("${name}")`);
    ok(await wide(), name + ' does not scroll sideways'); await shot('tab-' + (view || 'updates'));
  }
  const addr = page.url();

  // an update on a monthly schedule, with the calendar
  await open('update'); await shot('where');
  await page.click('.nfnav button:text-is("Next")');
  ok(/Tick what/.test(await page.textContent('.nferr')), 'nothing picked is said in the step');
  await page.click('.nfpick:has-text("web")'); await next('When');
  await page.click('label:has-text("Monthly")'); await page.click('button[aria-label="Next month"]'); // there the 28th is never in the past
  await page.click('.tpday:text-is("28")');
  await page.waitForFunction(() => /day 28 of every month/.test(document.querySelector('.nfsum').textContent) && /Next runs/.test(document.querySelector('.nfsum').textContent));
  await page.click('button[aria-label="Hour up"]');
  await page.waitForFunction(() => /04:00/.test(document.querySelector('.nfsum').textContent));
  await shot('when');
  await page.focus('.tpday[data-d]:not([disabled])'); await page.keyboard.press('ArrowDown');
  ok(await page.evaluate(() => document.activeElement.classList.contains('tpday')), 'the arrow keys walk the calendar');
  await page.click('.tpday:text-is("28")');
  await next('Login'); await page.fill('input[name^=ssh_password]', 'made-up'); await shot('login');
  await page.click('.nfnav button:text-is("Back")'); ok(await step() === 'When', 'Back goes one step back');
  ok(await page.inputValue('input[name=month_day]', { }) === '28', 'Back keeps the timing');
  await next('Login'); ok(await page.inputValue('input[name^=ssh_password]') === 'made-up', 'Back keeps what was typed');
  await page.fill('input[name^=ssh_password]', ''); await page.click('.nfnav button:not([type=button])');
  ok(/password/.test(await page.textContent('.nferr')), 'an empty password is said in the step');
  await page.fill('input[name^=ssh_password]', 'made-up');
  await next('Review'); ok(/28/.test(await page.textContent('.nfsentence')), 'the review is one sentence'); await shot('review');
  ok(page.url() === addr, 'the address does not change');
  await page.click('.nfnav button:not([type=button])'); await page.waitForSelector('dialog[open]', { state: 'detached' }).catch(() => page.waitForFunction(() => !document.querySelector('dialog[open]')));
  ok(page.url() === addr, 'closing keeps the address');
  await page.click('nav[aria-label="Automation views"] a:text-is("Armed & schedules")'); await page.waitForSelector('.autolist :text("day 28 of every month")'); await shot('scheduled');

  // now: the live log in the same popup, and the saved login is used
  await page.click('nav[aria-label="Automation views"] a:text-is("Updates")'); await page.waitForSelector('.uptbl');
  await open('power'); await page.click('.nfpick:has-text("web")'); await next('When'); await next('Review'); await shot('power-review');
  await page.click('.nfnav button:not([type=button])'); await page.waitForSelector('dialog[open] [data-batch]').catch(async e => { await shot('stuck'); console.error(page.url(), await page.evaluate(() => (document.querySelector('dialog[open]')||{}).innerHTML)); throw e; });
  ok(/\/automation/.test(page.url()), 'the log opens in the popup'); await page.waitForTimeout(600); await shot('log');
  await page.keyboard.press('Escape'); await page.waitForFunction(() => !document.querySelector('dialog[open]'));

  await page.click('nav[aria-label="Automation views"] a:text-is("Scripts")'); await page.waitForSelector('.scripttbl');
  await page.click('.scripttbl a:text-is("Edit")'); await page.waitForSelector('dialog[open] textarea[name=body]'); await shot('script'); await page.keyboard.press('Escape');
  await page.waitForFunction(() => !document.querySelector('dialog[open]'));
  await page.click('.scripttbl a:text-is("Run")'); await page.waitForSelector('dialog[open] form.nf[data-ready]'); await shot('script-where');
  ok(!errors.length, 'no console errors ' + errors.join(' | '));
  await browser.close(); process.exit(failed ? 1 : 0);
})().catch(e => { console.error(e); process.exit(1); });
