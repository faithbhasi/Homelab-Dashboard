// The one Logo control and the logo tiles (L1). Serve with:
//   UPDMON_BROWSER_INFO=/tmp/ap.txt UPDMON_BROWSER_SECS=300 go test ./internal/web -run ServeAppsForBrowser &
//   node e2e/browser/logos2.js /tmp/ap.txt docs/screenshots/l1 [width]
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
  let failed = false;
  const bad = m => { console.error(W + ': ' + m); failed = true; };
  const errors = [];
  page.on('console', m => { if (m.type() === 'error') errors.push(m.text()); });
  await page.goto(base + '/apps');
  const rows = page.locator('#appsform ol.arrange li');
  const n = await page.locator('.ltbtn').count();
  if (n < 6) bad('expected a logo thumbnail in every app row, got ' + n);
  if (await page.locator('#pastezone, form[action="/logos"], h2:has-text("Logos")').count()) bad('the old paste box, upload form or Logos section is still there');
  // letters fallback
  const letters = await page.locator('.ltbtn .lt').allInnerTexts();
  for (const [name, want] of [['Plex', 'PX'], ['Home Assistant', 'HA'], ['Pi-hole', 'PE']]) if (!letters.includes(want)) bad(`no ${want} tile for ${name}: ${letters.join(',')}`);

  // a picture made in the page, as a file, as a paste and as a drop
  const mk = (color) => `(async () => { const c = document.createElement('canvas'); c.width = 400; c.height = 300; const x = c.getContext('2d'); x.fillStyle = '${color}'; x.fillRect(0, 0, 400, 300); x.fillStyle = '#fff'; x.fillRect(50, 50, 100, 100); const b = await new Promise(r => c.toBlob(r, 'image/png')); return new File([b], 'logo.png', { type: 'image/png' }); })()`;
  const first = rows.nth(0);
  await first.locator('.ltbtn').click();
  if (!(await first.locator('.logopanel').isVisible())) bad('the panel did not open');
  const selOf = r => r.locator('[data-lsel]');
  // choose a file
  const tmp = '/tmp/lh-logo-choose.png';
  const bytes = await page.evaluate(`(async () => { const f = await ${mk('#c33')}; return Array.from(new Uint8Array(await f.arrayBuffer())); })()`);
  fs.writeFileSync(tmp, Buffer.from(bytes));
  await first.locator('input[type=file]').setInputFiles(tmp);
  await page.waitForFunction(() => document.querySelector('[data-lsel]').value.startsWith('l:'), null, { timeout: 8000 }).catch(() => bad('choose a file did not set the logo'));
  if (!(await first.locator('.ltbtn img.ltimg').count())) bad('the preview did not show the chosen picture');
  // paste into the second row's zone
  const second = rows.nth(1);
  await page.keyboard.press('Escape');
  await second.locator('.ltbtn').click();
  await page.evaluate(`(async () => { const f = await ${mk('#36c')}; const dt = new DataTransfer(); dt.items.add(f); const row = document.querySelectorAll('#appsform ol.arrange li')[1]; const ev = new ClipboardEvent('paste', { clipboardData: dt, bubbles: true, cancelable: true }); row.querySelector('[data-lzone]').dispatchEvent(ev); })()`);
  await page.waitForFunction(() => document.querySelectorAll('[data-lsel]')[1].value.startsWith('l:'), null, { timeout: 8000 }).catch(() => bad('paste did not set the logo'));
  // a paste with no picture is ignored
  const third = rows.nth(2);
  await page.keyboard.press('Escape');
  await third.locator('.ltbtn').click();
  await page.evaluate(() => { const dt = new DataTransfer(); dt.setData('text/plain', 'https://example.com/x.png'); const ev = new ClipboardEvent('paste', { clipboardData: dt, bubbles: true, cancelable: true }); document.querySelectorAll('#appsform ol.arrange li')[2].querySelector('[data-lzone]').dispatchEvent(ev); });
  await page.waitForTimeout(300);
  if ((await selOf(third).inputValue()) !== '') bad('a text paste changed the logo');
  // drop
  await page.evaluate(`(async () => { const f = await ${mk('#3a3')}; const dt = new DataTransfer(); dt.items.add(f); const z = document.querySelectorAll('#appsform ol.arrange li')[2].querySelector('[data-lzone]'); z.dispatchEvent(new DragEvent('drop', { dataTransfer: dt, bubbles: true, cancelable: true })); })()`);
  await page.waitForFunction(() => document.querySelectorAll('[data-lsel]')[2].value.startsWith('l:'), null, { timeout: 8000 }).catch(() => bad('drop did not set the logo'));
  // a file that is not a picture is refused with a reason
  const fourth = rows.nth(3);
  await page.keyboard.press('Escape');
  await fourth.locator('.ltbtn').click();
  fs.writeFileSync('/tmp/lh-notpic.txt', 'hello');
  await fourth.locator('input[type=file]').setInputFiles({ name: 'x.txt', mimeType: 'text/plain', buffer: Buffer.from('hello') });
  await page.waitForTimeout(300);
  if (!/not a PNG/.test(await fourth.locator('[data-lnote]').innerText())) bad('a non-picture was not refused with a reason');
  await page.screenshot({ path: `${outDir}/apps-logo-panel-${W}.png`, fullPage: true });
  // save and look at the Overview
  await page.keyboard.press('Escape');
  await page.click('button[value=save]');
  await page.waitForURL(/\/apps/);
  const kept = await page.locator('.ltbtn img.ltimg').count();
  if (kept < 3) bad('saved pictures are not shown in the rows: ' + kept);
  await page.goto(base + '/');
  if ((await page.locator('.app img').count()) < 3) bad('the tiles on the Overview do not show the pictures');
  for (const th of ['light', 'dark', 'dev']) {
    await page.evaluate(t => { document.documentElement.dataset.theme = t; }, th);
    await page.screenshot({ path: `${outDir}/overview-tiles-${th}-${W}.png`, fullPage: true });
  }
  if (errors.length) bad('console errors ' + errors.join('|'));
  console.log(`${W}: logo control ok`);
  await browser.close();
  process.exit(failed ? 1 : 0);
})();
