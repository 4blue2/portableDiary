import { connect, rpc, listen, b64 } from './channel.js';
import { Editor, letter } from './editor.js';
import { Spelling, ListView } from './spelling.js';

// --- helpers -----------------------------------------------------------------

const app = document.getElementById('app');
const enc = new TextEncoder();

function h(tag, props = {}, ...kids) {
  const [name, ...cls] = tag.split('.');
  const e = document.createElement(name || 'div');
  if (cls.length) e.className = cls.join(' ');
  for (const [k, v] of Object.entries(props || {})) {
    if (v === undefined || v === null) continue;
    if (k.startsWith('on')) e.addEventListener(k.slice(2), v);
    else if (k in e) e[k] = v; // false matters too, as in spellcheck
    else if (v !== false) e.setAttribute(k, v === true ? '' : v);
  }
  e.append(...kids.flat(9).filter((x) => x !== null && x !== undefined && x !== false));
  return e;
}
const button = (text, onclick, cls = 'btn', props = {}) => h('button.' + cls.replace(/ /g, '.'), { type: 'button', onclick, ...props }, text);

const MONTHS = ['January', 'February', 'March', 'April', 'May', 'June', 'July', 'August', 'September', 'October', 'November', 'December'];
const DAYS = ['Sunday', 'Monday', 'Tuesday', 'Wednesday', 'Thursday', 'Friday', 'Saturday'];
const pad = (n, w = 2) => String(n).padStart(w, '0');
const utc = (iso) => new Date(iso + 'T00:00:00Z');
const isoOf = (d) => `${pad(d.getUTCFullYear(), 4)}-${pad(d.getUTCMonth() + 1)}-${pad(d.getUTCDate())}`;
const localToday = () => { const d = new Date(); return `${pad(d.getFullYear(), 4)}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}`; };
const step = (iso, n) => { const d = utc(iso); d.setUTCDate(d.getUTCDate() + n); return isoOf(d); };
const longDate = (iso) => { const d = utc(iso); return `${DAYS[d.getUTCDay()]} ${d.getUTCDate()} ${MONTHS[d.getUTCMonth()]} ${d.getUTCFullYear()}`; };
const validDay = (iso) => /^\d{4}-\d\d-\d\d$/.test(iso) && iso >= '1900-01-01' && iso <= '2999-12-31' && !isNaN(utc(iso));
const plural = (n, w) => `${n} ${w}${n === 1 ? '' : 's'}`;

// --- state -------------------------------------------------------------------

const S = { state: 'locked', settings: { theme: 'contrast', live: false, size: 16, autolock: 5, lag: false, spell: 'en' }, page: 'write', date: '', days: [], search: { words: '', dates: '' } };
const THEMES = ['contrast', 'light', 'amber', 'matrix', 'phosphor', 'cyberpunk', 'synthwave', 'hotline'];

const store = { ed: null, date: '', dirty: false, saving: null, timer: 0, since: 0, failed: '' };

function applySettings() {
  document.documentElement.dataset.theme = S.settings.theme;
  document.documentElement.style.setProperty('--size', S.settings.size + 'px');
}

async function setSetting(patch) {
  S.settings = { ...S.settings, ...patch };
  applySettings();
  if (S.state === 'open') try { S.settings = await rpc('settings', S.settings); } catch (e) { fail(e); }
}

async function refresh() {
  Object.assign(S, await rpc('status'));
  applySettings();
}

// fail shows an error where the user is looking.
function fail(e) {
  if (e.code === 'gone') return ended();
  if (e.code === 'locked' && S.state === 'open') return relock(S.why);
  notice(e.message, true);
}

const cap = (t) => t.charAt(0).toUpperCase() + t.slice(1);

function notice(text, bad = false) {
  text = cap(text);
  const box = h('div.note' + (bad ? '.bad' : ''), { role: bad ? 'alert' : 'status' }, h('div.row', {}, h('span', {}, text), button('Close', () => box.remove(), 'link right')));
  box.firstChild.classList.remove('row');
  Object.assign(box.firstChild.style, { display: 'flex', gap: '2ch' });
  document.querySelector('.notices')?.replaceChildren(box);
  window.scrollTo({ top: 0 });
}

// --- frame -------------------------------------------------------------------

function frame(...content) {
  const open = S.state === 'open' && !S.gate;
  const go = (page, label) => button(label, () => visit(page), '', { ariaCurrent: S.page === page ? 'page' : null });
  const head = h('table.head', { role: 'presentation' }, h('tbody', {},
    h('tr', {}, h('td.brand', { colSpan: 2 }, 'PORTABLE.DIARY'), h('td.key.opt', {}, 'Version'), h('td.val.opt', {}, 'v' + (S.version || '').replace(/^v/, ''))),
    h('tr', {}, h('td.dim', { colSpan: 2 }, 'For your eyes only'), h('td.key.opt', {}, 'Today'), h('td.val.opt', {}, localToday())),
    h('tr', {}, h('td.key', {}, 'Status'), h('td', { colSpan: 3, id: 'status' }))));
  const tabs = h('div.tabs', {},
    open && button('E', toggleLive, '', { title: 'Live encryption on or off (Ctrl+E)', ariaLabel: 'Live encryption', ariaPressed: String(S.settings.live), id: 'tab-live' }),
    button('T', () => setSetting({ theme: THEMES[(THEMES.indexOf(S.settings.theme) + 1) % THEMES.length] }), '', { title: 'Next theme', ariaLabel: 'Next theme' }),
    open && button('L', lockNow, '', { title: 'Lock now (Ctrl+L)', ariaLabel: 'Lock now' }));
  app.replaceChildren(...[head, tabs,
    open && h('nav.main', { ariaLabel: 'Pages' }, go('write', 'Write'), go('days', 'Days'), go('search', 'Search'), go('vault', 'Vault'), go('help', 'Help')),
    h('div.notices'), ...content].filter(Boolean));
  statusLine();
}

function statusLine() {
  const c = document.getElementById('status');
  if (!c) return;
  if (S.state !== 'open') { c.textContent = S.state === 'new' ? 'No diary here yet' : 'Locked'; return; }
  c.textContent = ['Open', plural(S.days.length, 'day'), `live encryption ${S.settings.live ? 'on' : 'off'}`, S.readonly && 'READ-ONLY DRIVE'].filter(Boolean).join(' · ');
}

const pages = { write, days, search, vault, help };

async function visit(page, arg) {
  if (!(await flush())) return;
  store.ed = null;
  // A page opens at its top. Another day does too, but in a small window it does
  // not bring back what is above the date.
  const date = page === S.page && app.querySelector('section'), top = date ? date.getBoundingClientRect().top + scrollY : 0;
  if (scrollY > top) scrollTo(0, top);
  S.page = page;
  try { await pages[page](arg); } catch (e) { fail(e); }
}

async function loadDays() { S.days = await rpc('list', { live: S.settings.live }); statusLine(); }

// --- passphrase fields ---------------------------------------------------------

function strength(p) {
  // A rough estimate. Repeats and runs like "aaaa" or "1234" count for little.
  let eff = 0;
  for (let i = 0; i < p.length; i++) {
    const d = i ? p.charCodeAt(i) - p.charCodeAt(i - 1) : 9;
    eff += Math.abs(d) <= 1 ? 0.25 : p.indexOf(p[i]) < i ? 0.75 : 1;
  }
  const pool = (/[a-z]/.test(p) ? 26 : 0) + (/[A-Z]/.test(p) ? 26 : 0) + (/\d/.test(p) ? 10 : 0) + (/[^\w\s]/.test(p) ? 32 : 0) + (/\s/.test(p) ? 4 : 0) + (/[^\x00-\x7f]/.test(p) ? 40 : 0);
  let bits = eff * Math.log2(pool || 1);
  const words = p.trim().split(/[\s\-_.]+/).filter((w) => /^\p{L}{2,}$/u.test(w));
  if (words.join('').length > p.length * 0.7) bits = Math.min(bits, new Set(words).size * 12.5 + 6);
  if (/passw|qwert|letmein|iloveyou|diary/i.test(p)) bits *= 0.6;
  return bits;
}

