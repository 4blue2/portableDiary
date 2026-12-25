// Run with: node --test web/test/
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { spans } from '../sentences.js';

// --- a minimal text area, enough to drive the editor without a browser -------
class Area {
  constructor() { this.v = ''; this.selectionStart = this.selectionEnd = 0; this.on = {}; this.readOnly = false; this.classList = { toggle() {} }; }
  get value() { return this.v; }
  set value(x) { this.v = x; this.selectionStart = this.selectionEnd = x.length; }
  setSelectionRange(a, b) { this.selectionStart = a; this.selectionEnd = b; }
  // As the HTML standard has it: "preserve" snaps a cursor inside or at the end
  // of the range to the range's edges, which selects the replaced text.
  setRangeText(t, a, b) {
    assert.equal(t.length, b - a, 'swaps must keep the length');
    this.v = this.v.slice(0, a) + t + this.v.slice(b);
    if (this.selectionStart > a && this.selectionStart <= b) this.selectionStart = a;
    if (this.selectionEnd > a && this.selectionEnd <= b) this.selectionEnd = b;
  }
  addEventListener(t, f, first) { (this.on[t] ||= [])[first ? 'unshift' : 'push'](f); }
  focus() { globalThis.document.activeElement = this; }
  fire(t, e = {}) {
    let stopped = false, halted = false;
    for (const f of this.on[t] || []) if (!halted) f({ preventDefault() { stopped = true; }, stopImmediatePropagation() { halted = true; }, ...e });
    return !stopped;
  }
  native(from, to, data) { this.v = this.v.slice(0, from) + data + this.v.slice(to); this.selectionStart = this.selectionEnd = from + data.length; this.fire('input'); }
  type(text) {
    for (const c of text) {
      const type = c === '\n' ? 'insertLineBreak' : 'insertText';
      if (this.fire('beforeinput', { inputType: type, data: c === '\n' ? null : c })) this.native(this.selectionStart, this.selectionEnd, c);
    }
  }
  back(n = 1) {
    while (n--) {
      if (!this.fire('beforeinput', { inputType: 'deleteContentBackward', data: null })) continue;
      const [s, t] = [this.selectionStart, this.selectionEnd];
      if (s !== t) this.native(s, t, ''); else if (s) this.native(s - 1, s, '');
    }
  }
}
globalThis.document = { activeElement: null, createElement: () => ({}) };
const { Editor, letter } = await import('../editor.js');

// Delays are counted in event loop turns, not in milliseconds.
const turn = () => new Promise((r) => setImmediate(r));
const wait = async (n) => { while (n-- > 0) await turn(); };
function setup({ live = true, lag = false, delay = 0 } = {}) {
  const area = new Area(), store = new Map(), errors = [];
  let n = 0, calls = 0;
  const slow = async (f) => { calls++; await wait(delay); const r = f(); calls--; return r; };
  const ed = new Editor({
    area, layer: { replaceChildren() {}, querySelector() {} }, onedit() {}, onerror: (e) => errors.push(e),
    seal: (ts) => slow(() => ts.map((t) => { const k = (`#${++n}#`).padEnd(52, "=") + "QWERTYUIOP".repeat(Math.ceil(t.length / 10) + 1); store.set(k, t); return { s: k }; })),
    open: (ks) => slow(() => ks.map((k) => store.get(k))),
  });
  ed.live = live; ed.lag = lag;
  area.focus();
  const settle = async () => {
    for (let quiet = 0, i = 0; quiet < 3; i++) {
      assert.ok(i < 5000, 'the editor never comes to rest');
      await turn();
      quiet = calls || ed.running || ed.pending.length ? 0 : quiet + 1;
    }
  };
  const full = () => ed.segs().map((g) => (g.s ? store.get(g.s) : g.p)).join('');
  const clear = () => ed.segs().map((g) => (g.s ? '█' : g.p)).join('');
  return { area, ed, settle, full, clear, errors };
}

