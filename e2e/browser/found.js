// Browser check: adding a Docker host shows what runs there, and a saved link can be edited.
// Serve with TestServeSecurityForBrowser (see run.sh); the fake Docker API runs in here.
const { chromium } = require('playwright');
const fs = require('fs'), http = require('http');
const fail = [];
const check = (ok, msg) => { if (!ok) { fail.push(msg); console.error('FAIL ' + msg); } else console.log('ok   ' + msg); };
const web = http.createServer((q, r) => { r.setHeader('content-type', 'text/html'); r.end('<h1>hello</h1>'); });
const list = p => ['jellyfin', 'grafana', 'postgres', 'redis'].map((n, i) => ({ Id: String(i + 1).repeat(64), Names: ['/' + n], Image: n + ':1', ImageID: 'sha256:' + 'a'.repeat(64), State: 'running', Status: 'Up 2 hours',
  Labels: { 'com.docker.compose.project': i < 2 ? 'media' : 'data' }, Ports: i < 2 ? [{ IP: '0.0.0.0', PrivatePort: 80, PublicPort: p, Type: 'tcp' }] : [] }));
(async () => {
  const [, , infoFile, outDir, wArg] = process.argv, W = Number(wArg || 1440);
  const [base, , , ...cookies] = fs.readFileSync(infoFile, 'utf8').trim().split('\n');
  fs.mkdirSync(outDir, { recursive: true });
  await new Promise(r => web.listen(0, '127.0.0.1', r));
  const docker = http.createServer((q, r) => { r.setHeader('content-type', 'application/json'); r.end(JSON.stringify(/containers\/json/.test(q.url) ? list(web.address().port) : {})); });
  await new Promise(r => docker.listen(0, '127.0.0.1', r));
  const browser = await chromium.launch();
  const ctx = await browser.newContext({ viewport: { width: W, height: W < 600 ? 844 : 900 }, deviceScaleFactor: 2 });
  await ctx.addCookies(cookies.filter(Boolean).map(c => { const [name, ...v] = c.split('='); return { name, value: v.join('='), url: base }; }));
  const page = await ctx.newPage(); page.setDefaultTimeout(15000);
  await page.goto(base + '/systems/new?kind=docker');
  await page.locator('input[name=name]').first().fill('Docker-VM');
  await page.locator('input[name=url]').fill('http://127.0.0.1:' + docker.address().port);
  await page.locator('input[name=host_addr]').fill('127.0.0.1');
  await page.locator('button[value=save]').first().click();
  await page.getByText('Found 4 containers. 2 have a web page.').waitFor();
  check(true, 'it says what it found before saving');
  check(await page.locator('input[name=tile]:checked').count() === 2, 'the two with a web page are ticked');
  await page.screenshot({ path: `${outDir}/found-${W}.png`, fullPage: true });
  check(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth + 1), 'no sideways scrolling');
  await page.locator('button[value=save]').first().click();
  await page.getByText('Saved.').first().waitFor();
  await page.goto(base + '/');
  check(await page.getByText('jellyfin').count() > 0, 'the tile is on the Overview');
  await page.goto(base + '/systems');
  const edit = page.locator('a[href^="/items/"]').first();
  const href = await edit.getAttribute('href');
  await page.goto(base + href);
  await page.screenshot({ path: `${outDir}/item-${W}.png`, fullPage: true });
  check(await page.locator('input[name=url]').count() === 1, 'the link can be edited');
  await browser.close(); web.close(); docker.close();
  console.log(fail.length ? fail.length + ' checks failed' : 'all checks passed');
  process.exit(fail.length ? 1 : 0);
})().catch(e => { console.error('FAIL ' + e.message.slice(0, 600)); process.exit(1); });