function secretField(label, { meter, id }) {
  const input = h('input', { type: 'password', id, autocomplete: 'off', spellcheck: false, autocapitalize: 'off' });
  const hint = h('div.dim', { ariaLive: 'polite' });
  const bar = h('i');
  const show = button('Show', () => { const on = input.type === 'password'; input.type = on ? 'text' : 'password'; show.textContent = on ? 'Hide' : 'Show'; input.focus(); }, 'btn small');
  const caps = (e) => { if (e.getModifierState && !meter) hint.textContent = e.getModifierState('CapsLock') ? 'Caps Lock is on.' : ''; };
  input.addEventListener('keydown', caps);
  if (meter) {
    input.addEventListener('input', () => {
      const b = strength(input.value), n = [...input.value].length;
      bar.style.width = Math.min(100, b) + '%';
      hint.textContent = !n ? '' : n < 12 ? `${12 - n} more characters needed` : b < 45 ? 'Weak. Add a few unrelated words.' : b < 65 ? 'Fair. One or two more words make it strong.' : b < 90 ? 'Strong' : 'Excellent';
    });
  }
  const el = h('div.field', {}, h('label', { htmlFor: id }, label), h('div.with', {}, input, show), meter && h('div.meter', {}, bar), hint);
  return { el, input, bytes: () => b64(enc.encode(input.value)) };
}

function keyFileField(text) {
  const input = h('input', { type: 'file', ariaLabel: text });
  return {
    el: h('div.field', {}, h('span.label', {}, text), input),
    digest: async () => {
      const f = input.files[0];
      if (!f) return '';
      if (f.size > 200 << 20) throw new Error('Choose a key file smaller than 200 MB.');
      return b64(await crypto.subtle.digest('SHA-512', await f.arrayBuffer()));
    },
  };
}

// working runs a slow action with the button showing progress. A dialog that
// the button is in stays open until then.
async function working(btn, label, f) {
  const old = btn.textContent, d = btn.closest('dialog');
  btn.disabled = true; btn.textContent = label; btn.classList.add('wait');
  if (d) d.busy = true;
  try { return await f(); } finally { btn.disabled = false; btn.textContent = old; btn.classList.remove('wait'); if (d) d.busy = false; }
}
const onEnter = (el, f) => el.addEventListener('keydown', (e) => { if (e.key === 'Enter' && !e.isComposing) { e.preventDefault(); f(); } });

// newSecret is the form for choosing a passphrase, for a new diary or a change.
function newSecret(action, submit) {
  const p1 = secretField('Passphrase', { meter: true, id: 'p1' }), p2 = secretField('Again, to be sure', { id: 'p2' });
  const kf = keyFileField('Key file'), useKf = h('input', { type: 'checkbox' }), rec = h('input', { type: 'checkbox', checked: true }), par = h('input', { type: 'checkbox' });
  const kfBox = h('div', { hidden: true }, h('p.dim', {}, 'Any file that never changes will do, such as a photo. You need the passphrase and the exact file to open the diary. Keep it somewhere other than next to the diary, and keep a copy.'), kf.el,
    h('p', {}, button('Make a random key file for me', () => { const a = h('a', { href: URL.createObjectURL(new Blob([crypto.getRandomValues(new Uint8Array(4096))])), download: 'photo-backup.key' }); a.click(); setTimeout(() => URL.revokeObjectURL(a.href), 60000); }, 'link'), ' and then choose it above.'));
  useKf.addEventListener('change', () => { kfBox.hidden = !useKf.checked; });
  const err = h('div', { role: 'alert' });
  const go = button(action, async () => {
    err.replaceChildren();
    try {
      if ([...p1.input.value].length < 12) throw new Error('Use at least 12 characters. Four or five random words work well.');
      if (p1.input.value !== p2.input.value) throw new Error('The two passphrases are not the same.');
      const keyfile = useKf.checked ? await kf.digest() : '';
      if (useKf.checked && !keyfile) throw new Error('Choose a key file, or untick that option.');
      await working(go, 'Deriving keys', () => submit({ cred: { kind: 'passphrase', secret: p1.bytes(), keyfile }, strength: par.checked ? 'paranoid' : 'standard', recovery: rec.checked }));
    } catch (e) { if (e.code === 'gone') ended(); else err.replaceChildren(h('div.note.bad', {}, cap(e.message))); }
  });
  onEnter(p1.input, () => p2.input.focus());
  onEnter(p2.input, () => go.click());
  const el = h('div.narrow', {}, p1.el, p2.el,
    h('label.check', {}, rec, h('span', {}, 'Give me a recovery code', h('br'), h('span.dim', {}, 'A long code to write down on paper. Without it, a forgotten passphrase means the diary is gone for good.'))),
    h('label.check', {}, useKf, h('span', {}, 'Also require a key file', h('br'), h('span.dim', {}, 'A second factor: knowing the passphrase is then not enough.'))), kfBox,
    h('label.check', {}, par, h('span', {}, 'Paranoid key settings', h('br'), h('span.dim', {}, 'Guessing gets several times harder. Every unlock takes several seconds and needs 1 GB of free memory, which old computers may not have.'))),
    err, go);
  return { el, focus: () => p1.input.focus() };
}

function showCode(code, then) {
  S.gate = true; // nothing else is reachable until the code is written down
  const next = () => { S.gate = false; then(); };
  const last = code.split('-').pop();
  const typed = h('input', { type: 'text', id: 'typed', autocomplete: 'off', spellcheck: false, maxLength: 4 });
  const go = button('Continue', next, 'btn', { disabled: true });
  typed.addEventListener('input', () => { go.disabled = typed.value.trim().toUpperCase() !== last; });
  onEnter(typed, () => go.disabled || go.click());
  frame(h('section', {}, h('h2', {}, 'Recovery code'),
    h('p', {}, 'Write this down on paper and keep it away from the diary. It opens the diary without the passphrase, and it is shown only this once.'),
    h('div.code', {}, code),
    h('div.field.narrow', {}, h('label', { htmlFor: 'typed' }, 'Type the last four characters to show you have it'), typed), go));
  typed.focus();
}

// --- setup and unlock ----------------------------------------------------------

function welcome() {
  const form = newSecret('Create my diary', async ({ cred, strength, recovery }) => {
    const r = await rpc('create', { ...cred, strength, recovery });
    await refresh();
    if (r.code) showCode(r.code, enter); else await enter();
  });
  frame(h('section', {}, h('h2', {}, 'Bring your diary'),
    h('p', {}, 'Do you already have one, on a USB stick or in an exported file? Import it, and go on writing here.'), button('Import', importDiary, 'btn', { title: 'Ctrl+I' })),
  h('section', {}, h('h2', {}, 'New diary'),
    h('p', {}, 'Choose the passphrase that locks your diary. It is never stored anywhere, and nobody can reset it for you.'),
    h('p.dim', {}, 'The diary will be kept in ', S.dir), form.el));
  form.focus();
}

const WHY = {
  idle: 'The diary locked itself because nobody was using it.',
  drive: 'The drive with the diary was removed, so the diary was locked and its keys were wiped. Plug it back in to continue.',
  reload: 'The window was reloaded, so the diary was locked.',
};

