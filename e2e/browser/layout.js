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
    apps: '/apps', edit: '/?edit=1', settings: '/settings', credentials: '/systems/credentials', backup: '/settings/backup', theme: '/settings/appearance', look: '/settings/appearance?s=layout', advanced: '/settings/appearance?s=advanced', alerts: '/settings/alerts', address: '/settings?s=address' };
  const browser = await chromium.launch();
  let failed = false;
  for (const W of [1440, 1100, 820, 390]) {
    const ctx = await browser.newContext({ viewport: { width: W, height: W < 600 ? 844 : 900 } });
    await ctx.addCookies(cookies.filter(Boolean).map(c => { const [name, ...v] = c.split('='); return { name, value: v.join('='), url: base }; }));
    const page = await ctx.newPage();
    if (W === 1440) { // tables that are not on the board of a new install
      await page.goto(base + '/');
      await page.evaluate(async () => { for (const type of ['containers', 'guests']) await fetch('/board/add', { method: 'POST', body: new URLSearchParams({ csrf: document.querySelector('input[name=csrf]').value, type }) }); });
    }
    for (const [name, url] of Object.entries(pages)) {
      await page.goto(base + url);
      const o = await page.evaluate(() => {
        const out = { page: document.documentElement.scrollWidth - innerWidth, wide: [], scrolls: [] };
        document.querySelectorAll('main *').forEach(e => {
          const r = e.getBoundingClientRect();
          if (r.width > 0 && r.right > innerWidth + 1 && !e.closest('.res,[popover],.sr,.skip,details:not([open]) > :not(summary)')) out.wide.push(e.tagName + '.' + String(e.className).slice(0, 24));
        });
        document.querySelectorAll('main .scroll, main table').forEach(e => { if (e.closest('details:not([open]) > :not(summary)')) return; if (e.scrollWidth > e.clientWidth + 1) out.scrolls.push(e.className || e.tagName); });
        // a column that is hidden at this width hides its heading too
        const shown = r => [...r.cells].filter(c => c.getBoundingClientRect().width > 0).length;
        document.querySelectorAll('main .systbl').forEach(t => { const h = t.tHead.rows[0], b = t.tBodies[0].rows[0]; if (innerWidth > 640 && b && b.cells.length === h.cells.length && shown(h) !== shown(b)) out.wide.push('headings ' + shown(h) + ', cells ' + shown(b)); });
        return out;
      });
      // neighbouring columns do not run into each other: numbers end where the text beside them starts, so that pair needs more room
      o.close = await page.evaluate(() => { const out = [];
        const box = c => { let l = 1e9, r = -1e9; const add = q => { if (q.width > 1 && q.height > 1) { l = Math.min(l, q.left); r = Math.max(r, q.right); } }, skip = '[popover],.hcard,.vh,.sr,option';
          for (const w = document.createTreeWalker(c, NodeFilter.SHOW_TEXT); w.nextNode();) { const n = w.currentNode; if (!n.data.trim() || n.parentElement.closest('.nmt,' + skip)) continue; const g = document.createRange(); g.selectNodeContents(n); [...g.getClientRects()].forEach(add); }
          c.querySelectorAll('button,.btn,input,select,.dot,.lt,.pill,.nmt').forEach(e => e.closest(skip) || add(e.getBoundingClientRect())); return l > r ? null : { l, r }; };
        document.querySelectorAll('main table').forEach(t => { if (!t.tHead || getComputedStyle(t).display !== 'table' || !t.getBoundingClientRect().width) return;
          const rows = [t.tHead.rows[0], ...[...t.tBodies].flatMap(b => [...b.rows]).filter(r => r.cells.length === t.tHead.rows[0].cells.length)], cols = [...rows[0].cells].map((_, i) => i).filter(i => rows[0].cells[i].getBoundingClientRect().width);
          if (!cols.length) return;
          const edge = getComputedStyle(rows[rows.length - 1].cells[cols[0]]).paddingLeft; if (parseFloat(edge) < 5) out.push(t.className + ': the first column touches the edge');
          for (let k = 1; k < cols.length; k++) { const a = rows.map(r => box(r.cells[cols[k - 1]])).filter(Boolean), b = rows.map(r => box(r.cells[cols[k]])).filter(Boolean); if (!a.length || !b.length) continue;
            const gap = Math.min(...b.map(x => x.l)) - Math.max(...a.map(x => x.r)), al = i => getComputedStyle(rows[rows.length - 1].cells[i]).textAlign, need = al(cols[k - 1]) === 'right' && al(cols[k]) !== 'right' ? 18 : 9;
            if (gap < need) out.push(`${t.className}: ${rows[0].cells[cols[k - 1]].innerText.trim()} and ${rows[0].cells[cols[k]].innerText.trim()} are ${Math.round(gap)}px apart`); } });
        return out; });
      // buttons and fields side by side have one height and one line
      o.uneven = await page.evaluate(() => { const by = new Map(), out = [];
        document.querySelectorAll('main :is(button,.btn,select,input:not([type=checkbox],[type=radio],[type=hidden],[type=file])),.topact :is(button,.btn):not(.avatar)').forEach(e => { const r = e.getBoundingClientRect(); if (r.width > 1 && !e.closest('[popover],.sr,.vh,details:not([open]) > :not(summary)')) by.set(e.parentElement, [...(by.get(e.parentElement) || []), r]); });
        by.forEach((l, p) => l.forEach((b, i) => { const a = l[i - 1]; if (a && a.right <= b.left + 1 && a.bottom > b.top && b.bottom > a.top && Math.abs(a.height - b.height) + Math.abs(a.top - b.top) > 2) out.push(p.className + ' ' + p.innerText.slice(0, 40)); }));
        return out; });
      if (o.uneven.length || o.close.length || o.page > 0 || o.wide.length || o.scrolls.length) { console.error(`${W} ${url}: ${JSON.stringify(o)}`); failed = true; }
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
  // a phone that asks for the desktop site is 980 wide and has a coarse pointer
  const phone = await browser.newContext({ viewport: { width: 980, height: 1600 }, hasTouch: true, isMobile: true });
  await phone.addCookies(cookies.filter(Boolean).map(c => { const [name, ...v] = c.split('='); return { name, value: v.join('='), url: base }; }));
  const pp = await phone.newPage();
  await pp.goto(base + '/');
  const top = await pp.evaluate(() => { const h = document.querySelector('.topbar h1'); return { cut: h.scrollWidth > h.clientWidth, check: document.querySelector('#pageact form button').innerText, clipped: [...document.querySelectorAll('.wg-health .counts, .wg-health .nextjob')].some(e => { const r = e.getBoundingClientRect(), b = e.closest('.wg').getBoundingClientRect(); return r.top < b.top || r.bottom > b.bottom; }) }; });
  await pp.locator('.ugraph li').nth(3).focus();
  await pp.waitForTimeout(400);
  const graph = await pp.evaluate(() => { const w = document.querySelector('.wg-history'), c = document.activeElement.querySelector('.hcard'), r = c.getBoundingClientRect(); return { cut: w.scrollHeight > w.clientHeight + 1 && getComputedStyle(w).overflowY !== 'visible', shown: getComputedStyle(c).visibility === 'visible', inside: r.left >= 0 && r.right <= innerWidth, text: c.innerText }; });
  if (graph.cut || !graph.shown || !graph.inside || !/updates?:? /.test(graph.text)) { console.error('update graph: ' + JSON.stringify(graph)); failed = true; }
  if (top.cut || top.check !== 'Check for updates' || top.clipped) { console.error('980 top bar: ' + JSON.stringify(top)); failed = true; }
  await pp.screenshot({ path: `${outDir}/overview-desktop-site.png`, fullPage: true });
  await browser.close();
  process.exit(failed ? 1 : 0);
})();