test('sentence rules match the program', () => {
  const cases = JSON.parse(readFileSync(new URL('../../internal/live/testdata/sentences.json', import.meta.url), 'utf8'));
  for (const c of cases) {
    const want = [];
    let i = 0;
    for (const s of c.segs) { if (!s.p) want.push([i, i + s.t.length, !!s.s]); i += s.t.length; }
    assert.deepEqual(spans(c.text).map((x) => [x.a, x.b, x.soft]), want, c.name);
  }
});

test('a shortcut works on the keyboard of any alphabet', () => {
  for (const [key, code, want] of [
    ['s', 'KeyS', 's'], ['S', 'KeyS', 's'], ['σ', 'KeyS', 's'], ['Σ', 'KeyS', 's'], ['ы', 'KeyS', 's'], ['ד', 'KeyS', 's'], ['س', 'KeyS', 's'],
    ['z', 'KeyY', 'z'], ['o', 'KeyS', 'o'], [';', 'KeyQ', ';'], // German, Dvorak and Greek
    ['é', 'Digit2', 'é'], ['F5', 'F5', 'f5'], ['Enter', 'Enter', 'enter'], ['Dead', 'KeyE', 'dead'],
  ]) assert.equal(letter({ key, code }), want, `${key} on ${code}`);
});

test('undo works with a Greek keyboard', async () => {
  const t = setup({ live: false });
  t.area.type('One two');
  await t.settle();
  t.ed.insert('! ');
  await t.settle();
  assert.equal(t.area.value, 'One two! ');
  const press = (key, code, shiftKey = false) => t.area.fire('keydown', { key, code, ctrlKey: true, shiftKey });
  assert.ok(!press('ζ', 'KeyZ'), 'the browser must not undo by itself');
  assert.equal(t.area.value, 'One two');
  press('Ζ', 'KeyZ', true);
  assert.equal(t.area.value, 'One two! ');
});

test('a sentence is sealed at its full stop and opened by backspace', async () => {
  const t = setup();
  t.area.type('Dear diary. Today was fine');
  await t.settle();
  assert.equal(t.clear(), '█ Today was fine');
  assert.ok(!t.area.value.includes('Dear'), 'the plain sentence must leave the page');
  t.area.type('.');
  await t.settle();
  assert.equal(t.clear(), '█ █');
  t.area.back();
  await t.settle();
  assert.equal(t.clear(), '█ Today was fine');
  t.area.back(4);
  t.area.type('good.');
  await t.settle();
  assert.equal(t.clear(), '█ █');
  assert.equal(t.full(), 'Dear diary. Today was good.');
  assert.equal(t.ed.undos.length, 0, 'undo must not keep the sentence');
});

test('fast typing and held backspace stay in order on a slow computer', async () => {
  const t = setup({ delay: 5 });
  t.area.type('One. Two. Three.');
  await t.settle(); await t.settle();
  t.area.back(3);
  t.area.type('ee! Four.');
  await t.settle(); await t.settle(); await t.settle();
  assert.equal(t.full(), 'One. Two. Three! Four.');
  assert.equal(t.clear(), '█ █ █ █');
});

test('typing inside a sealed sentence opens it in place', async () => {
  const t = setup();
  t.area.type('I like cofee. Yes.');
  await t.settle();
  t.area.setSelectionRange(9, 9);
  t.area.type('f');
  await t.settle();
  assert.equal(t.clear(), 'I like coffee. █');
  assert.equal(t.area.selectionStart, 10);
  t.area.setSelectionRange(19, 19);
  t.area.fire('keyup');
  await t.settle();
  assert.equal(t.clear(), '█ █');
  assert.equal(t.full(), 'I like coffee. Yes.');
});

test('line breaks end a sentence too, and removing them opens it', async () => {
  const t = setup();
  t.area.type('Shopping list\n- milk\n');
  await t.settle();
  assert.equal(t.clear(), '█\n█\n');
  t.area.back();
  await t.settle();
  assert.equal(t.clear(), '█\n- milk');
  assert.equal(t.full(), 'Shopping list\n- milk');
});

