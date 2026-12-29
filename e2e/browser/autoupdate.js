// Automatic updates and Home Assistant: the settings, the details popup and the update dialog ask for a token, never for SSH.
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
  const bad = m => { console.error(W + ': ' + m); failed = true; };
  page.on('console', m => { if (m.type() === 'error') bad('console: ' + m.text()); });
  const shot = n => page.screenshot({ path: `${outDir}/${n}-${W}.png`, fullPage: true });
  const wide = async n => { if (await page.evaluate(() => document.documentElement.scrollWidth > innerWidth)) bad(n + ' scrolls sideways'); };

  page.setDefaultTimeout(8000);
  await page.goto(base + '/systems/new?kind=homeassistant');
  await page.fill('main [name=name]', 'Home');
  await page.fill('main [name=url]', 'http://192.0.2.40:8123');
  await page.fill('main [name=secret]', 'made-up-check-token');
  await page.click('main form button:has-text("Save")');
  await page.waitForLoadState('load');
  await page.goto(base + '/systems');
  const id = await page.evaluate(() => { const a = [...document.querySelectorAll('a[href^="/systems/"]')].map(x => [x.textContent, x.getAttribute('href')]); const m = a.find(x => /^\s*Home\s*$/.test(x[0])); return m && m[1].match(/\d+/)[0]; });
  if (!id) { bad('the new system is not in the list'); process.exit(1); }

  await page.goto(base + '/systems/' + id + '/updates');
  const lock = page.locator('form[action$="/lock"] button');
  if (await lock.count() && /Locked to Notify only/.test(await page.innerText('main'))) { await lock.first().click(); await page.waitForLoadState('load'); }
  let t = await page.innerText('main');
  if (/SSH|sudo|helper/i.test(t)) bad('Home Assistant settings talk about SSH');
  if (!/As soon as one is found/.test(t) || !/Update token/.test(t)) bad('Home Assistant settings lack the token or the choice');
  if (await page.locator('.w-weekly').isVisible() || await page.locator('.w-once').isVisible()) bad('days and times show while "as soon as" is chosen');
  await page.check('[name=when][value=weekly]');
  if (!(await page.locator('.w-weekly').isVisible())) bad('no days for every week');
  await shot('ha-weekly');
  await page.check('[name=when][value=found]');
  await wide('home assistant settings'); await shot('ha-settings');

  await page.goto(base + '/systems');
  await page.locator('.systbl tr', { has: page.locator('.nmt', { hasText: /^Home$/ }) }).first().locator('button.more').click();
  await page.locator('.rowmenu:popover-open a', { hasText: 'Details' }).click();
  await page.waitForSelector('.popbody details.edit', { timeout: 5000 }); // .popbody itself is there while it loads
  for (const s of await page.locator('.popbody details.edit > summary').all()) await s.click();
  t = await page.innerText('.popbody');
  if (!/Updates itself/.test(t) || !/Update token/.test(t) || /SSH/.test(t)) bad('details popup: ' + t.slice(0, 300));
  await shot('ha-details');

  await page.goto(base + '/systems/' + id + '/credentials');
  if (!(await page.locator('button[value=login-same]').isVisible())) bad('no button to use the check token for updates');
  await wide('ha credentials'); await shot('ha-credentials');

  await page.goto(base + '/updates/start?sel=' + id);
  t = await page.innerText('main');
  if (!/Update token/.test(t) || /SSH/.test(t)) bad('the update dialog must ask for the token only');
  await wide('update dialog'); await shot('ha-dialog');

  // a Docker host has the "every container" box
  await page.goto(base + '/systems');
  const docker = await page.evaluate(async () => { for (const i of [1, 2, 3, 4]) { const r = await fetch('/systems/' + i + '/updates'); if (r.ok && (await r.text()).includes('name="all"')) return i; } });
  if (!docker) bad('no Docker host offers every container');
  else { await page.goto(base + '/systems/' + docker + '/updates#auto'); await wide('docker settings'); await shot('docker-settings'); }
  console.log(W + ': automatic updates ok');
  await browser.close();
  process.exit(failed ? 1 : 0);
})();
