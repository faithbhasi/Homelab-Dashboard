// Browser check for app logos (P11), including pasting a PNG from the clipboard. Serve with:
//   UPDMON_BROWSER_INFO=/tmp/lg.txt UPDMON_BROWSER_SECS=60 go test ./internal/web -run 'ServeForBrowser$' &
//   node e2e/browser/logos.js /tmp/lg.txt docs/screenshots/p11 [width]
const { chromium } = require('playwright');
const fs = require('fs');
const PNG = 'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNkYPhfDwAChwGA60e6kgAAAABJRU5ErkJggg==';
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
  await page.goto(base + '/apps');
  await page.fill('input[name=name_new]', 'Plex');
  await page.fill('input[name=url_new]', 'http://10.0.0.5:32400');
  // paste an image on the Logo field of the new app
  const sel = page.locator('[data-logorow] select[name=logo_new]');
  await sel.focus();
  await page.evaluate(b64 => {
    const bin = atob(b64), arr = new Uint8Array(bin.length);
    for (let i = 0; i < bin.length; i++) arr[i] = bin.charCodeAt(i);
    const dt = new DataTransfer();
    dt.items.add(new File([arr], 'image.png', { type: 'image/png' }));
    document.querySelector('select[name=logo_new]').dispatchEvent(new ClipboardEvent('paste', { clipboardData: dt, bubbles: true, cancelable: true }));
  }, PNG);
  await page.waitForFunction(() => /^l:\d+$/.test(document.querySelector('select[name=logo_new]').value), null, { timeout: 5000 }).catch(() => bad('the pasted image was not chosen'));
  await page.screenshot({ path: `${outDir}/apps-paste-dark-${W}.png`, fullPage: true });
  await page.click('button[value=save]');
  await page.waitForSelector('.logolist img', { timeout: 5000 }).catch(() => bad('the logo is not listed'));
  await page.goto(base + '/');
  if (!(await page.locator('.glyph img.glyphimg').count())) bad('the tile does not show the pasted logo');
  for (const th of ['dark', 'light', 'dev']) {
    await page.evaluate(t => { document.documentElement.dataset.theme = t; }, th);
    await page.screenshot({ path: `${outDir}/overview-logo-${th}-${W}.png`, fullPage: true });
  }
  if (errors.length) bad('console errors ' + errors.join('|'));
  console.log(`${W}: logos ok`);
  await browser.close(); process.exit(failed ? 1 : 0);
})();