test('an unfinished sentence sealed on blur can be continued', async () => {
  const t = setup();
  t.area.type('Then I went');
  t.ed.scan(true);
  await t.settle();
  assert.equal(t.clear(), '█');
  t.area.type(' home.');
  await t.settle();
  assert.equal(t.full(), 'Then I went home.');
  assert.ok(!t.area.value.includes('home'));
});

test('deleting a selection removes whole seals and opens cut ones', async () => {
  const t = setup();
  t.area.type('Alpha. Bravo. Charlie.');
  await t.settle();
  t.area.setSelectionRange(3, 17);
  t.area.back();
  await t.settle();
  assert.equal(t.full(), 'Alprlie.');
});

test('cut and paste moves sealed sentences', async () => {
  const t = setup();
  t.area.type('First. Second. ');
  await t.settle();
  t.area.setSelectionRange(2, 7); // sloppy selection
  t.area.fire('cut');
  const [s, e] = t.ed.sel, copied = t.area.value.slice(s, e);
  assert.ok(!copied.includes('First'));
  t.area.back();
  t.area.setSelectionRange(t.area.value.length, t.area.value.length);
  t.area.fire('paste', { clipboardData: { getData: () => copied } });
  await t.settle();
  assert.equal(t.full(), 'Second. First. ');
});

test('input that cannot be intercepted never destroys a sealed sentence', async () => {
  const t = setup();
  t.area.type('Precious words. ');
  await t.settle();
  t.area.setSelectionRange(5, 5);
  t.ed.before = [5, 5];
  t.area.native(5, 9, 'x');
  await t.settle();
  assert.equal(t.full(), 'Precious words. ');
});

test('sealing one sentence later', async () => {
  const t = setup({ lag: true });
  t.area.type('One. Two');
  await t.settle();
  assert.equal(t.clear(), 'One. Two');
  t.area.type('.');
  await t.settle();
  assert.equal(t.clear(), '█ Two.');
  t.area.back();
  await t.settle();
  assert.equal(t.clear(), 'One. Two');
  assert.equal(t.full(), 'One. Two');
});

test('switching live encryption on and off keeps the text', async () => {
  const t = setup({ live: false });
  const text = 'Hello there. It is 3.14 o\'clock!\n\nNew line… and more';
  t.area.type(text);
  await t.settle();
  assert.equal(t.clear(), text);
  document.activeElement = null;
  t.ed.setLive(true);
  await t.settle();
  assert.equal(t.clear(), '█ █\n\n█ █');
  t.ed.setLive(false);
  await t.settle();
  assert.equal(t.clear(), text);
});

test('undo and redo', async () => {
  const t = setup({ live: false });
  t.area.type('one two');
  t.area.back(3);
  t.ed.travel(true); t.ed.travel(true); t.ed.travel(true);
  assert.equal(t.area.value, 'one two');
  t.ed.travel(false); t.ed.travel(false); t.ed.travel(false);
  assert.equal(t.area.value, 'one ');
});

test('random editing never loses or scrambles text', async () => {
  let seed = 7;
  const rnd = (n) => (seed = (seed * 1103515245 + 12345) & 0x7fffffff) % n;
  for (let round = 0; round < 400; round++) {
    const t = setup({ delay: round % 4, lag: round % 3 === 0 });
    let model = '';
    for (let step = 0; step < 25; step++) {
      const [s, e] = t.ed.sel;
      const kind = rnd(5);
      if (kind < 3) {
        const w = ['Hi there. ', 'why? ', 'line\n', 'ab', 'Größe 3.5. ', '🎉 ok! '][rnd(6)];
        // typed as units, like a browser reports emoji from the picker
        for (const c of w) {
          const type = c === '\n' ? 'insertLineBreak' : 'insertText';
          if (t.area.fire('beforeinput', { inputType: type, data: c === '\n' ? null : c })) t.area.native(t.area.selectionStart, t.area.selectionEnd, c);
        }
        await t.settle();
        model = model.slice(0, s) + w + model.slice(e);
      } else if (kind === 3 && model) {
        const a = rnd(model.length + 1), b = Math.min(model.length, a + rnd(12));
        if (/[\ud800-\udbff]$/.test(model.slice(0, a)) || /[\ud800-\udbff]$/.test(model.slice(0, b)) || a === b) continue;
        t.area.setSelectionRange(a, b);
        t.area.back();
        await t.settle();
        model = model.slice(0, a) + model.slice(b);
      } else {
        const a = rnd(model.length + 1);
        if (/[\ud800-\udbff]$/.test(model.slice(0, a))) continue;
        t.area.setSelectionRange(a, a);
        t.area.fire('keyup');
        if (rnd(2)) await t.settle();
      }
      assert.equal(t.full(), model, `round ${round} step ${step}`);
      assert.equal(t.area.value.length, model.length);
      assert.deepEqual(t.errors, []);
    }
  }
});

