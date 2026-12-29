// Browser check for the Logo box of an app: choose, paste, drop, refuse, remove. Run it with e2e/browser/run.sh <folder> logos.
const { chromium } = require('playwright');
const fs = require('fs');
const fail = [];
const check = (ok, msg) => { if (!ok) { fail.push(msg); console.error('FAIL ' + msg); } else console.log('ok   ' + msg); };
const PNG = 'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNkYPhfDwAChwGA60e6kgAAAABJRU5ErkJggg==';
(async () => {
  const [, , infoFile, outDir, wArg] = process.argv;
  const W = Number(wArg || 1440);
  const [base, , ...cookies] = fs.readFileSync(infoFile, 'utf8').trim().split('\n');
  fs.mkdirSync(outDir, { recursive: true });
  const browser = await chromium.launch();
  const ctx = await browser.newContext({ viewport: { width: W, height: W < 600 ? 844 : 900 }, deviceScaleFactor: Number(process.env.SCALE || 1) });
  await ctx.addCookies(cookies.filter(Boolean).map(c => { const [name, ...v] = c.split('='); return { name, value: v.join('='), url: base }; }));
  const page = await ctx.newPage();
  const errors = []; page.on('console', m => { if (m.type() === 'error') errors.push(m.text()); }); page.on('pageerror', e => errors.push(String(e)));
  await page.goto(base + '/');
  if (W < 600) await page.goto(base + '/apps');
  else { await page.getByRole('link', { name: 'Customise' }).click(); await page.locator('#editbar').getByRole('link', { name: 'Apps and bookmarks' }).click(); await page.waitForSelector('dialog[open] #appsform'); }
  const ctl = i => page.locator('[data-logoctl]').nth(i), val = i => ctl(i).locator('input[name^=logo_]');
  const set = i => page.waitForFunction(i => /^l:\d+$/.test(document.querySelectorAll('[data-logoctl] input[name^=logo_]')[i].value), i, { timeout: 5000 }).then(() => true, () => false);
  check((await ctl(1).locator('.lt').innerText()) === 'HA' && (await ctl(5).locator('.lt').innerText()) === 'PX', 'without a logo the box shows the first and last letter');
  await ctl(0).locator('input[type=file]').setInputFiles({ name: 'a.png', mimeType: 'image/png', buffer: Buffer.from(PNG, 'base64') });
  check(await set(0) && await ctl(0).locator('img.ltimg').count() === 1, 'choosing a file sets the logo');
  // paste and drop carry a real File, made in the page
  const send = (i, type, text) => ctl(i).evaluate((c, [type, text, b64]) => {
    const dt = new DataTransfer();
    if (text) dt.setData('text/plain', text); else dt.items.add(new File([Uint8Array.from(atob(b64), x => x.charCodeAt(0))], 'x.png', { type: 'image/png' }));
    const el = c.querySelector(type === 'drop' ? '.logobox' : 'input[type=file]');
    if (type === 'drop') el.dispatchEvent(new DragEvent('drop', { dataTransfer: dt, bubbles: true, cancelable: true }));
    else { el.focus(); el.dispatchEvent(new ClipboardEvent('paste', { clipboardData: dt, bubbles: true, cancelable: true })); }
  }, [type, text, PNG]);
  await send(1, 'paste'); check(await set(1), 'pasting a picture sets the logo');
  await send(2, 'drop'); check(await set(2), 'dropping a picture sets the logo');
  await send(3, 'paste', 'hello'); check((await val(3).inputValue()) === '' && /not a PNG/.test(await ctl(3).locator('[data-lnote]').innerText()), 'anything else is refused with a reason');
  await page.screenshot({ path: `${outDir}/apps-${W}.png` });
  await ctl(1).getByRole('button', { name: 'Remove logo' }).click();
  check((await ctl(1).locator('.lt').innerText()) === 'HA' && (await val(1).inputValue()) === '', 'removing it shows the letters again');
  await page.getByRole('button', { name: 'Save', exact: true }).click();
  await page.waitForTimeout(800);
  await page.goto(base + '/');
  check(await page.locator('.app .lt.pic img').count() === 2, 'the tiles show the two saved logos');
  check(await page.locator('.app .lt.pic').first().evaluate(e => getComputedStyle(e).backgroundColor) === 'rgba(0, 0, 0, 0)', 'a picture has no coloured square behind it');
  check(errors.length === 0, 'no console errors ' + errors.join(' | '));
  await browser.close(); process.exit(fail.length ? 1 : 0);
})().catch(e => { console.error(e); process.exit(1); });
