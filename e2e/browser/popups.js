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
  const ctx = await browser.newContext({ viewport: { width: W, height: W < 600 ? 844 : 900 } });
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

  // New automation: every step inside the popup, with no big gap above the first question
  await opens('/automation', 'a.newbtn', 'New automation', 'new-automation');
  await dlg.locator('h3', { hasText: 'What do you want to automate?' }).waitFor({ timeout: 3000 }).catch(() => bad('the first question is missing'));
  const gap = await page.evaluate(() => {
    const d = document.querySelector('dialog.poplg'), h = d.querySelector('header'), c = d.querySelector('.popbody').firstElementChild;
    return Math.round(c.getBoundingClientRect().top - h.getBoundingClientRect().bottom);
  });
  if (gap > 60) bad('a big gap above the first question: ' + gap + 'px');
  await dlg.locator('input[name=what][value=update]').check();
  await dlg.locator('button', { hasText: 'Next' }).click();
  await dlg.locator('.steps li[aria-current=step]').filter({ hasText: /where|system/i }).waitFor({ timeout: 5000 }).catch(() => bad('the next step did not show in the popup'));
  if (!(await dlg.count())) bad('the popup closed between steps');
  await dlg.locator('a', { hasText: 'Cancel' }).first().click().catch(() => {});
  await page.keyboard.press('Escape');
  if (await page.locator('dialog.poplg[open]').count()) bad('Cancel/Escape did not close the popup');

  // add and edit a system
  await opens('/systems', '#addsys a[href^="/systems/new"]', 'Add system', 'add-system', 'button[popovertarget=addsys]');
  if (!(await dlg.locator('form').count())) bad('Add system shows no form');
  await page.keyboard.press('Escape');
  await opens('/systems', 'a[href="/systems/1"]', 'Edit system', 'edit-system').catch(() => {});
  await page.keyboard.press('Escape');

  // Customise → Apps, Bookmarks, Widgets
  for (const [path, name] of [['/apps', 'Apps'], ['/bookmarks', 'Bookmarks'], ['/widgets', 'Widgets']]) {
    await page.goto(base + '/');
    await page.getByRole('button', { name: 'Customise' }).first().click().catch(() => {});
    const link = page.locator(`#editmenu a[href^="${path}"], .dropmenu a[href^="${path}"]`).first();
    if (!(await link.count())) { bad('Customise has no link to ' + name); continue; }
    await link.click();
    await dlg.waitFor({ timeout: 5000 }).catch(() => bad(name + ': no popup'));
    if (new URL(page.url()).pathname !== '/') bad(name + ': the page changed to ' + page.url());
    await page.screenshot({ path: `${outDir}/${name.toLowerCase()}-${W}.png` });
    await page.keyboard.press('Escape');
  }
  for (const th of ['light', 'dark', 'dev']) {
    await page.goto(base + '/automation');
    await page.evaluate(t => { document.documentElement.dataset.theme = t; }, th);
    await page.locator('a.newbtn').click();
    await dlg.waitFor();
    await page.screenshot({ path: `${outDir}/new-automation-${th}-${W}.png` });
    await page.keyboard.press('Escape');
  }
  if (errors.length) bad('errors ' + errors.join('|'));
  console.log(`${W}: popups ok`);
  await browser.close(); process.exit(failed ? 1 : 0);
})();
