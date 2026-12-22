// Rearranging the app tiles while customising the Overview, by mouse and by keyboard (L1). Serve with:
//   UPDMON_BROWSER_INFO=/tmp/ap.txt UPDMON_BROWSER_SECS=300 go test ./internal/web -run ServeAppsForBrowser &
//   node e2e/browser/rearrange.js /tmp/ap.txt docs/screenshots/l1 [width]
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
  const order = () => page.evaluate(() => [...document.querySelectorAll('.agroup')].map(g => (g.getAttribute('data-gname') || '') + ':' + [...g.querySelectorAll('.app[data-id] b')].map(b => b.textContent).join(',')).join(' | '));
  async function fresh() { await page.goto(base + '/?edit=1'); await page.waitForSelector('.agroups[data-rearrange]'); }
  await fresh();
  const start = await order();
  console.log(W + ' start:', start);
  if (!/Media:Plex,Jellyfin,Nextcloud/.test(start)) bad('unexpected start order: ' + start);

  if (W >= 640) {
    // mouse: drag Plex after Nextcloud, then Home Assistant into the Media group
    const box = async name => { const l = page.locator(`.app[data-id]:has(b:text-is("${name}"))`); await l.scrollIntoViewIfNeeded(); return l.boundingBox(); };
    async function drag(from, to, after) {
      const b0 = await box(to); const a = await box(from); const b = await box(to); void b0;
      await page.mouse.move(a.x + a.width / 2, a.y + a.height / 2);
      await page.mouse.down();
      await page.mouse.move(a.x + a.width / 2 + 12, a.y + a.height / 2 + 12, { steps: 4 });
      await page.mouse.move(b.x + (after ? b.width * 0.8 : b.width * 0.2), b.y + b.height / 2, { steps: 8 });
      await page.mouse.up();
    }
    await drag('Plex', 'Nextcloud', true);
    await page.waitForFunction(() => document.querySelector('.rearrange-note').textContent.includes('Order saved'), null, { timeout: 5000 }).catch(() => bad('the mouse drop was not saved'));
    let o = await order();
    if (!/Media:Jellyfin,Nextcloud,Plex/.test(o)) bad('mouse move within a group: ' + o);
    await drag('Home Assistant', 'Jellyfin', false);
    await page.waitForTimeout(400);
    o = await order();
    if (!/Media:Home Assistant,Jellyfin/.test(o)) bad('mouse move between groups: ' + o);
    await fresh();
    if ((await order()) !== o) bad('the order did not survive a reload: ' + (await order()));
    await page.screenshot({ path: `${outDir}/rearrange-mouse-${W}.png`, fullPage: true });
  }

  // keyboard: pick up Grafana, move it left twice, drop it
  await fresh();
  const before = await order();
  await page.locator('.app[data-id]:has(b:text-is("Grafana")) a.open').focus();
  await page.keyboard.press('Space');
  if ((await page.locator('.app.lifted').count()) !== 1) bad('Space did not pick the tile up');
  await page.keyboard.press('ArrowLeft'); await page.keyboard.press('ArrowLeft');
  await page.keyboard.press('Space');
  await page.waitForFunction(() => document.querySelector('.rearrange-note').textContent.includes('Order saved'), null, { timeout: 5000 }).catch(() => bad('the keyboard drop was not saved'));
  const after = await order();
  if (after === before) bad('the keyboard move changed nothing');
  await fresh();
  if ((await order()) !== after) bad('the keyboard order did not survive a reload');
  // Escape puts it back
  await page.locator('.app[data-id]:has(b:text-is("Grafana")) a.open').focus();
  await page.keyboard.press('Space'); await page.keyboard.press('ArrowLeft'); await page.keyboard.press('Escape');
  if ((await order()) !== after) bad('Escape did not put the tile back');
  for (const th of ['light', 'dark', 'dev']) {
    await page.evaluate(t => { document.documentElement.dataset.theme = t; }, th);
    await page.screenshot({ path: `${outDir}/rearrange-${th}-${W}.png`, fullPage: true });
  }
  if (errors.length) bad('console errors ' + errors.join('|'));
  console.log(`${W}: rearrange ok`);
  await browser.close();
  process.exit(failed ? 1 : 0);
})();