// --- spelling ----------------------------------------------------------------

const { Spelling } = await import('../spelling.js');
const WRONG = { teh: ['the', 'ten'], beleive: ['believe'], wierd: ['weird'], xqzt: [] };

async function spelling(text, opts = {}) {
  const e = setup({ live: false, ...opts }), own = new Set(), said = [], seen = [];
  const find = (t) => [...t.matchAll(/[a-z]+/gi)].filter((m) => WRONG[m[0].toLowerCase()] && !own.has(m[0])).flatMap((m) => [m.index, m.index + m[0].length]);
  const { askSeal, askOpen } = e.ed;
  e.ed.askSeal = async (ts) => (await askSeal(ts)).map((x, i) => ({ ...x, bad: find(ts[i]).length > 0 }));
  let list = null;
  const sp = new Spelling({
    ed: e.ed, delay: 1, view: { show: (m) => { list = m; }, hide: () => { list = null; } }, say: (t) => said.push(t),
    check: async (ls) => { seen.push(...ls); await turn(); return ls.map(find); },
    recheck: async (ks) => (await askOpen(ks)).map((t) => find(t).length > 0),
    suggest: async (w) => { await turn(); return WRONG[w.toLowerCase()]; }, learn: async (w) => { own.add(w); },
  });
  const rest = async () => { for (let i = 0; i < 4; i++) { await e.settle(); await new Promise((r) => setTimeout(r, 12)); await sp.settled(); } };
  if (text) { e.ed.load([{ p: text }]); e.area.setSelectionRange(text.length, text.length); }
  await rest();
  const key = async (k, more = {}) => { const went = e.area.fire('keydown', { key: k, stopImmediatePropagation() {}, ...more }); await turn(); e.area.fire('keyup', { key: k }); await rest(); return went; };
  // quick presses keys without waiting for anything, like fast typing does.
  const quick = async (...keys) => {
    for (const k of keys) {
      if (e.area.fire('keydown', { key: k }) && (k.length === 1 || k === 'Enter')) e.area.type(k === 'Enter' ? '\n' : k);
      e.area.fire('keyup', { key: k });
    }
    await rest();
  };
  const select = async (a, b) => { e.area.setSelectionRange(a, b); e.area.fire('keyup'); await rest(); };
  return { ...e, sp, own, said, seen, rest, key, quick, select, list: () => list, items: () => list && list.items.filter((x) => !x.extra).map((x) => x.text), words: () => e.ed.wrong.map((x) => e.ed.text.slice(x.a, x.b)) };
}

test('mistakes are found, and follow the text while it is edited', async () => {
  const t = await spelling('I beleive it.\nTeh end');
  assert.deepEqual(t.words(), ['beleive', 'Teh']);
  t.area.setSelectionRange(0, 0);
  t.area.type('So ');
  assert.deepEqual(t.words(), ['beleive', 'Teh'], 'the underlines move at once');
  await t.rest();
  assert.deepEqual(t.words(), ['beleive', 'Teh']);
  for (const _ of 'So ') t.area.fire('beforeinput', { inputType: 'historyUndo' });
  await t.rest();
  assert.deepEqual([t.ed.text, ...t.words()], ['I beleive it.\nTeh end', 'beleive', 'Teh']);
});

