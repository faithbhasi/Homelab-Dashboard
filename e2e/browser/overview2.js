// Browser check for the Overview tweaks: pictures without a tinted square, widgets never taller than their set size,
// Notifications in one widget and a Check for updates button. Serve with:
//   UPDMON_BROWSER_INFO=/tmp/ap.txt UPDMON_BROWSER_SECS=300 go test ./internal/web -run TestServeAppsForBrowser &
//   NODE_PATH=$(npm root -g) node e2e/browser/overview2.js /tmp/ap.txt docs/screenshots/overview-tweaks [width]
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
  if (await page.locator('.wg-pending').count()) bad('the Pending updates widget is still there');
  if (!(await page.locator('.wg-attention h2, .wg-attention h3').first().innerText()).match(/Notifications/i)) bad('the widget is not called Notifications');
  const btn = page.locator('.wg-check button');
  if (!(await btn.count()) || !/Check for updates/.test(await btn.first().innerText())) bad('no Check for updates button');
  // no tint behind a picture, tint kept behind letters
  const bg = await page.evaluate(() => {
    const pic = document.querySelector('.glyph.pic, .lt.pic'); const letters = document.querySelector('.agrid .glyph:not(.pic)');
    return [pic && getComputedStyle(pic).backgroundColor, letters && getComputedStyle(letters).backgroundColor];
  });
  if (!bg[0] || bg[0] !== 'rgba(0, 0, 0, 0)') bad('a picture still has a background: ' + bg[0]);
  if (bg[1] === 'rgba(0, 0, 0, 0)') bad('letter tiles lost their tint');
  // rows: widgets of one row share top and bottom, and each row reaches both edges of the board
  const rows = await page.evaluate(() => {
    const b = document.querySelector('.board'); const br = b.getBoundingClientRect();
    const items = [...b.children].filter(e => e.matches('.wg')).map(e => e.getBoundingClientRect());
    const byTop = {}; items.forEach(r => { const k = Math.round(r.top); (byTop[k] = byTop[k] || []).push(r); });
    return Object.values(byTop).filter(r => r.length > 1).map(r => ({
      n: r.length, heights: [...new Set(r.map(x => Math.round(x.height)))], left: Math.round(Math.min(...r.map(x => x.left)) - br.left), right: Math.round(br.right - Math.max(...r.map(x => x.right)))
    }));
  });
  for (const r of rows) {
    if (r.heights.length > 1) bad('widgets of one row have different heights ' + JSON.stringify(r));
    if (Math.abs(r.left) > 2 || Math.abs(r.right) > 2) bad('a row does not reach both edges ' + JSON.stringify(r));
  }
  if (W >= 1100 && !rows.length) bad('no row with several widgets to check');
  const inner = await page.evaluate(() => [...document.querySelectorAll('.board.fit .wg .attn')].filter(e => e.scrollHeight > e.clientHeight + 1).length);
  if (inner) bad('Notifications has an inner scrollbar');
  if ((await page.locator('.wg-attention').innerText()).match(/DENIED|https?:/)) bad('a raw registry error is still shown');
  // no widget is taller than the size set for it
  const over = await page.evaluate(() => [...document.querySelectorAll('.board.fit > .wg')].map(w => {
    const cs = getComputedStyle(w), rh = parseFloat(cs.getPropertyValue('--rh')) || 6;
    const board = w.parentElement, row = parseFloat(getComputedStyle(board).gridAutoRows), gap = parseFloat(getComputedStyle(board).rowGap);
    const max = rh * row + (rh - 1) * gap;
    return w.getBoundingClientRect().height > max + 1 ? w.className + ' ' + Math.round(w.getBoundingClientRect().height) + ' > ' + Math.round(max) : '';
  }).filter(Boolean));
  if (over.length) bad('widgets taller than their set size: ' + over.join('; '));
  if (await page.evaluate(() => document.documentElement.scrollWidth > innerWidth + 1)) bad('the Overview scrolls sideways');
  for (const th of ['light', 'dark', 'dev']) {
    await page.evaluate(t => { document.documentElement.dataset.theme = t; }, th);
    await page.screenshot({ path: `${outDir}/overview-${th}-${W}.png`, fullPage: true });
  }
  if (errors.length) bad('console errors ' + errors.join('|'));
  console.log(`${W}: overview tweaks ok`);
  await browser.close(); process.exit(failed ? 1 : 0);
})();
