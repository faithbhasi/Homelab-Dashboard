// Pages that are only a form or a task open in a popup over the page you are on (no extra pages). Serve with:
//   UPDMON_BROWSER_INFO=/tmp/sy.txt UPDMON_BROWSER_SECS=600 go test ./internal/web -run TestServeSystemsForBrowser &
//   NODE_PATH=$(npm root -g) node e2e/browser/popups.js /tmp/sy.txt docs/screenshots/popups [width]
const { chromium } = require('playwright');
const fs = require('fs');
(async () => {
  const [, , infoFile, outDir] = process.argv;
  const W = Number(process.argv[4] || 1440);
  const [base, , ...cookies] = fs.readFileSync(infoFile, 'utf8').trim().split('\n');
  fs.mkdirSync(outDir, { recursive: true });
  const browser = await chromium.launch();
  const ctx = await browser.newContext({ viewport: { width: W, height: W < 600 ? 844 : 900 }, deviceScaleFactor: Number(process.env.SCALE || 1) });
  await ctx.addCookies(cookies.filter(Boolean).map(c => { const [name, ...v] = c.split('='); return { name, value: v.join('='), url: base }; }));
  const page = await ctx.newPage();
  const errors = []; page.on('console', m => { if (m.type() === 'error' && !/status of 40[0-9]/.test(m.text())) errors.push(m.text()); });
  page.on('pageerror', e => errors.push(e.message));
  let failed = false; const bad = m => { console.error(W + ': ' + m); failed = true; };
  const dlg = page.locator('dialog.poplg[open]');
  async function opens(from, linkSel, what, shot, pre) {
    await page.goto(base + from);
    if (pre) await page.locator(pre).first().click();
    const before = page.url();
    await page.locator(linkSel + ':visible').first().click();
    await dlg.waitFor({ timeout: 5000 }).catch(() => bad(what + ': no popup'));
    if (page.url() !== before) bad(what + ': the page changed to ' + page.url());
    if (shot) await page.screenshot({ path: `${outDir}/${shot}-${W}.png` });
  }

  // Add: two menus, then one popup
  await page.goto(base + '/systems');
  for (const [first, kinds] of Object.entries({ Host: ['Proxmox VE', 'TrueNAS', 'Home Assistant', 'Linux'], VM: ['Home Assistant', 'Linux'], LXC: ['Linux'], Containers: ['Docker'] })) {
    await page.locator('button[popovertarget=addsys]').click();
    await page.locator('#addsys > button', { hasText: first }).click();
    const got = await page.locator('.dropmenu.sub:popover-open [role=menuitem]').allInnerTexts();
    if (got.join() !== kinds.join()) bad(first + ' offers ' + got);
    if (first === 'Host') await page.screenshot({ path: `${outDir}/add-menu-${W}.png` });
    await page.mouse.click(5, 300);
    if (await page.locator('.dropmenu:popover-open').count()) bad('a click outside left a menu open');
  }
  const add = async kind => {
    await page.locator('button[popovertarget=addsys]').click();
    await page.locator('#addsys > button', { hasText: 'Host' }).click();
    await page.locator('#add-host a', { hasText: kind }).click();
    await dlg.locator('input[name=name]').waitFor({ timeout: 5000 }).catch(() => bad('the form of ' + kind + ' did not open'));
  };
  await add('Proxmox VE');
  if (new URL(page.url()).pathname !== '/systems') bad('Add changed the page to ' + page.url());
  await page.screenshot({ path: `${outDir}/add-proxmox-${W}.png` });
  // a refusal stays in the popup, and what was typed is not lost by accident
  await dlg.locator('input[name=name]').fill('spare');
  await page.keyboard.press('Escape');
  await dlg.locator('.leave').waitFor({ timeout: 2000 }).catch(() => bad('Esc threw away what was typed without asking'));
  await page.screenshot({ path: `${outDir}/unsaved-${W}.png` });
  await dlg.locator('.leave button', { hasText: 'Keep' }).click();
  if (await dlg.locator('input[name=name]').inputValue() !== 'spare') bad('Keep editing lost the name');
  if (W > 641) {
    await page.mouse.click(8, 500);
    if (!(await dlg.locator('.leave').count())) bad('a click outside threw away what was typed');
  } else await dlg.locator('button.icon').first().click();
  await dlg.locator('.leave button', { hasText: 'Close' }).click();
  if (await dlg.count()) bad('Close did not close');
  await add('Linux');
  if (W > 641) { await page.mouse.click(8, 500); if (await dlg.count()) bad('a click outside did not close an untouched form'); } else await page.keyboard.press('Escape');

  // Docker: the SSH user is asked when adding, and the update login follows in the same popup
  await page.goto(base + '/systems/new?kind=docker'); await page.screenshot({ path: `${outDir}/add-docker-${W}.png`, fullPage: true });
  await page.goto(base + '/systems');
  await page.locator('button[popovertarget=addsys]').click();
  await page.locator('#addsys > button', { hasText: 'Containers' }).click();
  await page.locator('.dropmenu.sub:popover-open a', { hasText: 'Docker' }).click();
  await dlg.locator('input[name=ssh_user]').waitFor({ timeout: 5000 }).catch(() => bad('adding Docker has no SSH user'));
  await dlg.locator('input[name=name]').fill('spare-docker');
  await dlg.locator('input[name=url]').fill('127.0.0.2');
  await dlg.locator('input[name=host_addr]').fill('192.0.2.77');
  await dlg.locator('input[name=ssh_user]').fill('guest');
  await dlg.locator('button[value=save]').click();
  const again = dlg.locator('button', { hasText: 'Save and test connection' });
  await again.waitFor({ timeout: 15000 }).catch(() => bad('Look for containers did not answer'));
  if (!(await dlg.locator('#cr-login').count())) { if (await dlg.locator('input[name=ssh_user]').inputValue() !== 'guest') bad('the list of containers lost the SSH user'); await again.click(); }
  await dlg.locator('#cr-login').waitFor({ timeout: 15000 }).catch(() => bad('no update login after saving'));
  if (await dlg.locator('input[name=url]').inputValue() !== 'http://127.0.0.2:2375') bad('the address was not completed');
  if (await dlg.locator('section input[name=ssh_user]').inputValue() !== 'guest') bad('the update login lost the SSH user');
  await dlg.locator('#cr-login').scrollIntoViewIfNeeded();
  await page.screenshot({ path: `${outDir}/added-docker-${W}.png` });
  await page.goto(base + '/systems');

  // Remove asks first, in the popup, then the row is gone and a toast says so, on the same page
  await page.evaluate(() => { window.stay = 1; });
  const row = page.locator('.systbl tr', { has: page.locator('.nmt', { hasText: 'pve1' }) });
  await row.locator('button.more').click();
  await page.locator('.rowmenu:popover-open a', { hasText: 'Remove' }).click();
  await dlg.locator('text=/stops watching/').waitFor({ timeout: 5000 }).catch(() => bad('Remove does not ask first'));
  await page.screenshot({ path: `${outDir}/remove-system-${W}.png` });
  await dlg.locator('a, button', { hasText: 'Cancel' }).first().click();
  if (await dlg.count()) bad('Cancel did not close the question');
  if (!(await row.count())) bad('Cancel removed the system');

  // The details popup edits the system in place: address, port and logins, and saving stays in the popup
  await page.goto(base + '/systems');
  const pve = page.locator('.systbl tr', { has: page.locator('.nmt', { hasText: 'pve1' }) }).first();
  await pve.locator('button.more').click();
  await page.locator('.rowmenu:popover-open a', { hasText: 'Details' }).click();
  const edit = dlg.locator('details.edit').first();
  await edit.waitFor({ timeout: 5000 }).catch(() => bad('Details has nothing to edit'));
  await page.screenshot({ path: `${outDir}/details-${W}.png` });
  await edit.locator('summary').first().click();
  if (await edit.locator('input[name=url]').inputValue() !== 'https://pve.invalid:8006') bad('Details does not show the address and port to edit');
  await page.screenshot({ path: `${outDir}/details-edit-${W}.png` });
  await dlg.locator('details.edit').nth(1).locator('summary').first().click();
  if (!(await dlg.locator('details.edit input[name=addr]').isVisible())) bad('Details does not offer the update login');
  await dlg.locator('details.edit').nth(1).scrollIntoViewIfNeeded();
  await page.screenshot({ path: `${outDir}/details-login-${W}.png` });
  await edit.locator('input[name=name]').fill('pve1 (rack)');
  for (const [k, v] of [['node', 'pve1'], ['token_id', 'watch@pve!lh'], ['secret', 'made-up']]) await edit.locator(`input[name=${k}]`).fill(v);
  await edit.locator('button[value=save]').click();
  await dlg.locator('text=/Saved/').first().waitFor({ timeout: 9000 }).catch(() => bad('saving in Details did not answer in the popup'));
  if (new URL(page.url()).pathname !== '/systems') bad('saving in Details changed the page');

  // Forget is asked too
  await page.goto(base + '/systems/credentials');
  await page.locator('.credtbl a', { hasText: 'Change' }).first().click();
  await dlg.waitFor({ timeout: 5000 }).catch(() => bad('Change: no popup'));
  await page.screenshot({ path: `${outDir}/change-credential-${W}.png` });
  await page.keyboard.press('Escape');

  // A job's log and rotating a credential
  await page.goto(base + '/automation?view=jobs');
  const jl = page.locator('a[href^="/jobs/"]:visible').first();
  if (await jl.count()) {
    await jl.click(); await dlg.waitFor({ timeout: 5000 }).catch(() => bad('job log: no popup'));
    if (!/^\/automation/.test(new URL(page.url()).pathname)) bad('job log changed the page to ' + page.url());
    await page.screenshot({ path: `${outDir}/job-${W}.png` }); await page.keyboard.press('Escape');
  } else console.log('no job in this world, job popup not clicked');

  // Customise → Apps and bookmarks, Widgets (a phone has no Customise button, as in the mockup)
  for (const [path, name] of W < 600 ? [] : [['/apps', 'Apps and bookmarks'], ['/widgets', 'Widgets']]) {
    await page.goto(base + '/');
    await page.getByRole('button', { name: 'Customise' }).first().click().catch(() => {});
    const link = page.locator(`#editmenu a[href^="${path}"], .dropmenu a[href^="${path}"]`).first();
    if (!(await link.count())) { bad('Customise has no link to ' + name); continue; }
    await link.click();
    await dlg.waitFor({ timeout: 5000 }).catch(() => bad(name + ': no popup'));
    if (new URL(page.url()).pathname !== '/') bad(name + ': the page changed to ' + page.url());
    await page.screenshot({ path: `${outDir}/${path.slice(1)}-${W}.png` });
    // moving one keeps the popup open, with the same button ready for the next step
    const down = dlg.locator('button[value^="down:"]:not(:disabled)').first();
    if (await down.count()) {
      const v = await down.getAttribute('value'), at = () => dlg.locator('button[value^="down:"]').evaluateAll((l, v) => l.findIndex(b => b.value === v), v);
      const n = await dlg.locator('button[value^="down:"]').count();
      for (let i = 1; i < Math.min(n, 3); i++) {
        await dlg.locator(`button[value="${v}"]`).click();
        await page.waitForFunction(([v, i]) => [...document.querySelectorAll('dialog[open] button[value^="down:"]')].findIndex(b => b.value === v) === i, [v, i], { timeout: 4000 }).catch(() => bad(`${name}: the popup closed or nothing moved at step ${i}`));
        if (!(await dlg.isVisible())) break;
        const f = await page.evaluate(() => document.activeElement.value || document.activeElement.tagName);
        if (!f.endsWith(v.slice(4))) bad(name + ': the focus left the moved row: ' + f);
      }
    } else if (path === '/widgets') bad('no widget to move');
    await page.keyboard.press('Escape');
  }
  // the theme button returns to the page you are on, also after a tab change without a page load
  await page.goto(base + '/');
  await page.locator('a[href="/systems"]:visible').first().click(); await page.waitForURL(/\/systems$/);
  await page.waitForFunction(() => document.querySelector('.systbl'));
  await Promise.all([page.waitForNavigation(), page.locator('.themeform button').first().evaluate(b => b.click())]);
  if (new URL(page.url()).pathname !== '/systems') bad('changing the theme went to ' + page.url());
  for (const th of ['light', 'dark', 'dev']) {
    await page.goto(base + '/automation');
    await page.evaluate(t => { document.documentElement.dataset.theme = t; }, th);
    await page.click('[popovertarget=newauto]'); await page.click('#newauto a');
    await dlg.waitFor();
    await page.screenshot({ path: `${outDir}/new-automation-${th}-${W}.png` });
    await page.keyboard.press('Escape');
  }
  if (errors.length) bad('errors ' + errors.join('|'));
  console.log(`${W}: popups ok`);
  await browser.close(); process.exit(failed ? 1 : 0);
})();
