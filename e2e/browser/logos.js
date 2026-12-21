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
  // right-click > Copy image from a website: a JPEG file plus html and a link, pasted with focus on the page body
  await page.evaluate(() => document.activeElement && document.activeElement.blur());
  const before = await page.evaluate(() => document.querySelector('select[name=logo_new]').value);
  await page.evaluate(() => {
    const bin = atob('/9j/4AAQSkZJRgABAQAAAQABAAD/2wBDAAgGBgcGBQgHBwcJCQgKDBQNDAsLDBkSEw8UHRofHh0aHBwgJC4nICIsIxwcKDcpLDAxNDQ0Hyc5PTgyPC4zNDL/2wBDAQkJCQwLDBgNDRgyIRwhMjIyMjIyMjIyMjIyMjIyMjIyMjIyMjIyMjIyMjIyMjIyMjIyMjIyMjIyMjIyMjIyMjL/wAARCAAIAAgDASIAAhEBAxEB/8QAHwAAAQUBAQEBAQEAAAAAAAAAAAECAwQFBgcICQoL/8QAtRAAAgEDAwIEAwUFBAQAAAF9AQIDAAQRBRIhMUEGE1FhByJxFDKBkaEII0KxwRVS0fAkM2JyggkKFhcYGRolJicoKSo0NTY3ODk6Q0RFRkdISUpTVFVWV1hZWmNkZWZnaGlqc3R1dnd4eXqDhIWGh4iJipKTlJWWl5iZmqKjpKWmp6ipqrKztLW2t7i5usLDxMXGx8jJytLT1NXW19jZ2uHi4+Tl5ufo6erx8vP09fb3+Pn6/8QAHwEAAwEBAQEBAQEBAQAAAAAAAAECAwQFBgcICQoL/8QAtREAAgECBAQDBAcFBAQAAQJ3AAECAxEEBSExBhJBUQdhcRMiMoEIFEKRobHBCSMzUvAVYnLRChYkNOEl8RcYGRomJygpKjU2Nzg5OkNERUZHSElKU1RVVldYWVpjZGVmZ2hpanN0dXZ3eHl6goOEhYaHiImKkpOUlZaXmJmaoqOkpaanqKmqsrO0tba3uLm6wsPExcbHyMnK0tPU1dbX2Nna4uPk5ebn6Onq8vP09fb3+Pn6/9oADAMBAAIRAxEAPwDOooor5s+4P//Z'), jpg = new Uint8Array(bin.length);
    for (let i = 0; i < bin.length; i++) jpg[i] = bin.charCodeAt(i);
    const dt = new DataTransfer();
    dt.items.add('<img src="https://example.com/a.jpg">', 'text/html');
    dt.items.add('https://example.com/a.jpg', 'text/plain');
    dt.items.add(new File([jpg], 'a.jpg', { type: 'image/jpeg' }));
    document.getElementById('pastezone').dispatchEvent(new ClipboardEvent('paste', { clipboardData: dt, bubbles: true, cancelable: true }));
  });
  await page.waitForFunction(b => document.querySelector('select[name=logo_new]').value !== b, before, { timeout: 5000 }).catch(() => bad('a pasted JPEG with html and a link was not chosen'));
  if (!(await page.locator('#pastezone').isVisible())) bad('the paste box is not visible');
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