test('selecting a misspelled word opens the list, and the keyboard is enough to use it', async () => {
  const t = await spelling('see teh cat');
  await t.select(4, 6);
  assert.equal(t.list(), null, 'half a word');
  await t.select(4, 7);
  assert.deepEqual([t.items(), t.list().on], [['the', 'ten'], 0]);
  await t.key('ArrowDown');
  assert.equal(t.list().on, 1);
  await t.key('ArrowUp'); await t.key('ArrowUp');
  assert.equal(t.list().on, 2, 'round to "add"');
  await t.key('ArrowDown');
  assert.equal(await t.key('Enter'), false, 'Enter must not reach the text');
  assert.deepEqual([t.ed.text, ...t.ed.sel, t.list(), ...t.words()], ['see the cat', 7, 7, null]);
  t.area.fire('beforeinput', { inputType: 'historyUndo' });
  await t.rest();
  assert.equal(t.ed.text, 'see teh cat');
});

test('the selection may include the space or full stop, which stay', async () => {
  const t = await spelling('a teh. b');
  await t.select(1, 7);
  assert.deepEqual(t.items(), ['the', 'ten']);
  await t.key('Enter');
  assert.equal(t.ed.text, 'a the. b');
});

test('Esc closes the list and it stays closed', async () => {
  const t = await spelling('teh cat');
  await t.select(0, 3);
  await t.key('Escape');
  t.area.fire('keyup'); await t.rest();
  assert.equal(t.list(), null);
  assert.deepEqual(t.ed.sel, [0, 3]);
  assert.equal(await t.key('Enter'), true, 'Enter is an ordinary key again');
  await t.select(5, 5); await t.select(0, 3);
  assert.ok(t.list(), 'selecting it again opens it again');
  t.area.type('x'); await t.rest();
  assert.deepEqual([t.ed.text, t.list()], ['x cat', null]);
});

test('without suggestions Enter does no harm', async () => {
  const t = await spelling('xqzt');
  await t.select(0, 4);
  assert.deepEqual([t.items(), t.list().on], [[], -1]);
  await t.key('Enter');
  assert.deepEqual([t.ed.text, t.list()], ['xqzt', null]);
});

test('F7 corrects the last mistake and returns to the end', async () => {
  const t = await spelling('teh wierd cat, I beleive so ');
  await t.key('F7');
  assert.deepEqual(t.items(), ['believe']);
  await t.key('Enter');
  assert.deepEqual([t.ed.text, ...t.ed.sel], ['teh wierd cat, I believe so ', 28, 28]);
  await t.key('F7'); await t.key('F7');
  assert.deepEqual(t.items(), ['the', 'ten'], 'pressed twice, it skips one');
  await t.key('Escape');
  assert.deepEqual(t.ed.sel, [28, 28]);
  await t.key('F7', { shiftKey: true });
  assert.deepEqual(t.items(), ['the', 'ten'], 'forwards it goes round to the start');
  await t.key('Enter'); await t.key('F7'); await t.key('Enter'); await t.key('F7');
  assert.deepEqual([t.ed.text, t.list(), ...t.said], ['the weird cat, I believe so ', null, 'No spelling mistakes']);
});

test('a word is not underlined while it is being typed', async () => {
  const t = await spelling('');
  const drawn = () => t.ed.wrong.filter((x) => !(x.a < t.ed.edge && x.b >= t.ed.edge)).length;
  t.area.type('teh'); await t.rest();
  assert.equal(drawn(), 0);
  t.area.type(' '); await t.rest();
  assert.equal(drawn(), 1);
});

test('own words', async () => {
  const t = await spelling('xqzt and Xqzt');
  await t.select(0, 4); await t.key('ArrowDown'); await t.key('Enter');
  assert.deepEqual([[...t.own], t.words()], [['xqzt'], ['Xqzt']]);
});

