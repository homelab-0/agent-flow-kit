// Optional Linux browser smoke test. See docs/development.md.
// Use a private HOME, an isolated PATH and fake CLI. No installed agent runs.
const { chromium } = require('playwright-core');
const assert = require('node:assert/strict');
const { spawn } = require('node:child_process');
const { once } = require('node:events');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const { createInterface } = require('node:readline');
const { setTimeout: delay } = require('node:timers/promises');

async function check() {
  const binary = path.resolve(process.argv[2]);
  const home = fs.mkdtempSync(path.join(os.tmpdir(), 'afk-pilot-test-'));
  const bin = path.join(home, 'bin');
  const starts = path.join(home, 'starts');
  let browser, proc;
  try {
    fs.mkdirSync(bin);
    for (const name of ['git', 'cat', 'sleep', 'sh', 'dirname', 'uname', 'env', 'basename']) {
      fs.symlinkSync('/usr/bin/' + name, path.join(bin, name));
    }
    fs.writeFileSync(path.join(bin, 'claude'), `#!/bin/sh
case "$*" in
  *--version*) echo "2.1.332"; exit 0;;
  *"auth status"*) echo '{"loggedIn":true,"subscriptionType":"max","authMethod":"claude.ai"}'; exit 0;;
  *--help*|*--input-format*) exit 0;;
esac
echo start >> "$HOME/starts"
case "$*" in *hold*) exec sleep 60;; esac
echo '{"type":"result","is_error":false,"result":"An answer containing <b>literal tags</b>"}'
`, { mode: 0o700 });
    browser = await chromium.launch({ executablePath: process.env.CHROME_BIN || '/usr/bin/chromium' });
    proc = spawn(binary, ['pilot', '--print'], {
      cwd: home, env: { HOME: home, PATH: bin, AFK_LOCAL_ENGINES: 'off', AFK_SKIP_BENCHMARK_AUTOSYNC: '1' }
    });
    const done = once(proc, 'exit');
    const lines = createInterface({ input: proc.stdout });
    const [url] = await once(lines, 'line', { signal: AbortSignal.timeout(10000) });
    const page = await browser.newPage({ viewport: { width: 510, height: 370 }, colorScheme: 'dark' });
    page.setDefaultTimeout(10000);
    const errors = [];
    page.on('pageerror', e => errors.push(e));
    page.on('request', r => {
      if (new URL(r.url()).origin !== new URL(url).origin) errors.push('external request');
    });
    await page.goto(url);
    await page.fill('#prompt', 'Explain this error');
    assert.equal(new URL(page.url()).hash, '');
    // Finish the review on the server, but hold its response until Stop.
    const pending = Promise.withResolvers();
    await page.route('**/review', async route => {
      try {
        pending.resolve([route, await route.fetch()]);
      } catch (err) { pending.reject(err); }
    }, { times: 1 });
    await page.click('#review');
    const [route, response] = await pending.promise;
    assert.equal(response.status(), 200);
    await Promise.all([page.waitForResponse('**/stop'), page.click('#stop')]);
    await route.fulfill({ response });
    await page.waitForSelector('#prompt');
    assert.equal(await page.innerText('#notice'), 'Stopped.');
    assert(!fs.existsSync(starts));
    await page.press('#prompt', 'Enter');
    await page.waitForSelector('#send');
    assert(!fs.existsSync(starts));
    await page.click('#edit');
    if (await page.isVisible('#float')) {
      await page.click('#float');
      await page.waitForFunction(() => documentPictureInPicture.window?.document.querySelector('#panel'));
      await page.evaluate(() => documentPictureInPicture.window.document.querySelector('#review').click());
      await page.waitForFunction(() => !documentPictureInPicture.window.document.querySelector('#approval').hidden);
      await page.evaluate(() => documentPictureInPicture.window.close());
    } else {
      await page.click('#review');
    }
    await page.click('#send');
    await page.waitForSelector('#answer');
    assert((await page.innerText('#answer')).includes('<b>literal tags</b>'));
    assert.equal(await page.locator('#answer b').count(), 0);
    assert.equal(fs.readFileSync(starts, 'utf8'), 'start\n');
    await page.click('#new');
    await page.setViewportSize({ width: 340, height: 400 });
    await page.emulateMedia({ colorScheme: 'light', reducedMotion: 'reduce' });
    await page.fill('#prompt', 'hold');
    await page.click('#review');
    await page.click('#switch');
    await page.waitForSelector('#notice');
    assert(await page.isChecked('#local'));
    await page.click('#local');
    await page.click('#review');
    await page.click('#send');
    for (let n = 0; n < 100 && fs.readFileSync(starts, 'utf8') === 'start\n'; n++) await delay(50);
    assert.equal(fs.readFileSync(starts, 'utf8'), 'start\nstart\n');
    await page.keyboard.press('Escape');
    await page.waitForSelector('#prompt');
    assert.equal(await page.innerText('#notice'), 'Stopped.');
    assert.deepEqual(errors, []);
    // A failed Quit must keep the session key for a second attempt.
    await page.route('**/close', route => route.abort(), { times: 1 });
    await page.click('#quit');
    await page.waitForFunction(() => document.querySelector('#notice').textContent.includes('confirm shutdown'));
    await page.click('#quit');
    const timeout = delay(10000, null, { ref: false });
    assert.deepEqual(await Promise.race([done, timeout]), [0, null]);
    console.log('Pilot browser checks passed');
  } finally {
    proc?.kill();
    await browser?.close();
    fs.rmSync(home, { recursive: true, force: true });
  }
}

check().catch(err => { console.error(err); process.exitCode = 1; });
