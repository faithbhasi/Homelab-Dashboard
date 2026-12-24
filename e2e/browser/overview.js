// Browser check for the Overview. Run it with e2e/browser/run.sh <folder> overview.
const { chromium } = require('playwright');
const fs = require('fs');
const fail = [];
const check = (ok, msg) => { if (!ok) { fail.push(msg); console.error('FAIL ' + msg); } else console.log('ok   ' + msg); };
(async () => {
  const [, , infoFile, outDir, wArg] = process.argv;
  const W = Number(wArg || 1440), phone = W < 600;
  const [base, , ...cookies] = fs.readFileSync(infoFile, 'utf8').trim().split('\n');
  fs.mkdirSync(outDir, { recursive: true });
  const browser = await chromium.launch();
  const ctx = await browser.newContext({ viewport: { width: W, height: phone ? 844 : 900 }, deviceScaleFactor: Number(process.env.SCALE || 1), hasTouch: phone, isMobile: phone });
  await ctx.addCookies(cookies.filter(Boolean).map(c => { const [name, ...v] = c.split('='); return { name, value: v.join('='), url: base }; }));
  const page = await ctx.newPage();
  const errors = []; page.on('console', m => { if (m.type() === 'error') errors.push(m.text()); }); page.on('pageerror', e => errors.push(String(e)));
  let navs = 0; page.on('framenavigated', f => { if (f === page.mainFrame()) navs++; });
  let opened = 0; ctx.on('page', p => { opened++; p.close(); });
  const shot = n => page.screenshot({ path: `${outDir}/${n}-${W}.png`, animations: 'disabled' });
  const order = () => page.evaluate(() => [...document.querySelectorAll('.agroup')].map(g => g.dataset.gname + ':' + [...g.querySelectorAll('.app b')].filter(b => !b.closest('.hcard')).map(b => b.textContent)).join('|'));
  const saved = async f => { const r = page.waitForResponse(x => x.url().endsWith('/apps/order')); await f(); return (await (await r).json()).ok; };
  await page.goto(base + '/');
  await shot('overview');
  await page.screenshot({ path: `${outDir}/overview-full-${W}.png`, fullPage: true });

  const box = await page.evaluate(() => Object.fromEntries([...document.querySelectorAll('.board > .wg')].map(w => { const r = w.getBoundingClientRect(); return [w.className.replace('card wg wg-', ''), { x: r.x, y: Math.round(r.y), w: r.width, h: Math.round(r.height), b: r.bottom }]; })));
  check(Object.keys(box).join(' ') === 'health attention apps history syslist', 'the blocks are in the order of the script: ' + Object.keys(box).join(' '));
  check(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth), 'nothing scrolls sideways');
  if (!phone) {
    check(box.health.y === box.attention.y && box.health.h === box.attention.h, `Health and Notifications line up: ${box.health.h} and ${box.attention.h} px high`);
    check(await page.evaluate(() => { const l = document.querySelector('.notelist').getBoundingClientRect(), r = document.querySelector('.wg-health'); return l.bottom <= r.getBoundingClientRect().bottom && r.scrollHeight <= r.clientHeight + 1; }), 'nothing sticks out of the two boxes');
  }
  // many groups with one app each, as Docker projects make them: they share rows and stay inside the box
  const many = await page.evaluate(() => {
    const all = document.querySelector('.agroups'), docs = all.querySelector('[data-gname=Docs]');
    for (let i = 0; i < 9; i++) { const g = docs.cloneNode(true); g.dataset.gname = 'group' + i; g.querySelector('h3').textContent = 'group' + i; g.querySelectorAll('.app').forEach((t, n) => n && t.remove()); all.appendChild(g); }
    const box = document.querySelector('.wg-apps').getBoundingClientRect(), gs = [...all.querySelectorAll('.agroup')].slice(-9);
    return { over: Math.round(Math.max(...gs.map(g => g.getBoundingClientRect().bottom)) - box.bottom), next: Math.round(document.querySelector('.wg-history').getBoundingClientRect().y - box.bottom), rows: new Set(gs.map(g => Math.round(g.getBoundingClientRect().y))).size, wide: document.documentElement.scrollWidth - innerWidth };
  });
  check(many.over <= 0 && many.next >= 0 && many.wide <= 0, 'many groups stay inside their box: ' + JSON.stringify(many));
  check(phone ? many.rows < 9 : many.rows <= 2, 'small groups share a row: ' + many.rows + ' rows for 9 groups');
  await page.screenshot({ path: `${outDir}/groups-${W}.png`, fullPage: true });
  await page.reload();
  // more notifications change nothing but the length of the list inside its box
  const before = box.apps.y;
  await page.evaluate(() => { const l = document.querySelector('.notelist'); for (let i = 0; i < 30; i++) l.appendChild(l.children[0].cloneNode(true)); });
  const long = await page.evaluate(() => { const l = document.querySelector('.notelist'); return { y: Math.round(document.querySelector('.wg-apps').getBoundingClientRect().y), scrolls: l.scrollHeight > l.clientHeight, h: l.clientHeight }; });
  check(long.scrolls && (phone ? long.h <= 170 : long.y === before), 'a long list of notifications scrolls inside its box');
  check(!/DENIED|https?:/.test(await page.locator('.wg-attention').innerText()), 'no raw registry error is shown');
  await page.reload();

  // the button: an animation, then a fresh time, without loading the page again
  const btn = page.locator('#pageact form button');
  check(await btn.isVisible() && /Check for updates/.test(await btn.innerText()), 'Check for updates is in the top bar');
  navs = 0;
  await btn.click();
  await page.locator('#pageact .spin').waitFor({ timeout: 3000 });
  await shot('checking');
  await page.waitForFunction(() => /Check for updates/.test(document.querySelector('#pageact').innerText), null, { timeout: 15000 });
  check(/just now|sec/.test(await page.locator('.lastchk').textContent()), 'then it says when: ' + (await page.locator('.lastchk').textContent()));
  check(navs === 0, 'the page was not loaded again');

  // a tile: card, new tab, keyboard, drag
  const tile = n => page.locator('.app', { has: page.locator('a.open b', { hasText: new RegExp('^' + n + '$') }) });
  check((await page.locator('.app a.open').evaluateAll(a => a.every(x => x.target === '_blank' && /noopener/.test(x.rel)))), 'every tile opens in a new tab');
  const start = await order();
  if (!phone) {
    await tile('Plex').hover(); await page.waitForTimeout(400);
    const card = await tile('Plex').locator('.hcard').innerText();
    check(['Status', 'CPU', 'RAM', 'Updates', 'Last checked', 'Last patched', 'Host'].every(k => card.includes(k)), 'pointing at a tile shows its details');
    await shot('tile-card');
    const drag = async (a, b) => { const p = await tile(a).boundingBox(), q = await tile(b).boundingBox(); await page.mouse.move(p.x + 30, p.y + 30); await page.mouse.down(); await page.mouse.move(p.x + 45, p.y + 35, { steps: 3 }); await page.mouse.move(q.x + 8, q.y + 30, { steps: 8 }); await page.mouse.up(); };
    check(await saved(() => drag('Plex', 'AdGuard Home')), 'the server took the order after a drag');
    check((await order()).startsWith(':Plex,AdGuard Home'), 'the mouse moved the tile: ' + (await order()));
    check(await saved(() => drag('Homer', 'Homelab wiki')), 'the server took a move to another group');
    check(/Docs:Proxmox docs,Homer,Homelab wiki/.test(await order()), 'and the tile is in the other group');
    check(opened === 0, 'a drag does not open the app');
    const o = await order(); await page.reload(); check((await order()) === o, 'the order is still there after a reload');
  } else {
    const cdp = await ctx.newCDPSession(page);
    const touch = (type, x, y) => cdp.send('Input.dispatchTouchEvent', { type, touchPoints: type === 'touchEnd' ? [] : [{ x, y }] });
    await tile('Plex').scrollIntoViewIfNeeded();
    const p = await tile('Plex').boundingBox();
    await touch('touchStart', p.x + 30, p.y + 30); await page.waitForTimeout(600);
    check(await tile('Plex').locator('.hcard').isVisible(), 'holding a tile shows its details');
    await shot('tile-card');
    await touch('touchEnd'); await page.waitForTimeout(200);
    check(opened === 0, 'holding does not open the app');
    const q = await tile('AdGuard Home').boundingBox(), p2 = await tile('Plex').boundingBox();
    check(await saved(async () => {
      await touch('touchStart', p2.x + 30, p2.y + 30); await page.waitForTimeout(450);
      for (let i = 1; i <= 8; i++) await touch('touchMove', p2.x + 30 + (q.x + 8 - p2.x - 30) * i / 8, p2.y + 30 + (q.y - p2.y) * i / 8);
      await touch('touchEnd');
    }), 'the server took the order after a touch drag');
    check((await order()).startsWith(':Plex,AdGuard Home'), 'a held tile can be dragged: ' + (await order()));
  }
  check((await order()) !== start, 'the order changed');
  // keyboard: pick up, move, put back; then move and drop
  const k0 = await order();
  await tile('Immich').locator('a.open').focus();
  await page.keyboard.press('Space'); await page.keyboard.press('ArrowRight'); await page.keyboard.press('Escape');
  check((await order()) === k0, 'Escape puts the tile back');
  await tile('Immich').locator('a.open').focus();
  check(await saved(async () => { await page.keyboard.press('Space'); await page.keyboard.press('ArrowRight'); await page.keyboard.press('Space'); }), 'the server took a keyboard move');
  check((await order()) !== k0, 'the keyboard moved the tile');
  await page.mouse.move(2, 2);

  // the table only sorts
  await page.reload();
  check(await page.locator('.wg-syslist').getByText('Show only').count() === 0 && await page.locator('.wg-syslist select, .wg-syslist input').count() === 0, 'All systems has no filters');
  await page.locator('.wg-syslist .hs', { hasText: 'Name' }).click();
  await page.waitForFunction(() => document.querySelector('.wg-syslist th').getAttribute('aria-sort') !== 'none');
  check(true, 'All systems sorts by name');
  if (!phone) {
    await page.getByRole('button', { name: 'Customise' }).click();
    check((await page.locator('#editmenu').innerText()).trim().split(/\n+/).join('|') === 'Edit layout|Apps and bookmarks|Widgets', 'Customise has three items');
    await shot('customise');
    await page.getByRole('menuitem', { name: 'Edit layout' }).click();
    await page.waitForSelector('.board.editing');
    const ys = () => page.evaluate(() => { const r = s => document.querySelector(s).getBoundingClientRect(); return [r('.wg-syslist').top, Math.max(...[...document.querySelectorAll('.board > .wg:not(.wg-syslist)')].map(e => e.getBoundingClientRect().bottom))]; });
    await page.locator('.board > .wg-health').focus();
    for (let i = 0; i < 14; i++) await page.keyboard.press('ArrowDown');
    const [t, b] = await ys(); check(t >= b - 1, 'the table stays below everything while the rest is moved');
    await shot('edit');
    page.on('dialog', d => d.accept());
  }
  for (const th of ['dark', 'dev']) {
    await page.goto(base + '/');
    await page.evaluate(t => { document.documentElement.dataset.theme = t; }, th); await page.waitForTimeout(400);
    await shot('overview-' + th);
  }
  check(errors.length === 0, 'no console errors ' + errors.join(' | '));
  await browser.close(); process.exit(fail.length ? 1 : 0);
})().catch(e => { console.error(e); process.exit(1); });
