// The Systems page and its two tabs, the shared table on the Overview, the menus, and changing tabs without a reload.
//   e2e/browser/run.sh /tmp/shots systems
const { chromium } = require('playwright');
const fs = require('fs');
(async () => {
  const [, , infoFile, outDir] = process.argv;
  const W = Number(process.argv[4] || 1440), phone = W < 641;
  const [base, , ...cookies] = fs.readFileSync(infoFile, 'utf8').trim().split('\n');
  fs.mkdirSync(outDir, { recursive: true });
  const browser = await chromium.launch();
  const ctx = await browser.newContext({ viewport: { width: W, height: phone ? 844 : 900 }, hasTouch: phone, deviceScaleFactor: Number(process.env.SCALE || 1) });
  await ctx.addCookies(cookies.filter(Boolean).map(c => { const [name, ...v] = c.split('='); return { name, value: v.join('='), url: base }; }));
  const page = await ctx.newPage();
  const errors = []; page.on('console', m => { if (m.type() === 'error' && !/status of 40[0-9]/.test(m.text())) errors.push(m.text()); });
  page.on('pageerror', e => errors.push(e.message));
  let failed = false; const bad = m => { console.error(W + ': ' + m); failed = true; };
  const is = (ok, m) => { if (!ok) bad(m); };
  const shot = (n, full) => page.screenshot({ path: `${outDir}/${n}-${W}.png`, fullPage: !!full });
  const names = () => page.locator('.systbl tbody tr:visible .nmt').allInnerTexts();
  const until = async (f, m) => { for (let i = 0; i < 50; i++) { if (await f()) return; await page.waitForTimeout(100); } bad(m); };
  const dlg = page.locator('dialog.poplg[open]');
  const wide = async m => is(!(await page.evaluate(() => document.documentElement.scrollWidth > innerWidth)), m + ' scrolls sideways');

  await page.goto(base + '/systems');
  await wide('Systems');
  if (!phone) for (const h of ['Name', 'Status', 'Host', 'CPU', 'RAM', 'Disk', 'Updates', 'Last patched']) is(await page.locator('.systbl th', { hasText: h }).first().isVisible(), 'missing column ' + h);
  await shot('suggest');
  // the Docker host has the address of a VM: say yes, and it moves under it without a page load
  await page.evaluate(() => { window.stay = 1; });
  is((await page.locator('form.ask').count()) === 1, 'no question about where Docker-VM runs');
  await page.locator('form.ask button').first().click();
  await until(async () => (await page.locator('.systbl tr.d2 .nmt', { hasText: 'Docker-VM' }).count()) === 1, 'Docker-VM did not move under its VM');
  is((await page.locator('.systbl tr.d3').count()) === 5, 'the containers are not under Docker-VM');
  is(await page.evaluate(() => window.stay === 1), 'answering loaded the whole page again');
  await page.locator('.toast').waitFor({ state: 'detached', timeout: 6000 }).catch(() => {});
  await shot('systems', true);

  // fold and unfold, remembered after a reload
  const all = (await names()).length;
  await page.locator('tr', { hasText: 'Docker-VM' }).locator('button.tw').click();
  is((await names()).length === all - 5, 'folding Docker-VM should hide 5 rows');
  await page.reload();
  is((await names()).length === all - 5, 'the fold was not remembered');
  await page.locator('tr', { hasText: 'Docker-VM' }).locator('button.tw').click();

  // sort by a click, filter from the arrow, clear
  await page.evaluate(() => { window.stay = 1; });
  await page.locator('#hs-updates').click();
  await until(async () => (await page.locator('th[aria-sort=descending] #hs-updates').count()) === 1, 'sorting by updates did not work');
  await page.locator('[popovertarget=hm-updates]').click();
  await shot('column-menu');
  await page.locator('#hm-updates a', { hasText: 'Available' }).click();
  await until(async () => (await names()).includes('web') && !(await names()).includes('db'), 'the filter did not work: ' + await names());
  is(await page.locator('th.on', { hasText: 'Updates' }).count(), 'the filtered column is not marked');
  await page.locator('[popovertarget=hm-updates]').click();
  await page.locator('#hm-updates a', { hasText: 'Clear' }).click();
  await until(async () => (await names()).length === all, 'Clear did not bring every row back');
  await page.locator('#hs-name').click();
  await until(async () => (await page.locator('th[aria-sort=ascending] #hs-name').count()) === 1, 'sorting by name did not work');
  is(await page.evaluate(() => window.stay === 1), 'sorting loaded the whole page again');

  // the row menu, by mouse and by keyboard
  const web = page.locator('.systbl tr', { has: page.locator('.nmt', { hasText: /^web$/ }) });
  await web.locator('button.more').click();
  const menu = page.locator('.rowmenu:popover-open');
  const items = (await menu.locator('[role=menuitem]').allInnerTexts()).map(s => s.trim());
  for (const x of ['Update', 'Credentials', 'Restart', 'Stop', 'Edit', 'Details']) is(items.includes(x), 'the row menu lacks ' + x + ': ' + items);
  // it is put in place just after it opens
  if (!phone) await until(async () => {
    const mb = await menu.boundingBox(), bb = await web.locator('button.more').boundingBox();
    return Math.abs(mb.x + mb.width - bb.x - bb.width) < 12 && (mb.y >= bb.y || mb.y + mb.height <= bb.y + 1);
  }, 'the row menu is not next to its button');
  const mb = await menu.boundingBox();
  is(mb.x >= 0 && mb.x + mb.width <= W && mb.y >= 0, 'the row menu leaves the screen');
  await until(async () => page.evaluate(() => !!document.activeElement.closest('.rowmenu')), 'the open menu does not take the focus');
  await page.keyboard.press('ArrowDown');
  is(await page.evaluate(() => document.activeElement.textContent.trim()) === 'Credentials', 'the arrow keys do not move through the menu');
  await shot('row-menu');
  await page.keyboard.press('Escape');
  is(!(await menu.count()), 'Esc did not close the row menu');
  is(await page.evaluate(() => document.activeElement.classList.contains('more')), 'the focus did not go back to the button');

  // details, then restart asks for the codes and keeps what was typed when they are wrong
  await web.locator('.nmt').click();
  await dlg.locator('dl.facts').waitFor({ timeout: 5000 }).catch(() => bad('no details'));
  is(/Last patched/.test(await dlg.innerText()), 'the details lack Last patched');
  await shot('details');
  if (phone) { const r = await dlg.boundingBox(); is(r.x === 0 && r.width === W && Math.abs(r.y + r.height - 844) < 2, 'on a phone a popup is as wide as the screen and at its bottom edge: ' + JSON.stringify(r)); }
  await page.keyboard.press('Escape');
  is(!(await dlg.count()), 'Esc did not close the details');
  await web.locator('button.more').click();
  await menu.locator('a', { hasText: 'Restart' }).click();
  await dlg.locator('input[name=lh_code]').waitFor({ timeout: 5000 }).catch(() => bad('Restart does not ask for the code'));
  await dlg.locator('input[name=lh_password]').fill('wrong');
  await dlg.locator('input[name=lh_code]').fill('000000');
  await dlg.locator('form button:not([type=button])').last().click();
  await until(async () => /wrong|not right|incorrect|did not/i.test(await dlg.innerText()), 'a wrong code was not refused in the popup');
  await page.keyboard.press('Escape');
  if (await dlg.locator('.leave').count()) await dlg.locator('.leave button', { hasText: 'Close' }).click();

  // one button per container: Stop while it runs, Start while it does not, and it turns around after a start
  const db = page.locator('.systbl tr', { has: page.locator('.nmt', { hasText: /^db$/ }) });
  is((await web.locator('a.pow').innerText()) === 'Stop' && await web.locator('a.pow').isVisible(), 'a running container has no Stop button');
  is((await db.locator('a.pow').innerText()) === 'Start' && await db.locator('a.pow').isVisible(), 'a stopped container has no Start button');
  const col = r => r.locator('a.pow').evaluate(e => getComputedStyle(e).color);
  is(await col(web) !== await col(db), 'Start and Stop have the same colour');
  await wide('Systems with its buttons');
  await shot('startstop');
  await db.locator('a.pow').click();
  await dlg.locator('button', { hasText: 'Start db' }).click();
  await until(async () => (await db.locator('a.pow').innerText()) === 'Stop', 'the button did not turn into Stop after a start');

  // the tabs change without a page load, and Back works
  await page.evaluate(() => { window.stay = 1; });
  await page.locator('.setnav a', { hasText: 'Credentials' }).click();
  await until(async () => new URL(page.url()).pathname === '/systems/credentials' && await page.locator('.credtbl').count(), 'the Credentials tab did not open');
  await wide('Credentials');
  await shot('credentials', true);
  await page.locator('.credtbl tr', { hasText: 'Docker-VM' }).locator('button', { hasText: 'Test' }).click();
  await until(async () => /Works|failed|could not/i.test(await page.locator('.credtbl').innerText()), 'Test shows no result');
  await page.locator('.rail a[href="/automation"]').click();
  await until(async () => new URL(page.url()).pathname === '/automation' && await page.locator('.rail a[href="/automation"][aria-current]').count(), 'Automation did not open');
  await page.locator('.rail a[href="/settings"]').click();
  await until(async () => /Settings/.test(await page.locator('.topbar h1').innerText()), 'Settings did not open');
  await page.goBack(); await until(async () => /Automation/.test(await page.locator('.topbar h1').innerText()), 'Back did not return to Automation');
  await page.goBack(); await until(async () => await page.locator('.credtbl').count(), 'Back did not return to Credentials');
  await page.goForward(); await until(async () => /Automation/.test(await page.locator('.topbar h1').innerText()), 'Forward did not work');
  is(await page.evaluate(() => window.stay === 1), 'changing tabs loaded the whole page again');
  await page.reload(); is(/Automation/.test(await page.locator('.topbar h1').innerText()), 'a reload left the tab');

  // the menus of the top bar open under their button
  await page.locator('button.find').click();
  await page.keyboard.type('dock');
  await shot('search');
  is(await page.locator('#jump a:visible').count() === 1, 'the search does not narrow the list');
  await page.keyboard.press('Enter');
  await dlg.locator('dl.facts').waitFor({ timeout: 5000 }).catch(() => bad('Enter in the search did not open Docker-VM'));
  await page.keyboard.press('Escape');
  await page.locator('button.avatar').click();
  is(/Signed in as/.test(await page.locator('#usermenu').innerText()) && await page.locator('#usermenu', { hasText: 'Sign out' }).count(), 'the user menu lacks the name or Sign out');
  await shot('user-menu');
  await page.keyboard.press('Escape');

  // the table on the Overview: the same columns, sorting only
  await page.locator('.rail nav a[href="/"]').click();
  await until(async () => await page.locator('.systbl').count(), 'no systems table on the Overview');
  is(!(await page.locator('.systbl .more, .systbl .hm').count()), 'the table on the Overview must only sort');
  await page.locator('#hs-sl_name').click();
  await until(async () => /sl_sort=name/.test(page.url()), 'the Overview table does not sort');
  await wide('Overview');
  await shot('overview', true);

  await page.goto(base + '/systems');
  for (const th of ['dark', 'dev', 'light']) {
    await page.evaluate(t => { document.documentElement.dataset.theme = t; }, th);
    await page.waitForTimeout(400); // colours fade
    await shot('systems-' + th, true);
  }
  // a long name gives way before a button leaves the screen
  const sys = await page.locator('.systbl tr.host a[href$="/power/reboot"]').first().getAttribute('href');
  for (const p of ['/', '/systems', '/automation?view=schedules', sys, sys.replace('power/reboot', 'updates'), sys.replace('power/reboot', 'delete')]) {
    await page.goto(base + p);
    const out = await page.evaluate(() => {
      const long = 'immich_machine_learning_production_backup_server_number_two', w = document.createTreeWalker(document.querySelector('main'), NodeFilter.SHOW_TEXT), all = [];
      while (w.nextNode()) all.push(w.currentNode);
      for (const n of all) if (/\S/.test(n.textContent) && !n.parentElement.closest('.hcard,[popover]')) {
        if (n.parentElement.closest('.nmt, h2, td b')) n.textContent = long;
        else n.textContent = n.textContent.replace(/Docker-VM|pve1/g, long);
      }
      return [...document.querySelectorAll('main button, main a.btn, main h2')].filter(e => e.checkVisibility() && !e.closest('.setnav,[popover]') && (e.getBoundingClientRect().right > (e.closest('.card') ? e.closest('.card').getBoundingClientRect().right : innerWidth) + 1 || e.scrollWidth > e.clientWidth + 2)).map(e => e.textContent.trim().slice(0, 30));
    });
    is(!out.length, 'a long name does not fit on ' + p + ': ' + out);
    await shot('long-' + p.replace(/\W+/g, '-'));
  }
  if (errors.length) bad('console errors ' + errors.join('|'));
  console.log(`${W}: systems ${failed ? 'FAILED' : 'ok'}`);
  await browser.close(); process.exit(failed ? 1 : 0);
})().catch(e => { console.error(e.message); process.exit(1); });
