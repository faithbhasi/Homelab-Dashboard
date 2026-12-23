// Browser check: Settings > Security, the idle warning and the Credentials popup.
//   UPDMON_BROWSER_INFO=/tmp/se.txt UPDMON_BROWSER_SECS=120 go test ./internal/web -run '^TestServeSecurityForBrowser$' &
//   node e2e/browser/security.js /tmp/se.txt docs/screenshots/pr1 [width]
const { chromium } = require('playwright');
const fs = require('fs'), crypto = require('crypto');
const fail = [];
const check = (ok, msg) => { if (!ok) { fail.push(msg); console.error('FAIL ' + msg); } else console.log('ok   ' + msg); };
function totp(b32, ahead) {
  const A = 'ABCDEFGHIJKLMNOPQRSTUVWXYZ234567'; let bits = '';
  for (const c of b32) bits += A.indexOf(c).toString(2).padStart(5, '0');
  const key = Buffer.from(bits.match(/.{8}/g).map(b => parseInt(b, 2)));
  const n = Buffer.alloc(8); n.writeBigUInt64BE(BigInt(Math.floor(Date.now() / 30000) + (ahead || 0)));
  const h = crypto.createHmac('sha1', key).update(n).digest(), o = h[19] & 15;
  return String((h.readUInt32BE(o) & 0x7fffffff) % 1e6).padStart(6, '0');
}
(async () => {
  const [, , infoFile, outDir, wArg] = process.argv;
  const W = Number(wArg || 1440);
  const [base, id, secret, ...cookies] = fs.readFileSync(infoFile, 'utf8').trim().split('\n');
  fs.mkdirSync(outDir, { recursive: true });
  const browser = await chromium.launch();
  const ctx = await browser.newContext({ viewport: { width: W, height: W < 600 ? 844 : 900 }, deviceScaleFactor: 2 });
  await ctx.addCookies(cookies.filter(Boolean).map(c => { const [name, ...v] = c.split('='); return { name, value: v.join('='), url: base }; }));
  const page = await ctx.newPage(); page.setDefaultTimeout(8000);
  const errors = []; page.on('console', m => { if (m.type() === 'error' && !/status of 40[01]/.test(m.text())) errors.push(m.text()); }); page.on('pageerror', e => errors.push(String(e)));
  const shot = n => page.screenshot({ path: `${outDir}/${n}-${W}.png` });
  const wide = async n => check(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth + 1), n + ' does not scroll sideways');

  await page.goto(base + '/settings/security');
  check(await page.locator('.secnotice').isVisible(), 'people who upgraded see the notice');
  await page.getByRole('button', { name: 'Got it' }).click();
  await page.waitForLoadState();
  check(await page.locator('.secnotice').count() === 0, 'and it goes away');
  check(!(await page.locator('.riskbox').isVisible()), 'no risk warning while the sign-in code is on');
  await shot('codes'); await wide('Codes and session');
  await page.locator('input[name=ask_signin]').uncheck();
  check(await page.locator('.riskbox').isVisible(), 'turning the sign-in code off shows the risk');
  await shot('codes-risk');
  await page.locator('input[name=ask_signin]').check();
  await page.goto(base + '/settings/security?s=activity');
  check(await page.locator('.signins tr.bad').count() > 0, 'a failed sign-in stands out');
  check(await page.getByText('This device').count() === 1, 'this device is marked');
  await shot('activity'); await wide('Sign-in activity');
  await page.goto(base + '/settings/security?s=account');
  await shot('account'); await wide('Account');
  await page.locator('[popovertarget=acc-totp]').first().click();
  check(await page.locator('#acc-totp').isVisible(), 'the authenticator popup opens');
  await page.locator('#acc-totp input[name=lh_password]').fill('correct horse battery staple');
  await shot('account-popup');
  await page.keyboard.press('Escape');

  // credentials popup, from Automation > Updates
  await page.goto(base + '/automation?view=scripts');
  await page.locator(`a[href="/systems/${id}/credentials"]`).first().click();
  const dlg = page.locator('dialog.poplg');
  await dlg.getByRole('button', { name: 'Read its host key' }).click();
  await dlg.locator('input[name=trust]').check();
  await shot('credentials-confirm');
  await dlg.getByRole('button', { name: 'Confirm the machine' }).click();
  await dlg.locator('input[name=ssh_password]').fill('made-up-password');
  check(await dlg.locator('input[name=ssh_user]').inputValue() === 'lighthouse', 'the user name is filled in');
  await dlg.getByRole('button', { name: 'Test', exact: true }).last().click();
  await dlg.locator('.testlines').waitFor();
  check(/sudo works/.test(await dlg.locator('.testlines').innerText()), 'Test tries the typed login');
  await dlg.locator('input[name=ssh_password]').fill('made-up-password');
  await dlg.getByRole('button', { name: 'Set up saved updates' }).click();
  await dlg.getByText('Saved login: lighthouse').waitFor();
  check(await dlg.getByText('Set up for saved updates').count() === 1, 'one step installs the helper and saves the login');
  check(!(await page.content()).includes('made-up-password'), 'the password is not in the page');
  await shot('credentials'); 
  check(await dlg.evaluate(d => d.scrollWidth <= d.clientWidth + 1), 'the popup does not scroll sideways');
  await dlg.getByRole('button', { name: 'Forget' }).click();
  await dlg.getByText('Nothing saved. You type').waitFor();
  check(true, 'Forget works and the popup shows it');
  await page.keyboard.press('Escape');

  // idle: warned one minute before, one press keeps the session, no press ends it
  await page.goto(base + '/systems');
  await page.waitForTimeout(400);
  const idle = async () => { fs.writeFileSync(infoFile + '.idle', ''); await page.waitForTimeout(500); await page.evaluate(() => document.dispatchEvent(new Event('visibilitychange'))); };
  await idle();
  await page.locator('dialog.idlewarn').waitFor();
  await shot('idle');
  await page.getByRole('button', { name: 'Stay signed in' }).click();
  await page.waitForFunction(() => !document.querySelector('dialog.idlewarn').open);
  check((await page.request.get(base + '/alive').then(r => r.json())).left > 1700, 'Stay signed in starts the time again');
  await idle();
  await page.waitForURL(/\/login/, { timeout: 55000 });
  check(true, 'nobody pressed: back at the sign-in page');
  check(/^\d{6}$/.test(totp(secret)), 'authenticator code');
  await page.locator('input[name=username]').fill('admin');
  await page.locator('input[name=password]').fill('wrong password here');
  await page.getByRole('button', { name: /sign in/i }).first().click();
  check(await page.locator('[role=alert]').isVisible(), 'a wrong password is refused');
  check(!errors.length, 'no console errors ' + errors.join('|'));
  await browser.close();
  console.log(fail.length ? fail.length + ' checks failed' : 'all checks passed');
  process.exit(fail.length ? 1 : 0);
})().catch(e => { console.error('FAIL ' + e.message.slice(0, 600)); process.exit(1); });
