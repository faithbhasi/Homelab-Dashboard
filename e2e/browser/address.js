// Only the four tabs and their sub-tabs may change the page address. This opens every link and every button that opens
// something, on every tab, and checks that you are still on a tab (the jump menu and links between tabs are fine). Links that open an app do so in a new browser tab.
const { chromium } = require('playwright');
const fs = require('fs');
(async () => {
  const [, , infoFile, outDir, w] = process.argv;
  const W = Number(w || 1440);
  const [base, , ...cookies] = fs.readFileSync(infoFile, 'utf8').trim().split('\n');
  fs.mkdirSync(outDir, { recursive: true });
  const browser = await chromium.launch();
  const ctx = await browser.newContext({ viewport: { width: W, height: W < 600 ? 844 : 900 }, reducedMotion: 'reduce' });
  await ctx.addCookies(cookies.filter(Boolean).map(c => { const [name, ...v] = c.split('='); return { name, value: v.join('='), url: base }; }));
  let failed = false, n = 0;
  const bad = m => { console.error(`${W}: ${m}`); failed = true; };
  // the tabs, the sub-tabs, and the skip link; sorting and filtering a list is a sub-tab of that list
  const isTab = u => /^\/(|systems|systems\/credentials|automation|settings|settings\/(alerts|security|audit|appearance|backup))$/.test(new URL(u).pathname);
  const TABS = '.rail, .tabs, .seg, .bottomnav, .skip, [aria-sort], .lookbtns';
  const pages = ['/', '/systems', '/systems/credentials', '/automation', '/automation?view=scripts', '/automation?view=jobs', '/settings', '/settings?s=about', '/settings/alerts',
    '/settings/security', '/settings/security?s=activity', '/settings/security?s=account', '/settings/audit', '/settings/appearance', '/settings/backup'];
  const menus = new Set(); // the jump menu is on every page: once is enough
  await Promise.all([0, 1, 2].map(async k => {
    for (const path of pages.filter((_, i) => i % 3 === k)) {
      const page = await ctx.newPage();
      await page.goto(base + path);
      // everything inside a closed menu is found too, and opened through its menu button
      const list = await page.evaluate(tabs => [...document.querySelectorAll('main a[href], header a[href], [popover] a[href], main button[type=button], main summary')].map((e, i) => {
        e.dataset.t = i;
        const m = e.closest('[popover]'), opener = m && document.querySelector(`[popovertarget="${m.id}"]`);
        if (e.closest(tabs) || e.target === '_blank' || e.hasAttribute('download') || (e.getAttribute('href') || '').startsWith('#') || e.disabled) return null;
        return { i, text: (e.textContent.trim() || e.getAttribute('aria-label') || '').slice(0, 40), href: e.getAttribute('href'), menu: m && m.id, reach: !m || !!opener };
      }).filter(x => x && x.reach), TABS);
      const seen = new Set();
      for (const x of list) {
        const key = (x.href || x.text).replace(/\d+/g, '#'), once = x.menu ? menus : seen;
        if (once.has(key) || (x.href && isTab(new URL(x.href, base)))) continue; once.add(key);
        await page.goto(base + path); await page.waitForTimeout(30);
        const at = page.url();
        const el = await page.evaluateHandle(([y, tabs]) => {
          const e = [...document.querySelectorAll('main a[href], header a[href], [popover] a[href], main button[type=button], main summary')][y.i];
          if (y.menu) { const o = [...document.querySelectorAll(`[popovertarget="${y.menu}"]`)].find(b => b.offsetParent); if (o) o.click(); else document.getElementById(y.menu).showPopover(); }
          return e;
        }, [x, TABS]);
        const e = el.asElement();
        if (!e || !(await e.isVisible())) continue;
        await e.click({ timeout: 2000 }).catch(() => {});
        await page.waitForTimeout(250);
        n++;
        if (page.url() !== at && !isTab(page.url())) bad(`${path}: "${x.text}" (${x.href || 'button'}) went to ${page.url().replace(base, '')}`);
      }
      await page.close();
    }
  }));
  if (n < 15) bad(`only ${n} things were opened`);
  console.log(`${W}: opened ${n} things`);
  await browser.close(); process.exit(failed ? 1 : 0);
})().catch(e => { console.error(e); process.exit(1); });
