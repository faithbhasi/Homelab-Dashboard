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
  // an SVG is drawn into a PNG here, so the server never gets one; its script does not run
  const SVG = '<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 12" style="width:1em"><script>parent.hit=1</script><style>.a{fill:#f00}</style><rect class="a" width="24" height="6"/><rect y="6" width="24" height="6" style="fill:#f00" onload="parent.hit=1"/></svg>';
  await ctl(4).locator('input[type=file]').setInputFiles({ name: 'a.svg', mimeType: 'image/svg+xml', buffer: Buffer.from(SVG) });
  check(await set(4), 'an SVG sets the logo');
  const drawn = await ctl(4).locator('img.ltimg').evaluate(async i => {
    await i.decode(); const c = document.createElement('canvas'); c.width = i.naturalWidth; c.height = i.naturalHeight;
    const x = c.getContext('2d'); x.drawImage(i, 0, 0);
    return [(await fetch(i.src)).headers.get('content-type'), c.width, c.height, ...x.getImageData(5, 5, 1, 1).data, ...x.getImageData(c.width - 2, c.height - 2, 1, 1).data, window.hit].join();
  });
  check(drawn === 'image/png,256,128,255,0,0,255,255,0,0,255,', 'the SVG became a sharp PNG and ran nothing: ' + drawn);
  // a GIF is sent as it is, so it keeps moving; one over the limit becomes a still picture and says so
  const GIF = Buffer.from('R0lGODlhCAAIAIEAAP8AAAAAAAAAAAAAACH/C05FVFNDQVBFMi4wAwEAAAAh+QQACgAAACwAAAAACAAIAAAIDwABCBxIsKDBgwgTKkwYEAAh+QQBCgABACwAAAAACAAIAIEAAP8AAAAAAAAAAAAIDwABCBxIsKDBgwgTKkwYEAA7', 'base64');
  const sent = async (buffer) => {
    const old = await val(5).inputValue();
    await ctl(5).locator('input[type=file]').setInputFiles({ name: 'a.gif', mimeType: 'image/gif', buffer });
    await page.waitForFunction(o => { const v = document.querySelectorAll('[data-logoctl] input[name^=logo_]')[5].value; return v && v !== o; }, old, { timeout: 5000 }).catch(() => {});
    return [await ctl(5).locator('img.ltimg').evaluate(async i => { const r = await fetch(i.src); return r.headers.get('content-type') + (await r.arrayBuffer()).byteLength; }).catch(String), await ctl(5).locator('[data-lnote]').innerText()].join();
  };
  const small = await sent(GIF), big = await sent(Buffer.concat([GIF, Buffer.alloc(600 * 1024)]));
  check(small === 'image/gif' + GIF.length + ',Save to keep it.', 'a GIF keeps moving: ' + small);
  check(/^image\/png.*still picture/.test(big), 'a GIF over 512 KB becomes a still picture: ' + big);
  await ctl(5).getByRole('button', { name: 'Remove logo' }).click();
  await ctl(3).locator('input[type=file]').setInputFiles({ name: 'b.svg', mimeType: 'image/svg+xml', buffer: Buffer.from('<svg') });
  await page.waitForTimeout(300);
  check((await val(3).inputValue()) === '' && /could not be read/.test(await ctl(3).locator('[data-lnote]').innerText()), 'a broken SVG is refused');
  await page.screenshot({ path: `${outDir}/apps-${W}.png` });
  await ctl(1).getByRole('button', { name: 'Remove logo' }).click();
  check((await ctl(1).locator('.lt').innerText()) === 'HA' && (await val(1).inputValue()) === '', 'removing it shows the letters again');
  await page.getByRole('button', { name: 'Save', exact: true }).click();
  await page.waitForTimeout(800);
  await page.goto(base + '/');
  check(await page.locator('.app .lt.pic img').count() === 3, 'the tiles show the three saved logos');
  check(await page.locator('.app .lt.pic').first().evaluate(e => getComputedStyle(e).backgroundColor) === 'rgba(0, 0, 0, 0)', 'a picture has no coloured square behind it');
  // a system takes one in its details popup, on the Overview too
  const row = page.locator('table.systbl tbody tr').first();
  await row.locator('.nm a').click();
  const dlg = page.locator('dialog[open]');
  await dlg.locator('[data-logoctl] input[type=file]').first().setInputFiles({ name: 'a.svg', mimeType: 'image/svg+xml', buffer: Buffer.from(SVG) });
  await page.waitForFunction(() => /^l:/.test(document.querySelector('dialog [name=logo_item]').value));
  await page.screenshot({ path: `${outDir}/system-${W}.png` });
  await dlg.locator('form[action$="/logo"]').getByRole('button', { name: 'Remove logo' }).click();
  check(/^\S{1,2}$/.test(await dlg.locator('[data-logoctl] .lt').first().innerText()), 'removing it shows the letters of the system');
  await dlg.locator('[data-logoctl] input[type=file]').first().setInputFiles({ name: 'a.svg', mimeType: 'image/svg+xml', buffer: Buffer.from(SVG) });
  await page.waitForFunction(() => /^l:/.test(document.querySelector('dialog [name=logo_item]').value));
  await dlg.getByRole('button', { name: 'Save logo' }).click();
  await dlg.waitFor({ state: 'detached', timeout: 5000 }).catch(() => {});
  check(await row.locator('.lt.pic img').waitFor({ timeout: 5000 }).then(() => true, () => false), 'the table shows the logo of the system');
  await page.screenshot({ path: `${outDir}/overview-${W}.png`, fullPage: true });
  check(errors.length === 0, 'no console errors ' + errors.join(' | '));
  await browser.close(); process.exit(fail.length ? 1 : 0);
})().catch(e => { console.error(e); process.exit(1); });