function unlock(message, lost) {
  let recovery = false;
  const pass = secretField('Passphrase', { id: 'pass' }), kf = keyFileField('Key file');
  const code = h('input', { type: 'text', id: 'code', autocomplete: 'off', spellcheck: false, placeholder: 'XXXX-XXXX-XXXX-…' });
  const codeEl = h('div.field', { hidden: true }, h('label', { htmlFor: 'code' }, 'Recovery code'), code);
  kf.el.hidden = !S.info.keyfile;
  const err = h('div', { role: 'alert' });
  const go = button('Unlock', async () => {
    err.replaceChildren();
    try {
      if (!recovery && !pass.input.value) return pass.input.focus();
      const cred = recovery ? { kind: 'recovery', secret: b64(enc.encode(code.value)) } : { kind: 'passphrase', secret: pass.bytes(), keyfile: S.info.keyfile ? await kf.digest() : '' };
      if (!recovery && S.info.keyfile && !cred.keyfile) throw new Error('This diary also needs its key file.');
      await working(go, 'Unlocking', () => rpc('unlock', cred));
      await refresh();
      await enter();
      if (recovery) { await visit('vault'); notice('You came in with the recovery code. Choose a new passphrase below.'); document.getElementById('change')?.scrollIntoView(); }
    } catch (e) {
      if (e.code === 'gone') return ended();
      const wrong = /does not open/.test(e.message);
      err.replaceChildren(h('div.note.bad', {}, wrong ? (recovery ? 'That code does not open this diary.' : S.info.keyfile ? 'That passphrase and key file do not open this diary.' : 'That passphrase does not open this diary.') : cap(e.message)));
      if (!recovery) pass.input.select();
    }
  });
  const swap = button('Use the recovery code instead', () => {
    recovery = !recovery;
    pass.el.hidden = recovery; codeEl.hidden = !recovery; kf.el.hidden = recovery || !S.info.keyfile;
    swap.textContent = recovery ? 'Use the passphrase instead' : 'Use the recovery code instead';
    (recovery ? code : pass.input).focus();
  }, 'link');
  onEnter(pass.input, () => go.click());
  onEnter(code, () => go.click());
  if (S.info.error) {
    frame(h('section', {}, h('h2', {}, 'Cannot open'), h('div.note.bad', {}, cap(S.info.error))));
    return;
  }
  frame(h('section', {}, h('h2', {}, 'Locked'), message && h('div.note', {}, message), lost && h('div.note.bad', {}, 'The last few seconds of writing could not be saved.'),
    h('div.narrow', {}, pass.el, codeEl, kf.el, err, h('div.row', {}, go, S.info.recovery && swap))));
  pass.input.focus();
}

async function enter() {
  S.search = { words: '', dates: '' };
  S.page = 'write';
  await loadDays();
  await write(S.today);
  if (S.clock) notice(S.clock, true);
  checkProblems();
}

// The integrity check runs in the background after unlocking.
async function checkProblems() {
  const n = S.problems?.length || 0;
  if (n) showProblems();
  for (let ms = 1000, busy = true; busy; ms = Math.min(ms * 1.5, 10000)) {
    await new Promise((r) => setTimeout(r, ms));
    if (S.state !== 'open') return;
    try {
      const st = await rpc('status');
      busy = st.checking;
      if ((st.problems?.length || 0) > (S.problems?.length || 0)) { S.problems = st.problems; showProblems(); }
    } catch { return; }
  }
}
function showProblems() {
  const back = S.problems.filter((p) => p.kind === 'rescued').map((p) => p.text), n = S.problems.length - back.length;
  if (n) back.push(`The integrity check found ${plural(n, 'problem')}. See the Vault page.`);
  notice(back.join(' '), true);
}

function relock(why, lost = store.dirty) {
  S.state = 'locked'; S.days = []; S.gate = false;
  clearTimeout(store.timer);
  store.ed?.reset('');
  Object.assign(store, { ed: null, dirty: false, saving: null, failed: '', date: '' });
  document.querySelectorAll('dialog').forEach((d) => d.remove());
  rpc('status').then((s) => { Object.assign(S, s); if (s.state === 'new' && why !== 'drive') welcome(); else unlock(WHY[why], lost); }).catch(fail);
}

async function lockNow() {
  if (S.state !== 'open') return;
  if (!(await flush())) return;
  try { await rpc('lock'); } catch (e) { fail(e); }
}

function ended() {
  S.state = 'gone';
  store.ed = null; store.dirty = false;
  app.replaceChildren(h('section', {}, h('h2', {}, 'Closed'), h('p', {}, 'The diary is locked and the program has ended. You can close this window.')));
  window.close();
}

// --- writing -------------------------------------------------------------------

function saveState() {
  const e = document.getElementById('saved');
  if (e) e.textContent = store.failed ? 'NOT SAVED' : store.dirty || store.saving ? 'saving…' : 'saved';
  const w = document.getElementById('words');
  if (w && store.ed && store.ed.words !== null) w.textContent = plural(store.ed.words, 'word');
}

function edited() {
  store.dirty = true;
  saveState();
  const now = Date.now();
  store.since ||= now;
  clearTimeout(store.timer);
  store.timer = setTimeout(save, Math.max(0, Math.min(700, store.since + 3000 - now)));
}

function save() {
  if (store.saving) return store.saving;
  if (!store.dirty || !store.ed) return Promise.resolve(true);
  clearTimeout(store.timer);
  store.dirty = false; store.since = 0;
  const { date, ed } = store;
  store.saving = (async () => {
    try {
      const r = await rpc('save', { date, segs: ed.segs() });
      if (store.failed) document.querySelector('.notices')?.replaceChildren();
      store.failed = '';
      const w = document.getElementById('words');
      if (w && store.date === date) w.textContent = plural(r.words, 'word');
      const known = S.days.find((d) => d.date === date);
      if (known) known.words = r.words;
      if (!known !== !r.words) await loadDays(); // a day began, or became empty
      return true;
    } catch (e) {
      if (store.ed !== ed) return false;
      store.dirty = true;
      if (e.code === 'gone' || e.code === 'locked') { fail(e); return false; }
      if (store.failed !== e.message) notice('Your last changes are not saved yet: ' + e.message, true);
      store.failed = e.message;
      store.timer = setTimeout(save, 3000);
      return false;
    }
  })().finally(() => { store.saving = null; saveState(); if (store.dirty && !store.failed) edited(); });
  saveState();
  return store.saving;
}

// flush makes sure everything is on the drive before leaving the page.
async function flush() {
  for (let i = 0; i < 5 && (store.dirty || store.saving); i++) if (!(await save())) break;
  if (!store.dirty || !store.ed) return true;
  return ask('Your last changes could not be saved: ' + store.failed + '. Leave anyway and lose them?', 'Lose them', 'Stay').then((yes) => { if (yes) { store.dirty = false; store.failed = ''; clearTimeout(store.timer); } return yes; });
}

