// Browser check for P10 (no update modes in the UI). Serve with:
//   UPDMON_BROWSER_INFO=/tmp/md.txt UPDMON_BROWSER_SECS=60 go test ./internal/web -run 'ServeForBrowser$' &
//   node e2e/browser/modes.js /tmp/md.txt docs/screenshots/p10 [width]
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
  let failed = false; const bad = m => { console.error(W + ': ' + m); failed = true; };
  const errors = []; page.on('console', m => { if (m.type() === 'error') errors.push(m.text()); });
  for (const [name, url] of [['updates', `/systems/${id}/updates`], ['automation', '/automation']]) {
    await page.goto(base + url);
    const text = await page.locator('main').innerText();
    for (const w of ['Scheduled mode', 'Armed mode', 'Manual mode', 'policy auto', 'policy manual', 'policy never']) if (text.includes(w)) bad(`${url} still says "${w}"`);
    for (const th of ['dark', 'light', 'dev']) {
      await page.evaluate(t => { document.documentElement.dataset.theme = t; }, th);
      await page.waitForTimeout(250);
      await page.screenshot({ path: `${outDir}/${name}-${th}-${W}.png`, fullPage: true });
    }
  }
  if (errors.length) bad('console errors ' + errors.join('|'));
  console.log(`${W}: modes ok`);
  await browser.close(); process.exit(failed ? 1 : 0);
})();
