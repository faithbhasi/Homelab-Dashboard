// Browser check for the reorganised Settings (P8): per-card save, "Saved" toast, theme cards.
//   UPDMON_BROWSER_INFO=/tmp/st.txt UPDMON_BROWSER_SECS=60 go test ./internal/web -run 'ServeForBrowser$' &
//   node e2e/browser/settings.js /tmp/st.txt docs/screenshots/p8 [width]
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
  for (const [path, name] of [['/settings', 'general'], ['/settings/credentials', 'logins'], ['/settings/appearance', 'appearance'], ['/settings/backup', 'backup']]) {
    await page.goto(base + path);
    for (const th of ['dark', 'light', 'dev']) {
      await page.evaluate(t => { document.documentElement.dataset.theme = t; }, th);
      await page.screenshot({ path: `${outDir}/${name}-${th}-${W}.png`, fullPage: true });
    }
  }
  // saving one card shows a toast, which then goes away, without leaving the page
  await page.goto(base + '/settings');
  await page.fill('input[name=external_url]', 'https://lighthouse.example.net');
  await Promise.all([page.waitForNavigation(), page.click('button:text("Save external url")')]);
  await page.waitForSelector('.toast', { timeout: 3000 }).catch(() => bad('no toast after saving'));
  await page.screenshot({ path: `${outDir}/toast-dark-${W}.png` });
  await page.waitForSelector('.toast', { state: 'detached', timeout: 8000 }).catch(() => bad('the toast did not go away'));
  const cards = await page.locator('.thcard').count();
  await page.goto(base + '/settings/appearance');
  if ((await page.locator('.thcard').count()) !== 3) bad('expected three theme cards');
  if (errors.length) bad('console errors ' + errors.join('|'));
  console.log(`${W}: settings ok`);
  await browser.close(); process.exit(failed ? 1 : 0);
})();