async function write(date = store.date || S.today, find) {
  if (!(await flush())) return;
  S.page = 'write';
  const live = S.settings.live;
  let r, broken;
  try { r = await rpc('load', { date, live }); } catch (e) { if (e.code) throw e; broken = cap(e.message) + '.'; r = { segs: [], updated: 0 }; }
  store.date = date;
  const today = localToday();
  const area = h('textarea', { ariaLabel: 'Diary entry', placeholder: S.readonly ? '' : date === today ? 'Dear diary…' : '', spellcheck: false, autocomplete: 'off', readOnly: S.readonly || !!broken });
  for (const [k, v] of Object.entries({ autocorrect: 'off', autocapitalize: 'off', 'data-gramm': 'false', 'data-enable-grammarly': 'false', 'data-lt-active': 'false', translate: 'no' })) area.setAttribute(k, v);
  const layer = h('div.layer', { ariaHidden: 'true' });
  const box = h('div.write' + (live ? '.live' : ''), { translate: false }, layer, area);
  const jump = h('input', { type: 'date', value: date, ariaLabel: 'Go to a date', min: '1900-01-01', max: '2999-12-31' });
  jump.style.width = '20ch';
  jump.addEventListener('change', () => { if (validDay(jump.value)) visit('write', jump.value); });
  const spelling = S.settings.spell !== 'off' && !area.readOnly;
  const nav = (d, label, title) => button(label, () => visit('write', d), 'btn small', { title, ariaLabel: title });
  frame(h('section', {},
    h('h2.split', {}, h('span', {}, longDate(date)), h('span.btns', {}, nav(step(date, -1), '←', 'Previous day (Alt+Left)'), nav(step(date, 1), '→', 'Next day (Alt+Right)'))),
    h('div.bar', {}, date === today ? h('span.tag', {}, 'today') : button('Go to today', () => visit('write', localToday()), 'link'),
      h('span.dim', { id: 'words' }, ''), h('span.dim', { id: 'saved', ariaLive: 'polite' }, ''), h('span.dim', { id: 'said', ariaLive: 'polite' }, ''), h('span.right', {}, jump)),
    broken && h('div.note.bad', {}, broken + ' Try the previous version below. Your other days are not affected.'),
    r.fallback && h('div.note.bad', {}, 'The latest version of this day was damaged. This is the version before it.'),
    box,
    h('div.under', {},
      !S.readonly && !broken && button('Insert time', stampTime, 'btn small', { title: 'F5' }),
      spelling && button('Spelling', () => store.ed.speller.near(-1), 'btn small', { title: 'Nearest mistake before the cursor (F7)' }),
      button('Previous version', () => previous(date), 'btn small'),
      !S.readonly && button('Delete this day', () => removeDay(date), 'btn small'))));
  const ed = new Editor({ area, layer, seal: (t) => rpc('seal', { t }), open: (s) => rpc('open', { s }), onedit: edited, onerror: fail });
  store.ed = ed; store.dirty = false; store.failed = '';
  ed.lag = S.settings.lag;
  ed.live = live;
  if (spelling) new Spelling({
    ed, view: new ListView(ed, box), say: (t) => say(cap(t)),
    check: (t) => rpc('spell', { t }), recheck: (s) => rpc('doubtful', { s }), suggest: (w) => rpc('suggest', { w }), learn: (w) => rpc('learn', { w }),
  });
  ed.load(r.segs);
  const known = S.days.find((d) => d.date === date);
  document.getElementById('words').textContent = known ? plural(known.words, 'word') : 'nothing written';
  if (find && !live) {
    ed.mark(locate(ed.text, find));
    area.focus({ preventScroll: true });
    if (ed.marks.length) area.setSelectionRange(ed.marks[0][0], ed.marks[0][0]);
  } else {
    area.focus({ preventScroll: true });
    area.setSelectionRange(ed.text.length, ed.text.length);
  }
}

// say shows a short message next to the word count for a moment.
let saying;
function say(text) {
  const e = document.getElementById('said');
  if (!e) return;
  e.textContent = text;
  clearTimeout(saying);
  saying = setTimeout(() => { e.textContent = ''; }, 4000);
}

// locate finds the search terms in a text, ignoring case and accents.
function locate(text, words) {
  const fold = (s) => s.normalize('NFD').replace(/\p{Mn}/gu, '').toLowerCase().replace(/ς/g, 'σ');
  let folded = '';
  const pos = [];
  let i = 0;
  for (const c of text) { const f = fold(c); for (let k = 0; k < f.length; k++) pos.push(i); folded += f; i += c.length; }
  pos.push(text.length);
  const out = [];
  for (const m of words.replace(/[“”„«»]/g, '"').matchAll(/(-?)"([^"]*)"?|(\S+)/g)) {
    const t = m[3] ? (m[3].length > 1 && m[3][0] === '-' ? '' : fold(m[3])) : m[1] ? '' : fold(m[2]).trim();
    if (!t) continue;
    for (let at = folded.replace(/[\n\t\u00a0]/g, ' ').indexOf(t); at >= 0; at = folded.replace(/[\n\t\u00a0]/g, ' ').indexOf(t, at + t.length)) out.push([pos[at], pos[at + t.length]]);
  }
  return out.sort((a, b) => a[0] - b[0]);
}

function stampTime() {
  const d = new Date();
  if (store.ed && !store.ed.area.readOnly) store.ed.insert(`${pad(d.getHours())}:${pad(d.getMinutes())} `);
}

async function toggleLive() {
  if (S.state !== 'open') return;
  await setSetting({ live: !S.settings.live });
  document.getElementById('tab-live')?.setAttribute('aria-pressed', String(S.settings.live));
  const { ed } = store;
  if (ed && S.page === 'write') {
    ed.area.closest('.write').classList.toggle('live', S.settings.live);
    ed.area.focus();
    await ed.setLive(S.settings.live);
  } else if (S.page === 'days' || S.page === 'search') { await loadDays(); await pages[S.page](); }
  statusLine();
}

async function previous(date) {
  try {
    if (!(await flush())) return;
    const live = S.settings.live, r = await rpc('previous', { date, live });
    const layer = h('div.layer'), area = h('textarea', { readOnly: true, ariaLabel: 'Previous version' });
    const d = dialog(h('h2', {}, 'Previous version'), h('p.dim', {}, `As it was on ${new Date(r.updated * 1000).toLocaleString()}, before you last worked on this day.`), h('div.write', {}, layer, area),
      h('br'), h('div.end', {}, button('Close', () => d.remove()), !S.readonly && button('Bring it back', async () => {
        d.remove();
        const { ed } = store;
        ed.area.readOnly = false;
        ed.before = [0, ed.text.length];
        ed.remember(false);
        const undos = ed.undos;
        ed.load(r.segs);
        if (!live) ed.undos = undos;
        edited();
      })));
    new Editor({ area, layer, onedit() {}, onerror() {} }).load(r.segs);
  } catch (e) { fail(e); }
}

async function removeDay(date) {
  if (!(await ask(`Delete everything written on ${longDate(date)}, including its previous version? This cannot be undone.`, 'Delete', 'Keep'))) return;
  clearTimeout(store.timer);
  await store.saving;
  store.dirty = false; store.ed = null; store.failed = '';
  try { await rpc('delete', { date }); await loadDays(); await write(date); notice('The day was deleted. Files you exported earlier are not affected.'); } catch (e) { fail(e); }
}

// --- days ------------------------------------------------------------------------

async function days(sel = S.sel) {
  await loadDays();
  const today = localToday();
  const byYear = {};
  for (const d of S.days) (byYear[d.date.slice(0, 4)] ||= []).push(d);
  byYear[today.slice(0, 4)] ||= [];
  const years = Object.keys(byYear).sort().reverse();
  sel = sel && byYear[sel.slice(0, 4)] ? sel : today.slice(0, 7);
  S.sel = sel;
  const year = sel.slice(0, 4), month = sel.slice(5, 7);
  const has = new Map(byYear[year].map((d) => [d.date, d]));
  const cal = (m) => {
    const mm = pad(m + 1), first = utc(`${year}-${mm}-01`), blanks = (first.getUTCDay() + 6) % 7, n = new Date(Date.UTC(+year, m + 1, 0)).getUTCDate();
    const count = byYear[year].filter((d) => d.date.slice(5, 7) === mm).length;
    return h('div.month', {}, button([h('span', {}, MONTHS[m]), h('span', {}, count ? String(count) : '')], () => days(month === mm ? year : `${year}-${mm}`), month === mm ? 'on' : '', { ariaPressed: String(month === mm) }),
      h('div.grid', {}, 'MTWTFSS'.split('').map((c) => h('span', {}, c)), Array.from({ length: blanks }, () => h('i')),
        Array.from({ length: n }, (_, i) => {
          const d = `${year}-${mm}-${pad(i + 1)}`;
          return button(String(i + 1), () => visit('write', d), [has.has(d) && 'has', d === today && 'now'].filter(Boolean).join(' '), { title: longDate(d) + (has.has(d) ? ` · ${plural(has.get(d).words, 'word')}` : '') });
        })));
  };
  const list = byYear[year].filter((d) => !month || d.date.slice(5, 7) === month).reverse();
  const title = month ? `${MONTHS[+month - 1]} ${year}` : year;
  frame(h('section', {}, h('h2', {}, year),
    h('div.years', {}, years.map((y) => button(`${y} (${byYear[y].length})`, () => days(y === today.slice(0, 4) ? today.slice(0, 7) : y), 'btn small' + (y === year ? ' on' : ''), { ariaPressed: String(y === year) }))),
    h('div.months', {}, MONTHS.map((_, m) => cal(m)))),
  h('section', {}, h('h2', {}, title), list.length ? list.map((d) => entry(d.date, d.words, [[{ t: d.title }]])) : h('p.dim', {}, `Nothing was written in ${title}. Pick a day above to start.`)));
}

