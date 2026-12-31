// Customise: straight to edit mode, free dragging and resizing on small squares, what is saved is what shows, and
// several widgets with apps. Run through e2e/browser/run.sh.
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
  const check = (ok, what) => { console.log((ok ? 'ok   ' : 'FAIL ') + W + ': ' + what); if (!ok) failed = true; };
  page.on('pageerror', e => check(false, 'script error: ' + e.message));
  page.on('dialog', d => { check(false, 'the browser asked: ' + d.message()); d.accept(); });
  const shot = n => page.screenshot({ path: `${outDir}/${n}-${W}.png`, fullPage: true });
  const done = async () => { await browser.close(); process.exit(failed ? 1 : 0); };
  const post = (path, f) => page.evaluate(async ([path, f]) => { const b = new URLSearchParams(f); b.set('csrf', document.querySelector('input[name=csrf]').value); return (await fetch(path, { method: 'POST', body: b })).status; }, [path, f]);
  // where every widget is, measured from the board
  const rects = () => page.evaluate(() => { const b = document.getElementById('board').getBoundingClientRect(); return Object.fromEntries([...document.querySelectorAll('#board>.wg')].map(w => { const r = w.getBoundingClientRect(); return [w.dataset.i, { x: r.x - b.x, y: r.y - b.y, w: r.width, h: r.height, t: w.className.match(/wg-(\w+)/)[1] }]; })); });
  const of = (all, t) => Object.values(all).find(r => r.t === t);
  const near = (a, b, d) => Math.abs(a - b) <= d;
  const overlap = all => { const l = Object.values(all); return l.some((a, i) => l.some((b, j) => i < j && a.x < b.x + b.w - 1 && b.x < a.x + a.w - 1 && a.y < b.y + b.h - 1 && b.y < a.y + a.h - 1)); };
  const wg = t => page.locator('#board>.wg-' + t);
  // press at a spot of a widget (fractions of its size), move by px in small steps, let go
  const pull = async (t, fx, fy, dx, dy, hold) => {
    const b = await wg(t).boundingBox(); // the spot goes to the middle of the window, away from where the page scrolls along
    await page.evaluate(top => scrollBy({ top, behavior: 'instant' }), b.y + b.height * Math.min(1, Math.max(0, fy)) - 450);
    const c = await wg(t).boundingBox();
    const x = c.x + (fx <= 0 ? 6 : fx >= 1 ? c.width - 6 : c.width * fx), y = c.y + (fy <= 0 ? 6 : fy >= 1 ? c.height - 6 : c.height * fy);
    await page.mouse.move(x, y); await page.mouse.down(); await page.mouse.move(x + dx, y + dy, { steps: 12 }); await page.waitForTimeout(60);
    if (hold) await hold();
    await page.mouse.up();
  };

  await page.goto(base + '/');
  const btn = page.getByRole('link', { name: 'Customise' });
  if (W < 600) {
    check(await btn.isVisible(), 'Customise is a small button in the top bar of a phone');
    await page.goto(base + '/?edit=1');
    check(await page.locator('.editnarrow').isVisible() && !(await page.locator('#layoutform').isVisible()), 'edit mode on a phone says that widgets cannot be moved there');
    check(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth), 'nothing scrolls sideways');
    await shot('edit');
    return done();
  }
  const auto = await rects();
  await btn.click();
  await page.waitForURL(/edit=1/);
  await page.waitForSelector('.board.editing:not(.fit)');
  check(await page.locator('#editbar').isVisible(), 'one click on Customise opens edit mode');
  const e0 = await rects();
  check(Object.keys(auto).every(k => near(auto[k].x, e0[k].x, 14) && near(auto[k].w, e0[k].w, 28) && near(auto[k].h, e0[k].h, 27)), 'edit mode starts with the board as it was');
  await shot('edit');

  // drag: health to the right, where Notifications is: they change places
  const h0 = of(e0, 'health'), a0 = of(e0, 'attention');
  await pull('health', .5, .1, a0.w, 0, async () => { check(await page.locator('.ghost').isVisible(), 'a dashed box shows where it will be'); await shot('dragging'); });
  let r = await rects();
  check(near(of(r, 'health').x + h0.w, h0.w + a0.w + 16, 26) && near(of(r, 'attention').x, h0.x, 2) && near(of(r, 'attention').y, a0.y, 2), 'two widgets beside each other change places');
  check(!overlap(r), 'nothing overlaps');
  check((await page.locator('#editnote').innerText()).startsWith('Not saved'), 'it says that this is not saved yet');
  // small steps: a quarter of the old squares
  const x1 = of(r, 'history');
  await pull('history', 1, .5, -100, 0); r = await rects();
  check(near(x1.w - of(r, 'history').w, 100, 14), 'the right edge follows in small steps');
  await pull('history', 0, .5, 210, 0); r = await rects();
  check(near(of(r, 'history').x - x1.x, 210, 14) && near(of(r, 'history').x + of(r, 'history').w, x1.x + x1.w - 100, 14), 'the left edge too, and the right one stays');
  // very small and very big
  await pull('history', 1, 1, -1000, -300); r = await rects();
  check(of(r, 'history').w < 100 && of(r, 'history').h < 70, `very small: ${Math.round(of(r, 'history').w)} by ${Math.round(of(r, 'history').h)}`);
  const gear = await page.evaluate(() => { const w = document.querySelector('.wg-history'), a = w.getBoundingClientRect(), b = w.querySelector('.wgset').getBoundingClientRect(); return b.left >= a.left && b.right <= a.right && b.top >= a.top && b.bottom <= a.bottom; });
  check(gear, 'its settings button is still there');
  await pull('attention', .5, 1, 0, 330); r = await rects();
  check(near(of(r, 'attention').h - a0.h, 330, 16), 'much higher than before');
  check(!overlap(r) && of(r, 'syslist').y + 1 >= Math.max(...Object.values(r).filter(q => q.t !== 'syslist').map(q => q.y + q.h)), 'nothing overlaps and All systems stays last');
  // Escape puts it back
  const before = JSON.stringify(await rects());
  await pull('attention', .5, .05, 200, 200, () => page.keyboard.press('Escape'));
  check(JSON.stringify(await rects()) === before, 'Escape puts a dragged widget back');
  // keyboard: a small widget goes down past the one under it
  await wg('history').focus();
  const k0 = of(await rects(), 'history');
  for (let i = 0; i < 3; i++) await page.keyboard.press('ArrowRight');
  for (let i = 0; i < 2; i++) await page.keyboard.press('Shift+ArrowDown');
  r = await rects();
  check(of(r, 'history').x - k0.x > 60 && of(r, 'history').h - k0.h > 40 && !overlap(r), 'arrow keys move, Shift with them resizes');

  // apps and bookmarks from here, with moves that are not saved yet
  const unsaved = await rects();
  await page.getByRole('link', { name: 'Apps and bookmarks' }).click();
  for (const [n, g] of [['Router', 'System'], ['Switch', 'System'], ['Films', 'Media']]) {
    await page.fill('dialog [name=name_new]', n); await page.fill('dialog [name=url_new]', 'http://10.0.0.1'); await page.fill('dialog [name=group_new]', g);
    await page.click('dialog button[value=save]');
    await page.waitForFunction(n => [...document.querySelectorAll('dialog input')].some(i => i.value === n) && !document.querySelector('dialog [name=name_new]').value, n);
  }
  await Promise.all([page.waitForEvent('load'), page.keyboard.press('Escape')]);
  await page.waitForSelector('.board.editing:not(.fit)');
  r = await rects();
  check(near(of(r, 'history').x, of(unsaved, 'history').x, 1) && near(of(r, 'attention').h, of(unsaved, 'attention').h, 1), 'adding apps keeps moves that are not saved');
  check((await wg('apps').innerText()).includes('Router'), 'and the new app is on the board');
  check((await page.locator('#editnote').innerText()).startsWith('Not saved'), 'still marked as not saved');

  // a second widget with apps
  await page.getByRole('button', { name: 'Add widget' }).click();
  await shot('gallery');
  await page.locator('#gallery form', { hasText: 'Apps and bookmarks' }).getByRole('button').click();
  await page.waitForLoadState('load');
  await page.waitForSelector('.board.editing:not(.fit)');
  check(!page.url().includes('new='), 'the address is clean again');
  const second = page.locator('#board>.wg-apps').nth(1);
  check(await second.evaluate(e => e === document.activeElement && e.getBoundingClientRect().top < innerHeight), 'the new widget is in view and has the focus');
  await second.getByRole('button', { name: /^Settings for/ }).click();
  const id = (await second.getAttribute('data-i')).slice(1), box = page.locator('#ws-' + id);
  await box.getByLabel('Title').fill('System apps'); await box.getByLabel('System', { exact: true }).check(); await box.getByLabel('New group').fill('Later');
  await box.screenshot({ path: `${outDir}/settings-${W}.png` });
  await box.getByRole('button', { name: 'Save settings' }).click();
  await page.waitForLoadState('load'); await page.waitForSelector('.board.editing:not(.fit)');
  const byTitle = t => page.locator('#board>.wg-apps', { hasText: t });
  check((await byTitle('System apps').innerText()).includes('Router') && (await byTitle('Films').innerText()).includes('Router') === false, 'each widget has its own groups');
  await shot('two-apps-edit');
  const edited = await rects();
  await page.getByRole('button', { name: 'Save layout' }).click();
  await page.waitForURL(u => !u.search.includes('edit'));
  const seen = await rects();
  check(Object.keys(edited).every(k => ['x', 'y', 'w'].every(d => near(edited[k][d], seen[k][d], 1)) && (edited[k].t === 'syslist' || near(edited[k].h, seen[k].h, 1))), 'the Overview shows exactly what was set');
  await shot('saved');
  // drag a tile to the other widget, into its empty group
  const tile = page.locator('.app', { hasText: 'Films' }), group = page.locator('[data-gname="Later"]');
  await page.setViewportSize({ width: W, height: 2600 });
  const t = await tile.boundingBox(), g = await group.boundingBox();
  const res = page.waitForResponse(x => x.url().endsWith('/apps/order'));
  await page.mouse.move(t.x + t.width / 2, t.y + 30); await page.mouse.down(); await page.mouse.move(g.x + 20, g.y + g.height - 10, { steps: 10 });
  const g2 = await group.boundingBox(); // it moved aside for the tile that passed over the group before it
  await page.mouse.move(g2.x + 20, g2.y + g2.height - 10, { steps: 4 }); await page.mouse.up();
  check((await (await res).json()).ok, 'the server took the move');
  await page.setViewportSize({ width: W, height: 900 });
  await page.reload();
  check((await group.innerText()).includes('Films'), 'a tile can be dragged to the other widget, into an empty group');

  // narrower windows: nothing sticks out, nothing overlaps
  for (const w of [1100, 820]) {
    await page.setViewportSize({ width: w, height: 900 });
    check(await page.locator('.topuser').evaluate(e => e.getBoundingClientRect().right <= innerWidth), `at ${w} the whole top bar is in view`);
    check(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth) && !overlap(await rects()), `at ${w} nothing overlaps or sticks out`);
    await shot('saved-at-' + w);
  }
  await page.setViewportSize({ width: W, height: 900 });
  // More: lock, then unlock is in the bar itself; reset
  await page.goto(base + '/?edit=1'); await page.waitForSelector('.board.editing:not(.fit)');
  await page.getByRole('button', { name: 'More' }).click(); await shot('more');
  await page.getByRole('menuitem', { name: 'Lock layout' }).click();
  await page.getByRole('button', { name: 'Unlock layout' }).click();
  await page.getByRole('button', { name: 'More' }).click();
  await page.getByRole('menuitem', { name: 'Reset to automatic' }).click();
  await page.waitForURL(u => !u.search.includes('edit'));
  check(await page.locator('.board.fit:not(.exact)').count() === 1, 'Reset to automatic');
  await shot('reset');
  await done();
})();
