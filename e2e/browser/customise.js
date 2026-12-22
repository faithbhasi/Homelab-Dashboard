// Customise is a drop-down under its button (Q1). Serve with:
//   UPDMON_BROWSER_INFO=/tmp/cu.txt UPDMON_BROWSER_SECS=120 go test ./internal/web -run ServeForBrowser &
//   node e2e/browser/customise.js /tmp/cu.txt docs/screenshots/q1 [width]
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
  await page.goto(base + '/');
  const btn = page.locator('button[popovertarget=editmenu]');
  await btn.click();
  const menu = page.locator('#editmenu');
  if (!(await menu.isVisible())) bad('menu not open');
  const b = await btn.boundingBox(), m = await menu.boundingBox();
  if (W >= 640) {
    if (m.y < b.y + b.height - 1 || m.y > b.y + b.height + 24) bad(`menu is not directly under the button (${m.y} vs ${b.y + b.height})`);
    if (Math.abs((m.x + m.width) - (b.x + b.width)) > 24) bad('menu is not right-aligned with the button');
  } else if (Math.abs(m.y + m.height - 844) > 2 || m.width < W - 2) bad('on a phone the menu must be a bottom sheet');
  if (await page.locator('#editmenu h3, #editmenu button').count()) bad('menu has a title or a close button');
  const items = await page.locator('#editmenu a').allInnerTexts();
  for (const w of ['Edit layout', 'Apps', 'Bookmarks', 'Widgets', 'Which systems show', 'Look and CSS', 'Export layout']) if (!items.includes(w)) bad('missing ' + w);
  for (const th of ['light', 'dark', 'dev']) {
    await page.evaluate(x => { document.documentElement.dataset.theme = x; }, th);
    await page.screenshot({ path: `${outDir}/customise-menu-${th}-${W}.png` });
  }
  await page.waitForFunction(() => document.activeElement && document.activeElement.textContent === 'Edit layout').catch(() => {});
  const first = await page.evaluate(() => document.activeElement.textContent);
  if (first !== 'Edit layout') bad('focus did not start on the first item: ' + first);
  await page.keyboard.press('ArrowDown');
  if ((await page.evaluate(() => document.activeElement.textContent)) !== 'Apps') bad('ArrowDown did not move');
  await page.keyboard.press('ArrowUp'); await page.keyboard.press('ArrowUp');
  if ((await page.evaluate(() => document.activeElement.textContent)) !== 'Export layout') bad('ArrowUp did not wrap');
  await page.keyboard.press('Escape');
  if (await menu.isVisible()) bad('Esc did not close');
  if (!(await page.evaluate(() => document.activeElement.getAttribute('popovertarget') === 'editmenu'))) bad('focus did not return to the button');
  await btn.click();
  await page.mouse.click(5, 400);
  if (await menu.isVisible()) bad('click outside did not close');
  await btn.click();
  await page.waitForFunction(() => document.activeElement && document.activeElement.textContent === 'Edit layout');
  await page.keyboard.press('Enter');
  await page.waitForURL(/edit=1/);
  console.log(`${W}: customise menu ok`);
  await browser.close();
  process.exit(failed ? 1 : 0);
})();