function entry(date, words, snips, count, find) {
  return h('article', {}, h('header', {}, button(longDate(date), () => visitDay(date, find), 'link'), count ? h('span.tag', {}, plural(count, 'match').replace('matchs', 'matches')) : null, h('span.when', {}, plural(words, 'word'))),
    snips.map((s) => h('p' + (S.settings.live ? '.dim' : ''), {}, s.map((p) => (p.h ? h('mark', {}, p.t) : p.t)))));
}
async function visitDay(date, find) { if (await flush()) { store.ed = null; try { await write(date, find); } catch (e) { fail(e); } } }

// --- search ------------------------------------------------------------------------

async function search() {
  await loadDays();
  const words = h('input', { type: 'text', id: 'q', value: S.search.words, autocomplete: 'off', spellcheck: false, placeholder: 'sea "summer holiday" -rain' });
  const dates = h('input', { type: 'text', id: 'd', value: S.search.dates, autocomplete: 'off', spellcheck: false, placeholder: '2026-07 or dec 2026' });
  const out = h('div', { ariaLive: 'polite' });
  let timer, seq = 0;
  const run = async () => {
    S.search = { words: words.value, dates: dates.value };
    const mine = ++seq;
    let w = words.value.trim(), d = dates.value.trim();
    if (!d && /^\d{4}-\d\d(-\d\d)?$/.test(w)) [w, d] = ['', w]; // a date typed into the wrong box
    if (!w && !d) { out.replaceChildren(h('p.dim', {}, `Search ${plural(S.days.length, 'day')} by words, by date, or both.`)); return; }
    try {
      const r = await rpc('search', { words: w, dates: d, live: S.settings.live });
      if (mine !== seq) return;
      const span = !d ? '' : r.from === r.to ? ` on ${longDate(r.from)}` : ` between ${r.from || 'the beginning'} and ${r.to || 'now'}`;
      out.replaceChildren(h('p.dim', {}, r.total ? `${plural(r.total, 'day')} found${span}.` + (r.total > r.hits.length ? ` Showing the latest ${r.hits.length}.` : '') : `Nothing found${span}.`),
        ...r.hits.map((x) => entry(x.date, x.words, x.snips, x.count, w)));
    } catch (e) { if (mine !== seq) return; if (e.code) fail(e); else out.replaceChildren(h('p.dim', {}, cap(e.message))); }
  };
  for (const i of [words, dates]) { i.addEventListener('input', () => { clearTimeout(timer); timer = setTimeout(run, 150); }); onEnter(i, run); }
  frame(h('section', {}, h('h2', {}, 'Search'), h('div.cols', {}, h('div.field', {}, h('label', { htmlFor: 'q' }, 'Words'), words), h('div.field', {}, h('label', { htmlFor: 'd' }, 'Date'), dates)), out));
  words.focus(); words.select();
  await run();
}

// --- vault -------------------------------------------------------------------------

async function vault() {
  const st = await rpc('status');
  Object.assign(S, st);
  const s = S.settings;
  const select = (id, value, options, on) => { const e = h('select', { id }, options.map(([v, t]) => h('option', { value: v, selected: String(v) === String(value) }, t))); e.addEventListener('change', () => on(e.value)); return e; };
  const set = (label, dim, control) => h('div.set', {}, h('label', { htmlFor: control.id }, label, dim && h('br'), dim && h('span.dim', {}, dim)), control);
  const problems = h('div');
  const drawProblems = () => problems.replaceChildren(...(S.problems || []).map((p) => h('div.note', {}, h('p', {}, h('b', {}, p.date ? longDate(p.date) + '. ' : ''), p.text), p.date && button('Look at this day', () => visit('write', p.date), 'link'))));
  drawProblems();
  // proof asks who you are once more: the passphrase, and the key file if the diary uses one.
  const proof = () => {
    if (S.viaRecovery) return { focus() {}, cred: async () => ({ kind: 'passphrase', secret: '', keyfile: '' }) };
    const pass = secretField('Current passphrase', { id: 'cur' + Math.random() }), kf = S.info.keyfile && keyFileField('Current key file');
    return {
      el: h('div', {}, pass.el, kf && kf.el), input: pass.input, focus: () => pass.input.focus(),
      cred: async () => {
        const keyfile = kf ? await kf.digest() : '';
        if (kf && !keyfile) throw new Error('This diary also needs its key file.');
        return { kind: 'passphrase', secret: pass.bytes(), keyfile };
      },
    };
  };

  const verify = button('Check everything', () => working(verify, 'Checking', async () => {
    const r = await rpc('verify'); S.problems = r.problems; drawProblems();
    if (!r.problems.length) notice(`All ${plural(r.checked, 'day')} are intact and unaltered.`);
  }).catch(fail));
  const text = button('Save as text files', async () => {
    const p = await pick({ title: 'Where should the text files go?' });
    if (!p) return;
    const who = proof(), err = h('div', { role: 'alert' });
    const d = dialog(h('h2', {}, 'Save as text files'), h('div.note.bad', {}, 'These files are not encrypted. Anyone who gets hold of them can read them, and deleted files can often be recovered. For an encrypted file, cancel and press Ctrl+O.'), h('p', {}, p), who.el, err,
      h('div.end', {}, button('Cancel', () => d.remove()), (() => {
        const go = button('Save', () => working(go, 'Saving', async () => { const r = await rpc('savetext', { path: p, ...(await who.cred()) }); d.remove(); notice(`${plural(r.days, 'day')} saved as text in ${r.path}`); }).catch((e) => { if (e.code) { d.remove(); fail(e); } else err.replaceChildren(h('div.note.bad', {}, cap(e.message))); }));
        if (who.input) onEnter(who.input, () => go.click());
        return go;
      })()));
    who.focus();
  });

  const cur = proof();
  const change = newSecret('Change the passphrase', async ({ cred, strength, recovery }) => {
    const r = await rpc('changepass', { old: await cur.cred(), new: cred, strength, recovery });
    const done = async () => { await refresh(); await visit('vault'); notice('The passphrase was changed and every entry was encrypted again under new keys.'); };
    if (r.code) showCode(r.code, done); else await done();
  });
  const cur2 = proof();
  const code = button('Make a new recovery code', () => working(code, 'Deriving keys', async () => { const r = await rpc('newcode', await cur2.cred()); showCode(r.code, () => visit('vault')); }).catch(fail));
  const ro = S.readonly;

  const mine = h('div');
  const drawWords = async () => {
    const list = await rpc('words');
    mine.replaceChildren(h('p', {}, list.length ? 'You added these words to the dictionary. They are stored encrypted, like your entries.' : 'Words that you add to the dictionary while writing appear here. They are stored encrypted, like your entries.'),
      h('div.row', {}, list.sort((a, b) => a.localeCompare(b)).map((w) => h('span.word', {}, w, !ro && button('×', async () => { try { await rpc('forget', { w }); await drawWords(); } catch (e) { fail(e); } }, 'link', { ariaLabel: 'Remove ' + w })))));
  };
  await drawWords();

  const newer = await rpc('newer');
  const update = button(newer.found ? 'Update to ' + newer.found : 'Update', () => updating(newer.path));

  frame(
    h('section', {}, h('h2', {}, 'Import and export'),
      h('p', {}, 'Import brings in a diary from a USB stick, a folder or an exported file. Nothing you have here is lost: where a day was changed in both, both texts are kept.'),
      h('p', {}, 'Export puts the whole diary into one encrypted file, to take it to another computer or to keep as a backup. ' + opensWith()),
      h('div.row', {}, !ro && button('Import', importDiary, 'btn', { title: 'Ctrl+I' }), button('Export', exportDiary, 'btn', { title: 'Ctrl+O' }))),
    h('section', {}, h('h2', {}, 'Settings'),
      set('Live encryption', 'Encrypts each sentence as you finish it', select('live', s.live, [[false, 'Off'], [true, 'On']], () => toggleLive())),
      set('Encrypt a sentence', 'With live encryption on', select('lag', s.lag, [[false, 'at its full stop'], [true, 'at the next full stop']], (v) => setSetting({ lag: v === 'true' }))),
      set('Spelling', 'Checked inside this program, never online', select('spell', s.spell, [['en', 'English (US and UK)'], ['us', 'English (US)'], ['uk', 'English (UK)'], ['off', 'Off']], (v) => setSetting({ spell: v }))),
      set('Lock when idle', 'Also locks when the drive is removed', select('autolock', s.autolock, [[1, 'after 1 minute'], [2, 'after 2 minutes'], [5, 'after 5 minutes'], [10, 'after 10 minutes'], [30, 'after 30 minutes'], [0, 'never']], (v) => setSetting({ autolock: +v }))),
      set('Theme', '', select('theme', s.theme, THEMES.map((t) => [t, t]), (v) => setSetting({ theme: v }))),
      set('Text size', '', select('size', s.size, [14, 16, 18, 20, 24].map((n) => [n, n + ' px']), (v) => setSetting({ size: +v })))),
    h('section', {}, h('h2', {}, 'My words'), mine),
    h('section', {}, h('h2', {}, 'Text files, not encrypted'),
      h('p', {}, 'Your diary is yours. Save it as plain text, one file per day, in folders by year and month. Everyone can read these files, without a passphrase, and they cannot be imported again. For an encrypted file, use Export at the top of this page.'), text),
    h('section', {}, h('h2', {}, 'Integrity'), h('p', {}, 'Every file is checked each time you unlock. Damage, tampering, swapped, missing and rolled-back files are all noticed.'), problems, verify),
    !ro && h('section', { id: 'change' }, h('h2', {}, 'Change passphrase'), h('p', {}, 'This makes new keys and encrypts every entry again. Files you exported earlier keep their old passphrase.'), h('div.narrow', {}, cur.el), change.el),
    !ro && h('section', {}, h('h2', {}, 'Recovery code'), h('p', {}, S.info.recovery ? 'This diary has a recovery code. Making a new one disables the old one.' : 'This diary has no recovery code. If you forget the passphrase, it cannot be opened.'), h('div.narrow', {}, cur2.el), code),
    h('section', {}, h('h2', {}, 'The program'),
      h('p', {}, `This is version ${S.version}. `, newer.found ? `Version ${newer.found} is ready in ${newer.path}.` : 'It never goes online, so it does not look for new versions there.'),
      newer.can ? update : h('p.dim', {}, newer.installed ? 'This copy was installed on this computer. Update it the way you installed it, like your other programs. Your diary stays as it is.' : 'This copy cannot update itself. Replace its files by hand, but not the folder "diary".')),
    h('section', {}, h('h2', {}, 'Where it is'), h('p', {}, S.dir), button('Lock and quit', quit)));
}

