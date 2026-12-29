// No page needs sideways scrolling, and the main pages stay compact (Faith, 2026-12-22). Serve with:
//   UPDMON_BROWSER_INFO=/tmp/ly.txt UPDMON_BROWSER_SECS=300 go test ./internal/web -run ServeSystemsForBrowser &
//   node e2e/browser/layout.js /tmp/ly.txt docs/screenshots/layout
const { chromium } = require('playwright');
const fs = require('fs');
(async () => {
  const [, , infoFile, outDir] = process.argv;
  const [base, , ...cookies] = fs.readFileSync(infoFile, 'utf8').trim().split('\n');
  fs.mkdirSync(outDir, { recursive: true });
  const pages = { overview: '/', systems: '/systems', automation: '/automation', schedules: '/automation?view=schedules', jobs: '/automation?view=jobs',
    apps: '/apps', widgets: '/widgets', settings: '/settings', credentials: '/systems/credentials', backup: '/settings/backup', theme: '/settings/appearance', look: '/settings/appearance?s=layout', advanced: '/settings/appearance?s=advanced', alerts: '/settings/alerts', address: '/settings?s=address' };
  const browser = await chromium.launch();
  let failed = false;
  for (const W of [1440, 1100, 820, 390]) {
    const ctx = await browser.newContext({ viewport: { width: W, height: W < 600 ? 844 : 900 } });
    await ctx.addCookies(cookies.filter(Boolean).map(c => { const [name, ...v] = c.split('='); return { name, value: v.join('='), url: base }; }));
    const page = await ctx.newPage();
    for (const [name, url] of Object.entries(pages)) {
      await page.goto(base + url);
      const o = await page.evaluate(() => {
        const out = { page: document.documentElement.scrollWidth - innerWidth, wide: [], scrolls: [] };
        document.querySelectorAll('main *').forEach(e => {
          const r = e.getBoundingClientRect();
          if (r.width > 0 && r.right > innerWidth + 1 && !e.closest('[popover],.sr,.skip,details:not([open]) > :not(summary)')) out.wide.push(e.tagName + '.' + String(e.className).slice(0, 24));
        });
        document.querySelectorAll('main .scroll, main table').forEach(e => { if (e.closest('details:not([open]) > :not(summary)')) return; if (e.scrollWidth > e.clientWidth + 1) out.scrolls.push(e.className || e.tagName); });
        // a column that is hidden at this width hides its heading too
        const shown = r => [...r.cells].filter(c => c.getBoundingClientRect().width > 0).length;
        document.querySelectorAll('main .systbl').forEach(t => { const h = t.tHead.rows[0], b = t.tBodies[0].rows[0]; if (innerWidth > 640 && b && b.cells.length === h.cells.length && shown(h) !== shown(b)) out.wide.push('headings ' + shown(h) + ', cells ' + shown(b)); });
        return out;
      });
      if (o.page > 0 || o.wide.length || o.scrolls.length) { console.error(`${W} ${url}: ${JSON.stringify(o)}`); failed = true; }
      if (['overview', 'systems', 'automation'].includes(name) && (W === 1440 || W === 390)) {
        for (const th of ['light', 'dark', 'dev']) {
          await page.evaluate(x => { document.documentElement.dataset.theme = x; }, th);
          await page.screenshot({ path: `${outDir}/${name}-${th}-${W}.png`, fullPage: true });
        }
      }
    }
    if (W === 1440) {
      await page.goto(base + '/');
      const h = await page.evaluate(() => document.documentElement.scrollHeight);
      if (h > 2200) { console.error(`overview is ${h}px tall at 1440: blank blocks are back (the systems list is part of it now)`); failed = true; }
      // the table stays inside its card, whichever columns the width leaves room for
      await page.goto(base + '/systems');
      for (let w = 660; w <= 1720; w += 20) {
        await page.setViewportSize({ width: w, height: 900 });
        const over = await page.evaluate(() => { const t = document.querySelector('main .systbl'); return Math.round(t.getBoundingClientRect().right - t.closest('.tblcard').getBoundingClientRect().right); });
        if (over > 0) { console.error(`/systems at ${w}: the table is ${over}px wider than its card`); failed = true; }
      }
    }
    await ctx.close();
  }
  // signed out there is no menu beside the page, so the form belongs in the middle of the window
  const out = await browser.newPage({ viewport: { width: 2560, height: 900 } });
  await out.goto(base + '/login');
  const off = await out.locator('form.card').evaluate(f => { const r = f.getBoundingClientRect(); return Math.abs((r.left + r.right) / 2 - document.documentElement.clientWidth / 2); });
  if (off > 2) { console.error(`the sign-in form is ${off}px off the middle`); failed = true; }
  console.log(failed ? 'layout: FAILED' : 'layout ok');
  await browser.close();
  process.exit(failed ? 1 : 0);
})();