test('with live encryption only the sentence is marked, and F7 opens it for the correction', async () => {
  const t = await spelling('', { live: true, delay: 2 });
  t.area.type('I beleive it. All is well. ');
  await t.rest();
  assert.equal(t.clear(), '█ █ ');
  assert.deepEqual([t.ed.wrong.length, ...t.ed.seals.map((x) => x.bad)], [0, true, false]);
  assert.ok(!JSON.stringify([...t.sp.known, ...t.sp.missing]).includes('beleive'), 'the checker forgets sealed text');
  await t.key('F7');
  assert.equal(t.clear(), 'I beleive it. █ ');
  assert.deepEqual(t.items(), ['believe']);
  await t.key('Enter');
  assert.equal(t.clear(), '█ █ ');
  assert.equal(t.full(), 'I believe it. All is well. ');
  assert.deepEqual([...t.ed.sel, ...t.ed.seals.map((x) => x.bad)], [27, 27, false, false]);
  assert.ok(!JSON.stringify([...t.sp.known, ...t.sp.missing]).includes('believe'));
  t.area.type('Teh end.'); await t.rest();
  await t.key('F7'); await t.key('ArrowUp'); await t.key('Enter');
  assert.deepEqual([[...t.own], t.full(), t.clear()], [['Teh'], 'I believe it. All is well. Teh end.', '█ █ █']);
  assert.ok(t.ed.seals.every((x) => !x.bad));
});

test('correcting while the program is slow never changes the wrong text', async () => {
  const t = await spelling('teh cat and teh dog', { delay: 20 });
  t.area.setSelectionRange(0, 3);
  t.area.fire('keyup');
  t.area.setSelectionRange(0, 0);
  t.area.type('My ');
  await t.rest();
  assert.deepEqual([t.ed.text, t.list()], ['My teh cat and teh dog', null]);
});

test('keys pressed before the list has opened wait for it', async () => {
  const t = await spelling('teh wierd cat ');
  await t.quick('F7', 'Enter');
  assert.deepEqual([t.ed.text, ...t.ed.sel], ['teh weird cat ', 14, 14]);
  await t.quick('F7', 'ArrowDown', 'Enter', '!');
  assert.equal(t.ed.text, 'ten weird cat !');
  await t.quick('F7', 'Enter', 'a', 'b');
  assert.deepEqual([t.ed.text, ...t.said], ['ten weird cat !ab', 'No spelling mistakes'], 'nothing to correct: no stray line break, no lost letters');

  const u = await spelling('see teh cat');
  u.area.setSelectionRange(4, 7);
  await u.quick('Enter'); // even before the arrow key was released
  assert.equal(u.ed.text, 'see the cat');
  u.area.setSelectionRange(4, 7);
  await u.quick('x', 'y');
  assert.equal(u.ed.text, 'see xy cat');

  const w = await spelling('a teh b');
  await w.quick('F7', 'n', 'o');
  assert.equal(w.ed.text, 'a no b', 'typing replaces the word');

  for (const slow of [0, 3, 15]) {
    const v = await spelling('', { live: true, delay: slow });
    v.area.type('I beleive it. All is well. ');
    await v.quick('F7', 'Enter', 'S', 'o', '.');
    assert.equal(v.full(), 'I believe it. All is well. So.');
    assert.equal(v.clear(), '█ █ █');
  }
});

test('if the program does not answer, the keyboard is not blocked', async () => {
  const t = await spelling('teh cat ');
  t.sp.suggest = async () => { throw new Error('gone'); };
  await t.quick('F7', 'Enter');
  await t.quick('o', 'k');
  assert.ok(t.ed.text.includes('ok') && !t.ed.text.includes('\n'), t.ed.text);
});

test('text that arrives without a key, as from dictation, waits for the list too', async () => {
  for (const pause of [0, 5, 20]) {
    const t = await spelling('teh cat ');
    const { suggest } = t.sp;
    t.sp.suggest = async (w) => { await new Promise((r) => setTimeout(r, 40)); return suggest(w); };
    t.area.fire('keydown', { key: 'F7' });
    t.area.fire('keydown', { key: 'Enter' });
    await new Promise((r) => setTimeout(r, pause));
    t.area.type('🙂');
    t.area.type('ok');
    await new Promise((r) => setTimeout(r, 80));
    await t.rest();
    assert.equal(t.ed.text, 'the cat 🙂ok', `after ${pause} ms`);
  }
});