// place is a dialog that asks for a location and does something with it.
function place({ title, label, value = '', about, extra, action, doing, choose, ext, changed, run }) {
  const path = h('input', { type: 'text', id: 'place', value, spellcheck: false, autocomplete: 'off' }), err = h('div', { role: 'alert' });
  const set = (p) => { path.value = p; err.replaceChildren(); changed?.(); };
  const go = button(action, () => go.disabled || working(go, doing, async () => {
    err.replaceChildren();
    if (!path.value.trim()) return path.focus();
    if (await flush()) await run(path.value);
  }).catch((e) => {
    if (e.code) { d.remove(); return fail(e); }
    err.replaceChildren(h('div.note.bad', {}, cap(e.message)));
    if (e.at) e.at.select(); else path.select();
  }));
  const look = button('Look for it', async () => { const p = await pick({ title: choose, ext }); if (p) { set(p); go.focus(); } else path.focus(); });
  const d = dialog(h('h2', {}, title), h('div.field', {}, h('label', { htmlFor: 'place' }, label), path), extra, about && h('p.dim', {}, about),
    err, h('div.end', {}, button('Cancel', () => d.busy || d.remove()), look, go));
  path.addEventListener('input', () => changed?.());
  onEnter(path, () => go.click());
  path.focus(); path.select();
  // offer fills the location in, unless something was typed meanwhile.
  return { d, path, go, set, offer: (p) => { if (p && !path.value && d.isConnected) { set(p); if (document.activeElement === path) path.select(); } } };
}

// importDiary brings in another diary: into an empty program as it is, and into
// an open diary day by day.
function importDiary() {
  if (S.readonly) return notice('This drive is write-protected, so nothing can be imported.', true);
  const empty = S.state === 'new';
  const pass = secretField('Its passphrase', { id: 'ipass' }), kf = keyFileField('Its key file');
  const code = h('input', { type: 'text', id: 'icode', autocomplete: 'off', spellcheck: false, placeholder: 'XXXX-XXXX-XXXX-…' });
  const codeEl = h('div.field', {}, h('label', { htmlFor: 'icode' }, 'Its recovery code'), code);
  const swap = button('Use the recovery code instead', () => { recovery = !recovery; draw(); }, 'link');
  const secrets = h('div'), found = h('div', { ariaLive: 'polite' }, h('p.dim', {}, 'Looking for diaries…'));
  let need = null, recovery = false;
  const draw = () => {
    secrets.replaceChildren(...(!need ? [] : [h('p', {}, empty ? 'Enter the passphrase of that diary. It stays the same here.' : 'That diary has a passphrase of its own. Your diary here keeps the one it has.'),
      ...(recovery ? [codeEl] : [pass.el, need.file && kf.el]), need.recovery && h('p', {}, swap)].filter(Boolean)));
    swap.textContent = recovery ? 'Use the passphrase instead' : 'Use the recovery code instead';
    found.hidden = !!need;
    if (need) (recovery ? code : pass.input).focus();
  };
  const p = place({
    title: 'Import', label: 'Where is the diary?', action: 'Import', doing: 'Importing', choose: 'Choose a diary folder or an exported file', ext: ['.diary', '.zip'],
    extra: [found, secrets], changed: () => { if (need) { need = null; pass.input.value = code.value = ''; draw(); } },
    about: 'Paste the path of an exported file, of a diary folder, or simply of the USB stick. It is only read, and nothing on it changes.',
    run: async (path) => {
      const field = recovery ? code : pass.input;
      if (need && !field.value) return field.focus();
      const cred = !need ? { kind: 'passphrase', secret: '', keyfile: '' } : recovery ? { kind: 'recovery', secret: b64(enc.encode(code.value)) } : { kind: 'passphrase', secret: pass.bytes(), keyfile: need.file ? await kf.digest() : '' };
      let r;
      try { r = await rpc('import', { path, ...cred }); } catch (e) {
        if (e.code?.startsWith('key')) { need = { file: e.code.includes('file'), recovery: e.code.includes('recovery') }; recovery = false; return draw(); }
        if (/does not open/.test(e.message)) e.message = recovery ? 'That code does not open that diary.' : need?.file ? 'That passphrase and key file do not open that diary.' : 'That passphrase does not open that diary.';
        if (need && !e.code) e.at = field;
        throw e;
      }
      p.d.remove();
      const lost = r.unreadable ? ` ${cap(plural(r.unreadable, 'day'))} could not be read, because the files are damaged.` : '';
      if (empty) {
        await refresh();
        await enter();
        if (recovery) { await visit('vault'); document.getElementById('change')?.scrollIntoView(); }
        notice(`Your diary is here now, with ${plural(r.added.length, 'day')}.${lost} ` + (recovery ? 'You used the recovery code, so choose a new passphrase below.' : 'It opens with the same passphrase as before.'), !!lost);
        return;
      }
      if (S.state !== 'open') return;
      await loadDays();
      await visit(S.page); // the open page may show a day that has changed
      const parts = [r.added.length && `${plural(r.added.length, 'day')} added`, r.updated.length && `${plural(r.updated.length, 'day')} updated`, r.combined.length && `${plural(r.combined.length, 'day')} changed in both, so both texts were kept (${r.combined.join(', ')})`].filter(Boolean);
      notice((parts.length ? `Imported: ${parts.join('; ')}.` : 'There was nothing new to import.') + lost, !!lost);
    },
  });
  for (const i of [pass.input, code]) onEnter(i, () => p.go.click());
  rpc('sources').then((list) => {
    const rows = h('div.list.short', {}, list.map((f) => button(`${f.path}  ·  ${new Date(f.changed * 1000).toLocaleString([], { dateStyle: 'medium', timeStyle: 'short' })}`, () => { p.set(f.path); p.go.focus(); }, '')));
    arrows(rows, p.path);
    found.replaceChildren(...(list.length ? [h('p.dim', {}, 'Found here, the latest first:'), rows] : [h('p.dim', {}, 'No other diary was found in the usual places.')]));
    if (list.length) p.offer(list[0].path);
  }).catch(() => found.replaceChildren());
}

