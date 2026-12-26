// End-to-end tests of a finished build in a real Chromium, all at once:
//   node web/test/e2e.mjs <program> <chromium> [free drive letter, Windows only]
// In the environment, ONLY=idle runs just that one (writing, copies, idle,
// spelling, updating, installed, moving, shortcuts, offline, replacing). The
// last one needs OLD=<folder of a build with an earlier version> and
// NEW=<folder of the build to test>, see README.md. SHOW=1 shows the windows; do
// not use the mouse then, or the diary will not go idle.
import { spawn, execFileSync } from 'node:child_process';
import { mkdtempSync, writeFileSync, readdirSync, readFileSync, rmSync, renameSync, mkdirSync, cpSync, existsSync, chmodSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { fileURLToPath } from 'node:url';
import assert from 'node:assert/strict';

const [program, chromium, letter] = process.argv.slice(2);
const win = process.platform === 'win32', extra = [process.env.SHOW ? '' : '--headless=new', process.env.CHROMIUM_FLAGS || ''].join(' ');
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
// The program ends a browser that takes too long to close. On Windows it only gets
// hold of the script around it here, so endLate does that to the browser itself.
async function browserPid(port) {
  const ws = new WebSocket((await (await fetch(`http://127.0.0.1:${port}/json/version`)).json()).webSocketDebuggerUrl);
  const answer = await new Promise((r, x) => { ws.onerror = x; ws.onopen = () => ws.send('{"id":1,"method":"SystemInfo.getProcessInfo"}'); ws.onmessage = (m) => r(JSON.parse(m.data)); });
  ws.close();
  return answer.result.processInfo.find((p) => p.type === 'browser').id;
}
async function endLate(pid) {
  try {
    for (let i = 0; i < 40; i++) { process.kill(pid, 0); await sleep(100); } // 0 only asks whether it still runs
    process.kill(pid);
  } catch { /* it closed by itself */ }
}

const until = async (what, f, ms = 20000) => { for (const t = Date.now(); Date.now() - t < ms; await sleep(60)) { const v = await f().catch?.(() => 0) ?? 0; if (v) return v; } throw new Error('timeout: ' + what); };

const files = (d) => readdirSync(d, { withFileTypes: true, recursive: true }).filter((f) => f.isFile()).map((f) => join(f.parentPath, f.name));
const contains = (d, words) => files(d).filter((f) => { let b; try { b = readFileSync(f); } catch { return false; } return words.some((w) => b.includes(w) || b.includes(Buffer.from(w, 'utf16le'))); });

// bench gives each test its own folders, temporary directory and debugging port.
function bench(name, PORT) {
  const base = mkdtempSync(join(tmpdir(), 'pd-e2e-')), stick = join(base, 'stick'), temp = join(base, 'temp');
  mkdirSync(stick); mkdirSync(temp);
  const step = (s) => console.log(`ok  ${name}: ${s}`);
  // The browser keeps the real home folder, because Chrome does not start in an empty one on Windows.
  const wrapper = join(base, win ? 'browser.cmd' : 'browser.sh');
  writeFileSync(wrapper, win ? `@set "USERPROFILE=${process.env.USERPROFILE}"\r\n@"${chromium}" %* --remote-debugging-port=${PORT} ${extra} %MORE%\r\n` : `#!/bin/sh\nexport HOME='${process.env.HOME}'\nexec "${chromium}" "$@" --remote-debugging-port=${PORT} ${extra} $MORE\n`);
  chmodSync(wrapper, 0o755);
  const profiles = () => readdirSync(temp).filter((n) => n.startsWith('portableDiary-') && !n.includes('run')).map((n) => join(temp, n));

  const running = [];
  async function open(data, cmd = [program, '--data', data], env = {}) {
    const before = new Set(profiles());
    const t0 = Date.now();
    const p = spawn(cmd[0], [...cmd.slice(1), '--browser', wrapper], { stdio: ['ignore', 'pipe', 'pipe'], env: { ...process.env, TEMP: temp, TMP: temp, TMPDIR: temp, ...env } });
    let log = '';
    for (const s of [p.stdout, p.stderr]) s.on('data', (b) => { log += b; });
    const exited = new Promise((r) => p.on('exit', (c) => r(c ?? 'signal')));
    return attach({ p, exited, before, t0, said: () => log });
  }
  async function attach({ p, exited, before, t0, said }) {
    const target = await until('window; ' + said(), async () => (await (await fetch(`http://127.0.0.1:${PORT}/json`)).json()).find((t) => t.type === 'page' && t.url.startsWith('http://127.0.0.1')));
    const ws = new WebSocket(target.webSocketDebuggerUrl);
    await new Promise((r, x) => { ws.onopen = r; ws.onerror = x; });
    let id = 0;
    const wait = new Map();
    ws.onmessage = (m) => { const d = JSON.parse(m.data); wait.get(d.id)?.(d); wait.delete(d.id); };
    const send = (method, params = {}) => new Promise((r, x) => {
    if (ws.readyState !== WebSocket.OPEN) return x(new Error('the window is closed'));
    setTimeout(() => x(new Error('the window does not answer')), 30000);
    wait.set(++id, (d) => (d.error ? x(new Error(d.error.message)) : r(d.result))); ws.send(JSON.stringify({ id, method, params })); });
    const js = async (e) => { const r = await send('Runtime.evaluate', { expression: e, awaitPromise: true, returnByValue: true }); if (r.exceptionDetails) throw new Error(r.exceptionDetails.exception?.description || 'js'); return r.result.value; };
  const pid = win ? await browserPid(PORT) : 0;
  // Closing the last window ends Chrome, except when it runs without windows.
  const shut = () => { if (win) w.gone = endLate(pid); return send(process.env.SHOW ? 'Page.close' : 'Browser.close').catch(() => {}); };
  const w = {
      p, exited, js, send, shut, ms: 0,
      see: (t, ms) => until(`"${t}" on the page`, () => js(`document.body?.innerText.includes(${JSON.stringify(t)})`), ms).catch(async (e) => { throw new Error(e.message + '\n--- the page says:\n' + await js('document.body.innerText').catch(() => '(gone)')); }),
      click: (t) => js(`[...document.querySelectorAll('button')].find(b=>b.textContent===${JSON.stringify(t)}).click()`),
      fill: (q, v) => js(`(()=>{const i=document.querySelector(${JSON.stringify(q)});i.focus();i.value=${JSON.stringify(v)};i.dispatchEvent(new Event('input',{bubbles:true}))})()`),
      choose: async (q, path) => { // a file input
        const { result } = await send('Runtime.evaluate', { expression: `[...document.querySelectorAll(${JSON.stringify(q)})].find(i=>i.offsetParent)` });
        await send('DOM.setFileInputFiles', { files: [path], objectId: result.objectId });
      },
      saved: () => until('saved', () => js(`document.getElementById('saved').textContent==='saved'`)),
      close: async () => { shut(); assert.equal(await Promise.race([exited, sleep(20000).then(() => 'still running')]), 0); },
      text: () => js(`document.querySelector('.write textarea').value`),
      type: async (t) => { for (const c of t) await send('Input.dispatchKeyEvent', { type: 'char', text: c }); },
      key: async (key, code, vk, modifiers = 0) => { await send('Input.dispatchKeyEvent', { type: 'rawKeyDown', key, code, windowsVirtualKeyCode: vk, modifiers }); await send('Input.dispatchKeyEvent', { type: 'keyUp', key, code, windowsVirtualKeyCode: vk, modifiers }); },
      next: async () => { // the window of the new version, after an update
        await w.see('is starting in a new window');
        shut();
        await until('the old window closes', async () => ws.readyState === WebSocket.CLOSED);
        return attach({ p, exited, before, t0: Date.now(), said });
      },
      locate: async (path) => { // answers a dialog that asks for a location, once the suggestions are in
        await until('dialog', () => js(`document.querySelector('dialog #place') && !document.body.innerText.includes('Looking for diaries')`));
        await js(`(()=>{const i=document.getElementById('place');i.focus();i.select()})()`);
        await w.type(path); await w.key(...ENTER);
      },
      profile: () => profiles().filter((d) => !before.has(d)),
    };
    running.push(w);
    await send('Emulation.setFocusEmulationEnabled', { enabled: true }); // only one real window can have the focus
    await until('page', () => js(`!!document.querySelector('h2')`));
    w.ms = Date.now() - t0;
    return w;
  }
  // end also stops a program that a failed test left running, and its window.
  const end = async () => {
    for (const w of running) {
      await Promise.race([w.shut(), sleep(1000)]);
      if (w.p.exitCode === null) { await Promise.race([w.exited, sleep(8000)]); w.p.kill(); }
      await w.gone; // or it is in the way of the next run
    }
    await sleep(500);
    try { rmSync(base, { recursive: true, force: true, maxRetries: 5 }); } catch { /* temp */ }
  };
  return { base, stick, open, step, end };
}

const PASS = 'e2e lantern seaside otter', ENTER = ['Enter', 'Enter', 13];

async function writing({ stick, open, step }) {
  const data = join(stick, 'diary');
  let w = await open(data);
  step(`window ready ${w.ms} ms after starting the program`);
  await w.see('NEW DIARY');
  await w.fill('#p1', PASS); await w.fill('#p2', PASS);
  await w.click('Create my diary');
  await until('recovery code', () => w.js(`!!document.querySelector('.code')`));
  const rec = await w.js(`document.querySelector('.code').innerText`);
  await w.fill('#typed', rec.slice(-4)); await w.click('Continue');
  await w.see('INSERT TIME');
  step('diary created');

  await w.type('Zanzibar was sunny. ');
  await w.key('e', 'KeyE', 69, 2); // Ctrl+E
  await until('first sentence sealed', async () => !(await w.text()).includes('Zanzibar'));
  await w.type('Nobody knows about Kilimanjaro.');
  await until('second sentence sealed', async () => !(await w.text()).includes('Kilimanjaro'));
  await w.key('Backspace', 'Backspace', 8);
  await until('backspace opens it', async () => (await w.text()).endsWith('Nobody knows about Kilimanjaro'));
  assert.ok(!(await w.text()).includes('Zanzibar'));
  await w.type('!');
  await until('sealed again', async () => !(await w.text()).includes('Kilimanjaro'));
  await w.saved();
  step('live encryption seals, opens and seals again');

  const secrets = ['Zanzibar', 'Kilimanjaro', PASS, rec];
  const prof = w.profile();
  assert.equal(prof.length, 1, 'one temporary profile');
  assert.deepEqual(contains(prof[0], secrets), [], 'the browser profile must not contain any text');
  assert.deepEqual(contains(stick, secrets), [], 'the stick must not contain any text');
  step(`no trace of the text in ${files(prof[0]).length} browser files or on the stick`);

  await w.js(`setTimeout(()=>location.reload(),50)`);
  await sleep(400);
  await w.see('The window was reloaded');
  await w.fill('#pass', PASS); await w.click('Unlock');
  await w.see('INSERT TIME');
  assert.ok(!(await w.text()).includes('Zanzibar'), 'live encryption is remembered');
  step('a reload locks the diary, and it opens again');

  await w.close();
  await until('profile removed', async () => !existsSync(prof[0]));
  step('closing the window ends the program and removes the profile');

  // Again, this time from a drive that will be pulled out.
  let at = data, pull = () => renameSync(stick, stick + '-gone');
  if (win) {
    execFileSync('subst', [letter + ':', stick]);
    at = letter + ':\\diary'; pull = () => execFileSync('subst', [letter + ':', '/D']);
  }
  w = await open(at);
  await w.fill('#pass', PASS); await w.click('Unlock');
  await w.see('INSERT TIME');
  await w.key('e', 'KeyE', 69, 2);
  await until('text is back', async () => (await w.text()) === 'Zanzibar was sunny. Nobody knows about Kilimanjaro!');
  step('everything is still there after a restart');
  pull();
  await w.see('The drive with the diary was removed', 10000);
  assert.ok(!(await w.js(`document.documentElement.innerHTML`)).includes('Zanzibar'));
  step('pulling the drive locks the diary and clears the page');
  await w.close();
  step('and the program still ends cleanly');
}

async function copies({ base, stick, open, step }) {
  const out = join(base, 'out'), other = join(base, 'other.key');
  mkdirSync(out); writeFileSync(other, 'not the key');
  let w = await open(join(stick, 'diary'));
  await w.see('NEW DIARY');
  await w.js(`[...document.querySelectorAll('label.check')].forEach((l,i)=>{ if (i<2) l.querySelector('input').click(); })`); // no recovery code, but a key file
  await w.send('Page.setDownloadBehavior', { behavior: 'allow', downloadPath: out });
  await w.click('Make a random key file for me');
  const key = join(out, 'photo-backup.key');
  await until('the key file', async () => existsSync(key) && readFileSync(key).length === 4096);
  await w.fill('#p1', PASS); await w.fill('#p2', PASS);
  await w.click('Create my diary');
  await w.see('Choose a key file');
  await w.choose('input[type=file]', key);
  await w.click('Create my diary');
  await w.see('INSERT TIME');
  await w.type('Zanzibar was sunny.'); await w.saved();
  step('a diary with a random key file');

  const pickPath = async (p) => { await until('picker', () => w.js(`!!document.querySelector('dialog .list button')`)); await w.fill('dialog input[type=text]', p); await w.click('Choose'); };
  const visible = (q) => w.js(`!!document.querySelector(${JSON.stringify(q)})?.offsetParent`);
  await w.click('Vault'); await w.see('INTEGRITY');
  await w.click('Save as text files'); await pickPath(out);
  await until('dialog', () => visible('dialog input[type=password]'));
  assert.ok(await visible('dialog input[type=file]'), 'readable copies must ask for the key file');
  await w.fill('dialog input[type=password]', PASS); await w.choose('dialog input[type=file]', key); await w.click('Save');
  await w.see('1 day saved as text');
  assert.equal(contains(out, ['Zanzibar was sunny.']).length, 1);
  step('saving as text asks for the key file and writes the text');

  await w.click('Export'); await w.locate(out);
  await w.see('1 day exported to');
  const file = files(out).find((f) => f.endsWith('.diary'));
  assert.deepEqual(contains(out, ['Zanzibar']).filter((f) => f === file), []);
  step('export');

  const section = (title) => `[...document.querySelectorAll('section')].find(s=>s.querySelector('h2').textContent===${JSON.stringify(title)})`;
  const mark = (title) => w.js(`${section(title)}.id='here'`);
  await mark('Recovery code');
  await w.fill('#here input[type=password]', PASS); await w.click('Make a new recovery code');
  await w.see('also needs its key file');
  await w.choose('#here input[type=file]', key); await w.click('Make a new recovery code');
  await until('recovery code', () => w.js(`!!document.querySelector('.code')`));
  const rec = await w.js(`document.querySelector('.code').innerText`);
  await w.fill('#typed', rec.slice(-4)); await w.click('Continue');
  await w.see('This diary has a recovery code');
  step('a recovery code can be added later');

  const coded = join(base, 'coded'), wrong = rec.replace(/[A-Z0-9]/, (c) => (c === 'A' ? 'B' : 'A'));
  mkdirSync(coded);
  await w.click('Export');
  await w.see('It opens only with your passphrase and key file, or with your recovery code.');
  await w.locate(coded);
  await until('the file', async () => files(coded).some((f) => f.endsWith('.diary')));

  await mark('Change passphrase');
  await w.fill('#here input[type=password]', PASS); await w.choose('#here input[type=file]', key);
  await w.fill('#p1', PASS + ' two'); await w.fill('#p2', PASS + ' two');
  await w.click('Change the passphrase');
  await until('new recovery code', () => w.js(`!!document.querySelector('.code')`));
  await w.fill('#typed', (await w.js(`document.querySelector('.code').innerText`)).slice(-4)); await w.click('Continue');
  await w.see('The passphrase was changed');
  await w.js(`document.querySelector('[aria-label="Lock now"]').click()`);
  await until('locked', () => visible('#pass'));
  assert.ok(!(await visible('input[type=file]')), 'the key file is no longer needed');
  await w.fill('#pass', PASS + ' two'); await w.click('Unlock');
  await w.see('INSERT TIME');
  assert.equal(await w.text(), 'Zanzibar was sunny.');
  await w.close();
  step('the passphrase can be changed and the key file dropped');

  w = await open(join(stick, 'imported'));
  await w.see('NEW DIARY');
  await w.click('Import'); await w.locate(file);
  await until('passphrase', () => visible('#ipass'));
  await w.type(PASS); await w.key(...ENTER);
  await w.see('also needs its key file');
  await w.choose('dialog input[type=file]', other); await w.key(...ENTER);
  await w.see('That passphrase and key file do not open that diary');
  await w.choose('dialog input[type=file]', key); await w.key(...ENTER);
  await w.see('Your diary is here now, with 1 day.');
  assert.equal(await w.text(), 'Zanzibar was sunny.');
  await w.close();
  step('the exported file opens with its old passphrase and key file, and not with another file');

  assert.deepEqual(contains(coded, ['Zanzibar', rec]), []);
  w = await open(join(stick, 'coded'));
  await w.see('NEW DIARY');
  await w.click('Import'); await w.locate(files(coded)[0]);
  await until('passphrase', () => visible('#ipass'));
  await w.click('Use the recovery code instead');
  await w.type(wrong); await w.key(...ENTER);
  await w.see('This recovery code has a typing mistake in it');
  await w.type(rec); await w.key(...ENTER); // the wrong one is selected
  await w.see('You used the recovery code, so choose a new passphrase below.');
  await w.click('Write'); await w.see('INSERT TIME');
  assert.equal(await w.text(), 'Zanzibar was sunny.');
  await w.close();
  step('without the passphrase, the exported file opens only with its recovery code');
}

// moving takes a diary from a stick to a laptop and back, with the keyboard alone.
async function moving({ base, stick, open, step }) {
  const usb = join(stick, 'portableDiary', 'diary'), laptop = join(base, 'laptop', 'diary'), home = join(base, 'home');
  mkdirSync(join(home, 'Documents'), { recursive: true });
  const env = { USERPROFILE: home, HOME: home };
  const CTRL = { i: ['i', 'KeyI', 73, 2], o: ['o', 'KeyO', 79, 2] }, ESC = ['Escape', 'Escape', 27], DOWN = ['ArrowDown', 'ArrowDown', 40];
  const unlock = async (w) => { await w.fill('#pass', PASS); await w.key(...ENTER); await w.see('INSERT TIME'); };
  const gone = (w) => until('the dialog closes', () => w.js(`!document.querySelector('dialog')`));
  // On Windows, the drive of "writing" may hold a newer diary, which is then suggested first.
  const suggested = () => w.js(`!!document.getElementById('place')?.value && [...document.querySelectorAll('dialog .list button')].some((b) => b.textContent.includes('.diary'))`);
  let w = await open(usb, undefined, env);
  await w.see('NEW DIARY');
  await w.js(`document.querySelector('label.check input').click()`);
  await w.fill('#p1', PASS); await w.fill('#p2', PASS); await w.key(...ENTER);
  await w.see('INSERT TIME');
  await w.type('Zanzibar was sunny.'); // not saved yet
  await w.key(...CTRL.o);
  await until('a suggestion', () => w.js(`document.getElementById('place')?.value.endsWith('Documents')`));
  await w.key(...ENTER);
  await w.see('1 day exported to');
  await w.type(' And hot.');
  assert.equal(await w.text(), 'Zanzibar was sunny. And hot.');
  await w.saved();
  await w.close();
  step('Ctrl+O exports, including what was typed a moment ago, and writing goes on');

  w = await open(laptop, undefined, env);
  await w.see('NEW DIARY');
  await w.key(...CTRL.i); await w.key(...ESC); await w.key(...CTRL.i); // faster than the window reacts
  await until('the exported file is found', suggested);
  await w.locate(join(base, 'nowhere'));
  await w.see('Nothing was found at that location');
  await w.locate(stick);
  await until('passphrase', () => w.js(`document.activeElement.id==='ipass'`));
  await w.type('not the passphrase'); await w.key(...ENTER);
  await w.see('That passphrase does not open that diary');
  await w.type(PASS); await w.key(...ENTER); // the wrong one is selected
  await w.see('Your diary is here now, with 1 day.');
  assert.equal(await w.text(), 'Zanzibar was sunny. And hot.');
  await w.type(' Written on the laptop.'); await w.saved();
  await w.close();
  step('Ctrl+I takes the diary over from the stick');

  w = await open(usb, undefined, env);
  await unlock(w);
  await w.type(' Written on the stick.');
  await w.key(...CTRL.i); await w.locate(laptop);
  await w.see('changed in both, so both texts were kept');
  const text = await w.text();
  for (const s of ['Written on the stick.', 'Written on the laptop.']) assert.ok(text.includes(s), text);
  await w.type(' The end.'); await w.saved(); // must not bring the old text back
  await gone(w);
  await w.close();
  w = await open(laptop, undefined, env);
  await unlock(w);
  await w.key(...CTRL.i); await w.locate(stick);
  await w.see('Imported: 1 day updated.');
  assert.equal(await w.text(), text + ' The end.');
  await w.key(...CTRL.i);
  await until('the exported file is found', suggested);
  await w.click('Look for it'); // from there on with the arrow keys: Documents, and the file in it
  const row = (t) => until(t + ' in the list', async () => { await w.key(...DOWN); return w.js(`document.activeElement.closest('.list') && document.activeElement.textContent.includes(${JSON.stringify(t)})`); }, 5000);
  const press = async () => { await w.send('Input.dispatchKeyEvent', { type: 'keyDown', key: 'Enter', code: 'Enter', windowsVirtualKeyCode: 13, text: '\r' }); await w.send('Input.dispatchKeyEvent', { type: 'keyUp', key: 'Enter', code: 'Enter', windowsVirtualKeyCode: 13 }); };
  await row('Documents'); await press();
  await row('.diary'); await press(); await press();
  await until('the picker closes', () => w.js(`document.querySelectorAll('dialog').length===1 && document.getElementById('place').value.endsWith('.diary')`));
  await press(); // the cursor is on Import now
  await w.see('There was nothing new to import.');
  await w.close();
  step('both sides come together without the passphrase, and nothing is lost');
}

// shortcuts uses the keys of a Greek and a Russian keyboard, and does what the
// browser does when a page is saved from its menu: it cuts all connections.
async function shortcuts({ stick, open, step }) {
  const data = join(stick, 'diary'), ESC = ['Escape', 'Escape', 27], ctrl = (key, latin) => w.key(key, 'Key' + latin, latin.charCodeAt(0), 2);
  let w = await open(data);
  await w.see('NEW DIARY');
  await w.js(`document.querySelector('label.check input').click()`);
  await w.fill('#p1', PASS); await w.fill('#p2', PASS); await w.click('Create my diary');
  await w.see('INSERT TIME');
  await w.js(`window.leaks=[]; window.addEventListener('keydown',(e)=>{ if (e.ctrlKey && !e.defaultPrevented) leaks.push(e.key); })`);
  await w.type('Zanzibar was sunny.');
  await ctrl('σ', 'S'); await w.saved();
  await ctrl('ε', 'E'); await until('sealed', async () => !(await w.text()).includes('Zanzibar'));
  await ctrl('у', 'E'); await until('open again', async () => (await w.text()) === 'Zanzibar was sunny.');
  await ctrl('φ', 'F'); await until('search', () => w.js(`document.activeElement.closest('section')?.querySelector('h2').textContent==='Search'`));
  await ctrl('δ', 'D'); await until('days', () => w.js(`!!document.querySelector('nav [aria-current=page]')?.textContent.includes('Days')`));
  await w.click('Write'); await w.see('INSERT TIME');
  for (const [key, latin] of [['ο', 'O'], ['ι', 'I']]) {
    await ctrl(key, latin); await until('dialog of ' + key, () => w.js(`!!document.querySelector('dialog #place')`));
    await w.key(...ESC); await until('it closes', () => w.js(`!document.querySelector('dialog')`));
  }
  await ctrl('ρ', 'R'); await ctrl('π', 'P'); await ctrl('ы', 'S');
  assert.deepEqual(await w.js('leaks'), [], 'keys that the browser acts on, too');
  await ctrl('д', 'L'); await until('locked', () => w.js(`!!document.getElementById('pass')`));
  step('every shortcut works on a Greek and a Russian keyboard');

  await w.fill('#pass', PASS); await w.click('Unlock'); await w.see('INSERT TIME');
  let text = 'Zanzibar was sunny.';
  for (let i = 0; i < 12; i++) { // at once, and around the moment it is saved
    await w.type(' ' + i); text += ' ' + i;
    await w.js(`new Promise((r) => setTimeout(() => { window.stop(); r(); }, ${i && 690 + i * 4}))`);
  }
  // On a slow computer, it also cuts the question whether the program still runs.
  await w.see('INSERT TIME'); await w.saved();
  await w.js(`(() => { const f = window.fetch; window.cuts = 0; window.fetch = (...a) => { const r = f(...a); if (cuts < 2) { cuts++; stop(); } return r; }; stop(); })()`);
  await until('both questions are cut', () => w.js('cuts === 2'));
  await w.type(' end'); text += ' end';
  await w.see('INSERT TIME'); await w.saved();
  await sleep(5000); // longer than the program waits for a window that is gone
  assert.equal(await w.text(), text);
  await ctrl('λ', 'L'); await until('locked', () => w.js(`!!document.getElementById('pass')`)); // the program can still reach the window
  await w.fill('#pass', PASS); await w.click('Unlock'); await w.see('INSERT TIME');
  assert.equal(await w.text(), text);
  step('the window stays, and nothing is lost, when the browser cuts its connections');

  await w.send('Emulation.setDeviceMetricsOverride', { width: 800, height: 450, deviceScaleFactor: 1, mobile: false });
  const lines = (n) => w.js(`(()=>{const a=document.querySelector('.write textarea'); a.setSelectionRange(a.value.length,a.value.length); document.execCommand('insertText',false,${JSON.stringify('\nA line.'.repeat(80))})})()`).then(() => w.saved());
  await lines(); await w.click('←'); await until('empty day', async () => (await w.text()) === ''); await lines();
  await w.click('Help'); await w.see('KEYS'); await w.js('scrollTo(0, 9999)'); assert.ok(await w.js('scrollY') > 300);
  await w.click('Vault'); await w.see('INTEGRITY'); assert.equal(await w.js('scrollY'), 0);
  await w.click('Write'); await w.see('INSERT TIME'); await w.js('scrollTo(0, 9999)');
  await w.key('ArrowLeft', 'ArrowLeft', 37, 1); await w.key('ArrowRight', 'ArrowRight', 39, 1); await w.see('INSERT TIME'); await sleep(300);
  assert.equal(Math.round(await w.js(`document.querySelector('section').getBoundingClientRect().top`)), 0, 'the date is at the top');
  await w.send('Emulation.clearDeviceMetricsOverride');
  step('pages and days open at their top');
  await w.close();
}

// offline watches everything that the browser contacts. Browsers do that by
// themselves when they start, and the diary promises that nobody hears of it.
async function offline({ base, stick, open, step }) {
  const log = join(base, 'net.json');
  const w = await open(join(stick, 'diary'), undefined, { MORE: `--log-net-log=${log}` });
  await w.see('NEW DIARY');
  await sleep(15000);
  await w.close();
  await until('the log', async () => { JSON.parse(readFileSync(log, 'utf8')); return true; });
  const { constants, events } = JSON.parse(readFileSync(log, 'utf8'));
  const type = Object.fromEntries(Object.entries(constants.logEventTypes).map(([k, v]) => [v, k]));
  const local = events.filter((e) => type[e.type] === 'TCP_CONNECT_ATTEMPT' && e.params?.address?.startsWith('127.0.0.1:'));
  assert.ok(local.length > 0, 'the log shows connections');
  // Connections, anything sent without one, and names that are looked up.
  const out = events.filter((e) => /^(TCP_CONNECT_ATTEMPT|UDP_BYTES_SENT|DNS_TRANSACTION|HOST_RESOLVER_(DNS|SYSTEM)_TASK)$/.test(type[e.type]) && e.params && !local.includes(e));
  assert.deepEqual([...new Set(out.map((e) => `${type[e.type]} ${JSON.stringify(e.params)}`))].filter((s) => !/ {("net_error":-?\d+,?|"os_error":\d+,?)*}$/.test(s)), [], 'contacted');
  step(`the browser contacted nobody but the program, in ${local.length} connections`);
}

async function idle({ stick, open, step }) {
  const w = await open(join(stick, 'diary'));
  await w.see('NEW DIARY');
  await w.js(`document.querySelector('label.check input').click()`);
  await w.fill('#p1', PASS); await w.fill('#p2', PASS); await w.click('Create my diary');
  await w.see('INSERT TIME');
  await w.type('Zanzibar was sunny.'); await w.saved();
  await w.click('Vault'); await w.see('INTEGRITY');
  await w.js(`(()=>{const s=document.getElementById('autolock'); s.value='1'; s.dispatchEvent(new Event('change'))})()`);
  await sleep(500);
  await w.click('Write'); await w.see('INSERT TIME');
  const t0 = Date.now();
  await w.see('The diary locked itself', 90000);
  assert.ok(Date.now() - t0 > 50000, 'not before the minute is over');
  assert.ok(!(await w.js(`document.documentElement.innerHTML`)).includes('Zanzibar'));
  await w.close();
  step(`locked by itself after ${Math.round((Date.now() - t0) / 1000)} s without use`);
}

async function spelling({ stick, open, step }) {
  const data = join(stick, 'diary'), F7 = ['F7', 'F7', 118], UP = ['ArrowUp', 'ArrowUp', 38];
  let w = await open(data);
  await w.see('NEW DIARY');
  await w.js(`document.querySelector('label.check input').click()`);
  await w.fill('#p1', PASS); await w.fill('#p2', PASS); await w.click('Create my diary');
  await w.see('INSERT TIME');
  const bad = () => w.js(`[...document.querySelectorAll('.write .bad')].map(x=>x.textContent).join()`);
  const options = () => w.js(`[...document.querySelectorAll('.fix [role=option]')].map(x=>x.textContent)`);
  const list = (first) => until('list for ' + first, async () => (await options())[0] === first);
  await w.type('I beleive Zorbas went to teh beach ');
  await until('underlines', async () => (await bad()) === 'beleive,Zorbas,teh');
  assert.ok(await w.js(`getComputedStyle(document.querySelector('.write .bad')).textDecorationLine === 'underline'`));
  step('misspelled words are underlined');

  await w.js(`document.querySelector('.write textarea').setSelectionRange(2,2)`);
  for (let i = 0; i < 7; i++) await w.key('ArrowRight', 'ArrowRight', 39, 8); // Shift
  await list('believe');
  const near = await w.js(`(()=>{const l=document.querySelector('.fix').getBoundingClientRect(), b=document.querySelector('.write .bad').getBoundingClientRect(); return Math.abs(l.top-b.bottom)<12 && Math.abs(l.left-b.left)<16})()`);
  assert.ok(near, 'the list is next to the word');
  await w.key(...ENTER);
  await until('corrected', async () => (await w.text()).startsWith('I believe Zorbas'));
  step('Shift and arrows open the list, Enter corrects');

  await w.js(`(()=>{const a=document.querySelector('.write textarea'); a.setSelectionRange(a.value.length,a.value.length)})()`);
  // Without waiting for the list, on a computer that is slow to answer.
  await w.js(`(()=>{const f=window.fetch; window.fetch=async(...a)=>{await new Promise(r=>setTimeout(r,300)); return f(...a)}; window.quick=()=>{window.fetch=f}})()`);
  await w.key(...F7); await w.key(...ENTER);
  await w.type('today.');
  await until('corrected', async () => (await w.text()) === 'I believe Zorbas went to the beach today.').catch(async (e) => { throw new Error(e.message + ', the text is: ' + await w.text()); });
  await w.js('quick()');
  step('F7 and Enter correct the last mistake, and writing goes on at the end');

  const at = await w.js(`(()=>{const r=document.querySelector('.write .bad').getBoundingClientRect(); return [r.left+r.width/2, r.top+r.height/2]})()`);
  for (const type of ['mousePressed', 'mouseReleased']) await w.send('Input.dispatchMouseEvent', { type, x: at[0], y: at[1], button: 'right', clickCount: 1 });
  await until('list', async () => (await options()).length > 0);
  await w.key(...UP); await w.key(...ENTER);
  await until('own word', async () => (await bad()) === '');
  await w.click('Vault'); await w.see('MY WORDS'); await w.see('Zorbas');
  await w.click('Write'); await w.see('INSERT TIME');
  step('a right click opens it too, and words can be added');

  await w.js(`(()=>{const a=document.querySelector('.write textarea'); a.setSelectionRange(a.value.length,a.value.length)})()`);
  await w.key('e', 'KeyE', 69, 2);
  await w.type(' Kilimanjaro is realy high. ');
  await until('sealed and marked', async () => !(await w.text()).includes('Kili') && (await w.js(`document.querySelectorAll('.write .seal.bad').length`)) === 1);
  assert.ok(!(await w.js(`document.documentElement.innerHTML`)).includes('realy'));
  await w.key(...F7); await list('really');
  await w.key(...ENTER);
  await until('sealed again', async () => !(await w.text()).includes('Kili') && (await bad()) === '');
  await w.saved(); await w.close();
  step('with live encryption, F7 opens the sentence and it is sealed again');

  w = await open(data);
  await w.fill('#pass', PASS); await w.click('Unlock'); await w.see('INSERT TIME');
  await w.key('e', 'KeyE', 69, 2);
  await until('text', async () => (await w.text()) === 'I believe Zorbas went to the beach today. Kilimanjaro is really high. ');
  await sleep(600);
  assert.equal(await bad(), '');
  await w.close();
  assert.deepEqual(contains(stick, ['Zorbas', 'Kilimanjaro']), []);
  step('the corrections and the added word are still there after a restart, encrypted');
}

// A diary made by version 1.1.0 is opened by this version, and later the old
// folder is copied over it by accident.
async function updating({ stick, open, step }) {
  const data = join(stick, 'diary'), old = fileURLToPath(new URL('../../internal/vault/testdata/v1.1.0/', import.meta.url));
  cpSync(old, data, { recursive: true });
  const unlock = async () => {
    const w = await open(data);
    await w.fill('#pass', 'brave new passphrase for tests'); await w.click('Unlock'); await w.see('INSERT TIME');
    return w;
  };
  const day = async (w, d, words) => {
    await w.js(`(()=>{const i=document.querySelector('input[type=date]');i.value='${d}';i.dispatchEvent(new Event('change'))})()`);
    await until(`${words} on ${d}`, async () => (await w.text()).includes(words));
  };
  let w = await unlock();
  await day(w, '2026-01-01', 'First day, second text.');
  await w.js(`(()=>{const a=document.querySelector('.write textarea'); a.setSelectionRange(a.value.length,a.value.length); a.focus()})()`);
  await w.type(' Written after the update.');
  await w.saved(); await w.close();
  step('a diary of version 1.1.0 opens, and writing goes on');

  w = await unlock();
  await day(w, '2026-01-01', 'second text. Written after the update.');
  assert.ok(!(await w.js(`document.body.innerText`)).includes('older copy'));
  await w.close();
  cpSync(old, data, { recursive: true });
  w = await unlock();
  await w.see('An older copy of this diary had been put over it');
  await day(w, '2026-01-01', 'second text. Written after the update.');
  await w.click('Vault'); await w.see('MY WORDS'); await w.see('put back');
  await w.close();
  w = await unlock();
  await day(w, '2026-01-01', 'second text. Written after the update.');
  assert.ok(!(await w.js(`document.body.innerText`)).includes('older copy'));
  await w.close();
  step('an older copy pasted over it is noticed, and the newer text is put back');
}

// A program in a folder such as /usr/bin keeps the diary in the home folder, even
// if it could write next to itself, and leaves updating to the system.
async function installed({ base, open, step }) {
  const exe = join(base, 'bin', win ? 'portablediary.exe' : 'portablediary'), home = join(base, 'home');
  mkdirSync(join(base, 'bin')); mkdirSync(home); cpSync(program, exe);
  const start = () => open('', [exe], { HOME: home, USERPROFILE: home });
  let w = await start();
  await w.see('NEW DIARY');
  await w.fill('#p1', PASS); await w.fill('#p2', PASS);
  await w.click('Create my diary');
  await until('recovery code', () => w.js(`!!document.querySelector('.code')`));
  const rec = await w.js(`document.querySelector('.code').innerText`);
  await w.fill('#typed', rec.slice(-4)); await w.click('Continue');
  await w.see('INSERT TIME');
  await w.type('Written in an installed copy.');
  await w.saved(); await w.close();
  assert.ok(existsSync(join(home, 'portableDiary', 'diary')), 'the diary is in the home folder');
  assert.ok(!existsSync(join(base, 'diary')), 'and not next to the program');
  step('an installed copy keeps the diary in the home folder');

  w = await start();
  await w.fill('#pass', PASS); await w.click('Unlock'); await w.see('INSERT TIME');
  await until('text', async () => (await w.text()) === 'Written in an installed copy.');
  await w.click('Vault'); await w.see('This copy was installed on this computer');
  assert.ok(!(await w.js(`[...document.querySelectorAll('button')].some(b=>/^Update/.test(b.textContent))`)));
  await w.close();
  step('it finds it again, and leaves updating to the system');
}

// An installed earlier version replaces itself from its own window.
async function replacing(b) {
  try { await replace(b); } finally { // the new version is not our child, so end does not know it
    if (win) execFileSync('powershell', ['-NoProfile', '-Command', `Get-Process portableDiary -ErrorAction SilentlyContinue | Where-Object { $_.Path -like '${b.base}*' } | Stop-Process -Force; exit 0`]);
  }
}
async function replace({ base, open, step }) {
  const home = join(process.env.STICK || base, 'portableDiary'), data = join(home, 'diary');
  const zip = readdirSync(process.env.NEW).find((n) => /^portableDiary-[\d.]+\.zip$/.test(n)), version = zip.match(/-(.+)\.zip/)[1];
  cpSync(join(process.env.OLD, 'portableDiary'), home, { recursive: true });
  cpSync(fileURLToPath(new URL('../../internal/vault/testdata/v1.1.0/', import.meta.url)), data, { recursive: true });
  const cmd = win ? [join(home, 'portableDiary.exe')] : ['sh', join(home, 'start-linux.sh')];
  const unlock = async (w) => { await w.fill('#pass', 'brave new passphrase for tests'); await w.click('Unlock'); await w.see('INSERT TIME'); };
  let w = await open(data, cmd);
  await unlock(w);
  await w.type('Written before the update.'); await w.saved();

  const broken = join(base, 'portableDiary-9.9.9.zip'), b = readFileSync(join(process.env.NEW, zip));
  b[b.length >> 1] ^= 1; writeFileSync(broken, b);
  await w.click('Vault'); await w.see('THE PROGRAM');
  const dialog = async (path) => {
    await w.js(`[...document.querySelectorAll('button')].find(b=>/^Update/.test(b.textContent)).click()`);
    await until('dialog', () => w.js(`document.activeElement?.matches('dialog input[type=text]')`)); // its id depends on the version
    await w.js(`document.activeElement.value=''`);
    await w.type(path); await w.key(...ENTER);
  };
  await dialog(broken);
  await w.see('not a genuine version');
  await w.js(`document.querySelector('dialog').close()`);
  assert.deepEqual(readdirSync(home).filter((n) => n.startsWith('.')), []);
  step('a damaged version is refused');

  await dialog(process.env.NEW);
  w = await w.next();
  await w.see(`updated to version ${version}`);
  await unlock(w);
  await until('text', async () => (await w.text()) === 'Written before the update.');
  await w.click('Vault'); await w.see(`This is version ${version}.`);
  await until('leftovers are gone', async () => !readdirSync(home).some((n) => n.startsWith('.')));
  step('pasting the path installs the new version, which starts by itself with everything in place');

  for (const f of files(join(process.env.NEW, 'portableDiary'))) {
    const rel = f.slice(join(process.env.NEW, 'portableDiary').length + 1);
    if (!/^diary[\\/]/.test(rel)) assert.ok(readFileSync(f).equals(readFileSync(join(home, rel))), rel);
  }
  await w.send('Browser.close').catch(() => {});
  if (win) await until('the new program ends', async () => { rmSync(cmd[0]); return true; });
  else assert.equal(await Promise.race([w.exited, sleep(20000).then(() => 'still running')]), 0);
  step('it is complete, and ends cleanly');
}

let failed = 0;
await Promise.all([writing, copies, idle, spelling, updating, installed, moving, shortcuts, offline, ...(process.env.OLD ? [replacing] : [])].map(async (test, i) => {
  if (process.env.ONLY && process.env.ONLY !== test.name) return;
  // Too many browsers at once are slow to let go of their files. "idle" takes a
  // minute anyway, so these begin when most of the others are done.
  if (!process.env.ONLY && [shortcuts, offline].includes(test)) await sleep(30000);
  const b = bench(test.name, 9333 + i);
  try { await test(b); } catch (e) { failed++; console.error(`FAILED ${test.name}:`, e); }
  await b.end();
}));
if (win && existsSync(letter + ':\\diary')) execFileSync('subst', [letter + ':', '/D']);
process.exit(failed ? 1 : 0);
