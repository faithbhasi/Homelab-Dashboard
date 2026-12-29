// Browser check for the reorganised Settings (P8): per-card save, "Saved" toast, theme cards.
//   UPDMON_BROWSER_INFO=/tmp/st.txt UPDMON_BROWSER_SECS=60 go test ./internal/web -run 'ServeForBrowser$' &
//   node e2e/browser/settings.js /tmp/st.txt docs/screenshots/p8 [width]
const { chromium } = require('playwright');
const fs = require('fs');
(async () => {
  const [, , infoFile, outDir] = process.argv;
  const W = Number(process.argv[4] || 1440);
  const [base, , ...cookies] = fs.readFileSync(infoFile, 'utf8').trim().split('\n');
  fs.mkdirSync(outDir, { recursive: true });
  const browser = await chromium.launch();
  const ctx = await browser.newContext({ deviceScaleFactor: Number(process.env.SCALE || 1), reducedMotion: 'reduce', viewport: { width: W, height: W < 600 ? 844 : 900 } });
  await ctx.addCookies(cookies.filter(Boolean).map(c => { const [name, ...v] = c.split('='); return { name, value: v.join('='), url: base }; }));
  const page = await ctx.newPage();
  const errors = []; page.on('console', m => { if (m.type() === 'error') errors.push(m.text()); });
  let failed = false; const bad = m => { console.error(W + ': ' + m); failed = true; };
  const ap = '/settings/appearance';
  for (const [path, name] of [['/settings', 'general'], ['/settings?s=limits', 'limits'], ['/settings?s=address', 'address'], ['/settings?s=about', 'about'], ['/settings/alerts', 'alerts'],
    ['/settings/security', 'security'], ['/settings/security?s=activity', 'activity'], ['/settings/security?s=account', 'account'], ['/settings/audit', 'audit'], [ap, 'theme'], [ap + '?s=colours', 'colours'], [ap + '?s=layout', 'layout'],
    [ap + '?s=background', 'background'], [ap + '?s=name', 'name'], [ap + '?s=advanced', 'advanced'], ['/settings/backup', 'backup'], ['/systems/credentials', 'logins']]) {
    await page.goto(base + path);
    const o = await page.evaluate(() => ({ down: document.documentElement.scrollHeight - innerHeight, side: document.documentElement.scrollWidth - innerWidth }));
    if (o.side > 0) bad(`${name} is ${o.side}px too wide`);
    if (W >= 1440 && o.down > 0 && name !== 'logins') bad(`${name} scrolls: ${o.down}px too tall`);
    for (const th of ['dark', 'light', 'dev']) {
      await page.evaluate(t => { document.documentElement.dataset.theme = t; }, th);
      await page.screenshot({ path: `${outDir}/${name}-${th}-${W}.png`, fullPage: true });
    }
  }
  // the audit log: opening Today and a check shows what each system gave
  await page.goto(base + '/settings/audit');
  const at = page.url();
  await page.locator('.ad > summary').first().click();
  await page.waitForSelector('.alist li', { timeout: 5000 }).catch(() => bad('the day did not load'));
  await page.screenshot({ path: `${outDir}/audit-open-${W}.png`, fullPage: true });
  if (page.url() !== at) bad('opening a day changed the address');
  await page.fill('[name=keep_n]', '2'); await page.selectOption('[name=keep_unit]', 'years');
  await Promise.all([page.waitForNavigation(), page.click('.keepform button:text("Save")')]);
  if (await page.inputValue('[name=keep_n]') !== '2' || await page.inputValue('[name=keep_unit]') !== 'years') bad('how long the log is kept was not saved');
  // ticking an alert is kept
  await page.goto(base + '/settings/alerts');
  await page.setChecked('[name=on_signin]', true);
  await Promise.all([page.waitForNavigation(), page.click('form:has([name=on_signin]) button:text("Save")')]);
  if (!(await page.isChecked('[name=on_signin]')) || !(await page.isChecked('[name=on_updates]')) || await page.isChecked('[name=on_run]')) bad('the alert boxes were not kept');
  // saving one card shows a toast, which then goes away, without leaving the page
  await page.goto(base + '/settings?s=address');
  await page.fill('input[name=external_url]', 'https://lighthouse.example.net');
  await Promise.all([page.waitForNavigation(), page.click('form:has([name=external_url]) button:text("Save")')]);
  await page.waitForSelector('.toast', { timeout: 3000 }).catch(() => bad('no toast after saving'));
  if (!page.url().includes('s=address')) bad('saving left the sub-tab: ' + page.url());
  await page.waitForSelector('.toast', { state: 'detached', timeout: 8000 }).catch(() => bad('the toast did not go away'));
  // the preview follows the form, and nothing outside it changes before Save
  const prev = k => page.evaluate(x => document.querySelector('.lookprev').dataset[x], k);
  const css = (s, k) => page.evaluate(([a, b]) => getComputedStyle(document.querySelector(a))[b], [s, k]);
  await page.goto(base + ap);
  const page0 = await css('body', 'backgroundColor');
  await page.click('.thcard:has([value="look:terminal"])');
  if (await prev('theme') !== 'dev' || await prev('font') !== 'mono') bad('the preview did not take the look');
  if (await css('body', 'backgroundColor') !== page0) bad('the page changed before Save');
  await page.click('.thcard:has([value=light])');
  if (await prev('theme') !== 'light' || await css('.lookprev', 'backgroundColor') !== 'rgb(244, 246, 250)') bad('the light preview');
  await page.goto(base + ap + '?s=colours');
  await page.evaluate(() => { const i = document.querySelector('[name=acc_l_hex]'); i.value = '#ffee66'; i.dispatchEvent(new Event('input', { bubbles: true })); });
  if (!(await page.locator('[data-warn=l]').isVisible())) bad('no warning for pale yellow on light');
  await page.waitForFunction(() => getComputedStyle(document.querySelector('.lookprev .btn')).backgroundColor === 'rgb(255, 238, 102)', null, { timeout: 2000 }).catch(() => bad('the preview button colour'));
  await page.screenshot({ path: `${outDir}/colours-warning-${W}.png`, fullPage: true });
  await page.click('.onl .acc.violet');
  if (await page.locator('[data-warn=l]').isVisible()) bad('the warning stayed');
  await Promise.all([page.waitForNavigation(), page.click('.lookbtns button:text("Save")')]);
  if (await css('.lookbtns button[form]', 'backgroundColor') !== await css('.lookprev .btn', 'backgroundColor')) bad('the page and the preview differ after Save');
  await page.goto(base + ap + '?s=layout');
  await page.selectOption('[name=font]', 'atkinson');
  await page.waitForFunction(() => document.fonts.check('14px "LH Atkinson"'), null, { timeout: 5000 }).catch(() => bad('the font did not load'));
  for (const v of ['square', 'raised', 'l']) await page.click(`label:has(> input[value=${v}])`);
  await page.click('label:has(> [name=nav][value=rail])');
  await page.screenshot({ path: `${outDir}/layout-changed-${W}.png`, fullPage: true });
  if (await css('.lpcard', 'borderTopLeftRadius') !== '3px') bad('corners');
  await page.click('.lookbtns a:text("Cancel")');
  await page.waitForFunction(() => document.querySelector('[name=font]').value === 'system').catch(() => bad('Cancel kept the change'));
  await page.goto(base + ap + '?s=background');
  await page.click('label:has(> [value=picture])');
  const pic = await page.screenshot({ clip: { x: 0, y: 0, width: 300, height: 200 } });
  await page.setInputFiles('[name=bg]', { name: 'p.png', mimeType: 'image/png', buffer: pic });
  await page.waitForFunction(() => document.querySelector('.lpbg').style.backgroundImage.includes('data:image')).catch(() => bad('the picture is not previewed'));
  await page.locator('[name=dim]').fill('40'); await page.locator('[name=blur]').fill('6');
  await Promise.all([page.waitForNavigation(), page.click('.lookbtns button:text("Save")')]);
  await page.screenshot({ path: `${outDir}/background-picture-${W}.png` });
  if (!(await page.evaluate(() => getComputedStyle(document.body, '::before').backgroundImage)).includes('/board/img/bg')) bad('the picture is not on the page');
  await page.click('button:text("Reset to default")');
  await Promise.all([page.waitForNavigation(), page.click('#look-reset .bad')]);
  if ((await page.evaluate(() => getComputedStyle(document.body, '::before').content)) !== 'none') bad('reset kept the background');
  if (errors.length) bad('console errors ' + errors.join('|'));
  console.log(`${W}: settings ok`);
  await browser.close(); process.exit(failed ? 1 : 0);
})();