// opensWith says what an exported file needs: what the diary needs right now.
const opensWith = () => `It opens only with your passphrase${S.info.keyfile ? ' and key file' : ''}${S.info.recovery ? ', or with your recovery code' : ''}.`;

// exportDiary writes the whole diary into one encrypted file.
function exportDiary() {
  const quick = h('div.row');
  const p = place({
    title: 'Export', label: 'Where should the file go?', action: 'Export', doing: 'Exporting', choose: 'Where should the file go?', extra: quick,
    about: 'Choose a folder or a USB stick. The file is encrypted. ' + opensWith() + ' On the other computer, start portableDiary and choose Import.',
    run: async (path) => {
      const r = await rpc('export', { path });
      p.d.remove();
      S.settings = (await rpc('status')).settings || S.settings; // it remembers the location
      notice(`${cap(plural(r.days, 'day'))} exported to ${r.path}. The file was checked and is complete.` + (r.lost ? ` But ${plural(r.lost, 'day')} could not be read from the drive and ${r.lost === 1 ? 'is' : 'are'} missing.` : ''), !!r.lost);
    },
  });
  rpc('exportto').then((r) => {
    quick.replaceChildren(...r.places.map((x) => button(x.name, () => { p.set(x.path); p.go.focus(); }, 'btn small')));
    p.offer(r.to);
  }).catch(() => {});
}

// updating asks where the new version is, installs it and starts it.
function updating(found = '') {
  const p = place({
    title: 'Update', label: 'Where is the new version?', value: found, action: 'Update', doing: 'Updating', choose: 'Choose the new version', ext: ['.zip'],
    about: 'Paste the path of the zip file, or of the folder it is in. The program checks that the new version is genuine, locks the diary, and starts again. Your diary is not changed.',
    run: async (path) => {
      const { version } = await rpc('update', { path });
      S.state = 'gone';
      store.ed = null; store.dirty = false;
      p.d.remove();
      app.replaceChildren(h('section', {}, h('h2', {}, 'Updated'), h('p', {}, `Version ${version} is starting in a new window. You can close this one if it stays open.`)));
      setTimeout(() => window.close(), 1500);
    },
  });
}

async function quit() { if (await flush()) try { await rpc('quit'); } catch { ended(); } }

function help() {
  const k = (keys, text) => h('div.set', {}, h('span', {}, text), h('span', {}, keys.split(' ').map((x) => [h('kbd', {}, x), ' '])));
  frame(h('section', {}, h('h2', {}, 'Keys'), k('Ctrl E', 'Live encryption on or off'), k('Ctrl L', 'Lock now'), k('Ctrl F', 'Search'), k('Ctrl D', 'Days'), k('Ctrl S', 'Save now (it also saves by itself)'), k('Ctrl I', 'Import a diary'), k('Ctrl O', 'Export the diary'), k('F5', 'Insert the time'), k('Alt ←', 'Previous day'), k('Alt →', 'Next day'), k('F2', 'Open the encrypted sentence at the cursor'), k('F7', 'Correct the nearest misspelled word before the cursor'), k('Shift F7', 'The same, after the cursor')),
    h('section', {}, h('h2', {}, 'Live encryption'), h('ul.dots', {},
      h('li', {}, 'When you type the full stop, the sentence is encrypted and only its ciphertext stays on the screen. A question mark, an exclamation mark or a new line works too.'),
      h('li', {}, 'Backspace over the full stop to get the sentence back and correct it.'),
      h('li', {}, 'Double-click an encrypted sentence, or just type inside it, to open it. It closes again when you leave it.'),
      h('li', {}, 'Lists and search results hide everything except the words you searched for.'))),
    h('section', {}, h('h2', {}, 'Spelling'), h('ul.dots', {},
      h('li', {}, 'Misspelled words are underlined. Select one, for example with Shift and the arrow keys, and a list of corrections opens. A right click on the word does the same.'),
      h('li', {}, 'Choose with the up and down arrows and press Enter. Esc closes the list, and typing replaces the word.'),
      h('li', {}, 'While you are writing, F7 is quickest: it goes to the last mistake, and after Enter the cursor is back where you were. Press F7 again to go further back.'),
      h('li', {}, 'The last entry in the list adds a word, such as a name, to your own dictionary.'),
      h('li', {}, 'With live encryption, an encrypted sentence is underlined if something in it may be misspelled. F7 opens it, and it closes again after the correction.'))),
    h('section', {}, h('h2', {}, 'Searching'), h('ul.dots', {},
      h('li', {}, 'All words must appear. Put a phrase in "quotes", and a minus before a word to exclude it. Capitals and accents do not matter.'),
      h('li', {}, 'Dates can be 2026, 2026-07, 24/12/2026, dec 2026, yesterday, last month, or a range like 2026-01..2026-03.'))),
    h('section', {}, h('h2', {}, 'USB stick and computer'), h('ul.dots', {},
      h('li', {}, 'To take your diary to another computer, connect the stick there, start portableDiary, choose Import and enter where the stick is. A diary on a connected stick is usually found by itself.'),
      h('li', {}, 'Without the stick, choose Export here, carry the file over, and import it there.'),
      h('li', {}, 'You can go on writing in both places. Import again, in either direction, to bring them together. Days that are only on one side are added, and later changes are taken over. If a day was changed on both sides, both texts are kept.'),
      h('li', {}, 'An import never deletes anything. A day that you deleted on one side has to be deleted on the other side, too.'),
      h('li', {}, 'The versions of the program do not have to be the same. If a diary comes from a version that is too new, the program says so and changes nothing.'))),
    h('section', {}, h('h2', {}, 'Updating the program'), h('ul.dots', {},
      h('li', {}, 'Your diary is the folder called "diary". A new version of the program does not contain one, so it cannot overwrite yours.'),
      h('li', {}, 'Open the Vault, choose Update, and paste the path of the zip file or of the folder it is in. If a new version lies where the last one came from, next to the program or in your downloads, it is found by itself.'),
      h('li', {}, 'Only genuine versions are installed. If anything goes wrong, the old version stays.'),
      h('li', {}, 'If an older copy of your diary ends up on top of a newer one, the program notices when you unlock and puts the newer text back.'))),
    h('section', {}, h('h2', {}, 'How it is protected'), h('ul.dots', {},
      h('li', {}, 'Your passphrase goes through Argon2id and then scrypt, which makes guessing slow and expensive.'),
      h('li', {}, 'Every day is encrypted three times under independent keys: AES-256-GCM, then XChaCha20-Poly1305, then Twofish-256. HMAC-SHA-512 seals the result against changes.'),
      h('li', {}, 'File names are scrambled and sizes rounded, so the drive does not show which days you wrote on.'),
      h('li', {}, 'What it cannot do is protect you from a computer that is already spied on. A keylogger sees what you type. On a computer you do not trust, write as little as you can.'))));
}

// --- dialogs -------------------------------------------------------------------------

function dialog(...content) {
  const was = document.activeElement, at = was?.selectionStart != null && [was.selectionStart, was.selectionEnd];
  const d = h('dialog', {}, ...content);
  d.remove = () => {
    if (!d.isConnected) return;
    if (d.open) d.close();
    HTMLElement.prototype.remove.call(d);
    // Chrome gives the focus back, but not the cursor, and then typing does nothing.
    if (!was?.isConnected || ![was, document.body].includes(document.activeElement)) return;
    was.blur();
    was.focus({ preventScroll: true });
    if (at) was.setSelectionRange(...at);
  };
  d.addEventListener('cancel', (e) => { e.preventDefault(); if (!d.busy) d.remove(); });
  d.addEventListener('close', () => { if (d.busy && d.isConnected) d.showModal(); else d.remove(); });
  document.body.append(d);
  d.showModal();
  return d;
}

function ask(text, yes, no) {
  return new Promise((done) => {
    const d = dialog(h('p', {}, text), h('div.end', {}, button(no, () => { done(false); d.remove(); }, 'btn', { autofocus: true }), button(yes, () => { done(true); d.remove(); })));
    d.addEventListener('close', () => done(false));
  });
}

// arrows lets the arrow keys move through the buttons of a list, starting from
// the field above it.
function arrows(list, from) {
  const move = (e) => {
    const by = { ArrowDown: 1, ArrowUp: -1 }[e.key], all = [...list.querySelectorAll('button')];
    if (!by || !all.length) return;
    e.preventDefault();
    const i = all.indexOf(document.activeElement) + by;
    if (i < 0) from.focus(); else all[Math.min(i, all.length - 1)].focus();
  };
  list.addEventListener('keydown', move);
  from.addEventListener('keydown', (e) => { if (e.key === 'ArrowDown') move(e); });
}

// pick lets the user choose a folder, or a file with one of the endings, on this computer.
function pick({ title, ext }) {
  return new Promise((done) => {
    const path = h('input', { type: 'text', ariaLabel: 'Location', spellcheck: false, autocomplete: 'off' });
    const list = h('div.list'), places = h('div.row'), err = h('div.dim', { role: 'alert' });
    const finish = (v) => { done(v); d.remove(); };
    const show = async (p) => {
      try {
        const r = await rpc('browse', { path: p });
        const join = (n) => (r.path.endsWith(r.sep) ? r.path : r.path + r.sep) + n;
        const inside = list.contains(document.activeElement);
        path.value = r.path; err.textContent = '';
        places.replaceChildren(...r.places.map((x) => button(x.name, () => show(x.path), 'btn small')));
        list.replaceChildren(...[r.parent && button('↑ ..', () => show(r.parent), ''), ...r.dirs.map((n) => button(n + r.sep, () => show(join(n)), '')),
          ...(ext ? r.files.filter((n) => ext.some((x) => n.toLowerCase().endsWith(x))).map((n) => button(n, (e) => { path.value = join(n); list.querySelectorAll('.on').forEach((x) => x.classList.remove('on')); e.currentTarget.classList.add('on'); choose.focus(); }, '')) : [])].filter(Boolean));
        list.scrollTop = 0;
        if (inside) list.querySelector('button')?.focus();
      } catch (e) { if (e.code) { d.remove(); fail(e); } else err.textContent = e.message; }
    };
    const choose = button('Choose', () => finish(path.value.trim() || null));
    const d = dialog(h('h2', {}, title), places, h('div.field', {}, path), list, err, h('div.end', {}, button('Cancel', () => finish(null)), choose));
    d.addEventListener('close', () => done(null));
    onEnter(path, () => show(path.value.trim()));
    arrows(list, path);
    show('');
  });
}

// --- start ----------------------------------------------------------------------------

document.addEventListener('keydown', (e) => {
  const mod = (e.ctrlKey || e.metaKey) && !e.altKey && !e.shiftKey, k = letter(e);
  const free = !S.gate && !document.querySelector('dialog[open]'), open = S.state === 'open' && free;
  const does = (f) => { e.preventDefault(); if (open && !e.repeat) f(); };
  if (e.key === 'F5' || (mod && k === 'r')) return does(() => { if (e.key === 'F5') stampTime(); }); // a reload would lock the diary
  if (mod && k === 'l') { e.preventDefault(); return lockNow(); }
  if (mod && k === 'e') return does(toggleLive);
  if (mod && k === 'f') return does(() => visit('search'));
  if (mod && k === 'd') return does(() => visit('days'));
  if (mod && k === 'o') return does(exportDiary);
  if (mod && k === 'i') { e.preventDefault(); if (!e.repeat && free && (open || S.state === 'new')) importDiary(); return; }
  if (mod && (k === 's' || k === 'p')) return does(() => { if (k === 's') save(); });
  if (e.altKey && !e.ctrlKey && (e.key === 'ArrowLeft' || e.key === 'ArrowRight')) return does(() => { if (S.page === 'write') visit('write', step(store.date, e.key === 'ArrowLeft' ? -1 : 1)); });
});

// Using the window keeps the diary open; walking away locks it.
let touched = 0;
for (const t of ['keydown', 'pointermove', 'wheel']) document.addEventListener(t, () => {
  if (S.state === 'open' && Date.now() - touched > 15000) { touched = Date.now(); rpc('touch').catch(() => {}); }
}, { passive: true });

// With live encryption on, looking away covers the text.
let idleSeal;
const cover = () => { if (S.settings.live && store.ed) store.ed.scan(true); };
window.addEventListener('blur', () => { document.body.classList.add('away'); cover(); });
window.addEventListener('focus', () => document.body.classList.remove('away'));
document.addEventListener('keydown', () => { clearTimeout(idleSeal); idleSeal = setTimeout(cover, 20000); });
window.addEventListener('beforeunload', (e) => { if (store.dirty || store.saving) { save(); e.preventDefault(); } });

// At midnight, offer a new page instead of silently writing into yesterday's.
let day = localToday();
setInterval(() => {
  const now = localToday();
  if (now === day) return;
  const was = day;
  day = now; S.today = now;
  if (S.state === 'open' && S.page === 'write' && store.date === was) {
    notice(`It is now ${longDate(now)}. You are still writing in yesterday's page.`);
    document.querySelector('.notices .note span')?.append(' ', button('Open today', () => visit('write', now), 'link'));
  }
}, 15000);

(async () => {
  try {
    await connect();
    listen((e) => {
      if (e.e === 'locked' || (e.e === 'hello' && !e.open && S.state === 'open')) { S.why = e.why; if (e.why !== 'quit') relock(e.why); }
      else if (e.e === 'gone' && S.state !== 'gone') ended();
    });
    await refresh();
  } catch (e) {
    app.replaceChildren(h('section', {}, h('h2', {}, 'Cannot connect'), h('div.note.bad', {}, e.message)));
    return;
  }
  if (S.state === 'new') welcome(); else unlock(S.why === 'reload' ? WHY.reload : S.fresh ? `The program was updated to version ${S.version}. Unlock your diary as usual.` : '');
})();
