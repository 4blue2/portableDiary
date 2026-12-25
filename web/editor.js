// The writing area. With live encryption on, every finished sentence is sent to
// the program, encrypted there with the full cipher cascade, and only the
// ciphertext comes back. The page then holds the ciphertext, not the sentence.
//
// The text area contains ordinary text. "Seals" are the ranges of it that show
// ciphertext in place of a sentence. A seal is exactly as long as the sentence
// it stands for, so the cursor and everything around it stay where they are.
import { spans } from './sentences.js';

const el = (tag, cls, text) => { const e = document.createElement(tag); if (cls) e.className = cls; e.textContent = text; return e; };

// glyphs shows n characters of the actual ciphertext, in groups of five.
export function glyphs(token, n) {
  let out = '', k = 52; // skip the record header
  for (let i = 0; i < n; i++) out += i % 6 === 5 && i < n - 1 ? ' ' : token[k++];
  return out;
}

// letter says which letter is meant by a key pressed with Ctrl. On a keyboard for
// another alphabet, S gives σ or ы, and then its place on the keyboard counts.
export const letter = (e) => (/[^\x00-\x7f]/.test(e.key) && /^Key[A-Z]$/.test(e.code) ? e.code[3] : e.key).toLowerCase();

const HISTORY = 200;

export class Editor {
  constructor({ area, layer, seal, open, onedit, onerror }) {
    Object.assign(this, { area, layer, askSeal: seal, askOpen: open, onedit, onerror });
    this.live = this.lag = false;
    this.reset('');
    const on = (t, f) => area.addEventListener(t, f);
    on('beforeinput', (e) => this.beforeInput(e));
    on('input', () => this.afterInput());
    on('compositionstart', () => { this.composing = true; });
    on('compositionend', () => { this.composing = false; this.scan(); });
    on('keydown', (e) => this.keydown(e));
    on('keyup', () => this.moved());
    on('mouseup', () => setTimeout(() => this.moved()));
    on('dblclick', () => this.openAt(area.selectionStart));
    on('copy', () => this.copying());
    on('cut', () => this.copying());
    on('paste', (e) => this.paste(e));
    for (const t of ['dragstart', 'drop']) on(t, (e) => { if (this.seals.length || t === 'drop' && this.live) e.preventDefault(); });
  }

  reset(text, seals = []) {
    this.text = text;
    this.seals = seals;
    this.pending = [];
    this.marks = [];
    this.wrong = []; // misspelled words, kept up to date by spelling.js
    this.edge = -1; // where the cursor was left by the last edit
    this.undos = [];
    this.redos = [];
    this.queue = [];
    this.running = false;
    this.epoch = (this.epoch || 0) + 1; // invalidates answers still under way
    this.area.value = text;
    this.render();
  }

  // load takes an entry as pieces: readable text, or sealed sentences.
  load(segs) {
    let text = '';
    const seals = [];
    for (const g of segs) {
      if (g.s) {
        seals.push({ a: text.length, b: text.length + g.n, tok: g.s, soft: !!g.soft, bad: !!g.bad });
        text += glyphs(g.s, g.n);
      } else text += g.p;
    }
    this.reset(text, seals);
    this.look();
  }

  // look asks for the spelling to be checked again after the text has changed.
  look() { this.speller?.refresh(); }

  // segs is the reverse of load, for saving.
  segs() {
    const out = [];
    let i = 0;
    for (const x of this.seals) {
      if (x.a > i) out.push({ p: this.text.slice(i, x.a) });
      out.push({ s: x.tok });
      i = x.b;
    }
    if (i < this.text.length) out.push({ p: this.text.slice(i) });
    return out;
  }

  get words() { return this.seals.length ? null : (this.text.match(/\S+/g) || []).length; }
  get sel() { return [this.area.selectionStart, this.area.selectionEnd]; }

  // --- input ---------------------------------------------------------------

  beforeInput(e) {
    this.before = this.sel;
    const type = e.inputType;
    if (type === 'historyUndo' || type === 'historyRedo') {
      e.preventDefault();
      this.travel(type === 'historyUndo');
      return;
    }
    if (this.composing || e.isComposing) return; // cannot be intercepted, see afterInput
    const op = { type, data: type === 'insertLineBreak' || type === 'insertParagraph' ? '\n' : e.data ?? e.dataTransfer?.getData('text/plain') ?? '' };
    if (this.running || this.hits(op).length) {
      e.preventDefault();
      this.enqueue(op);
    }
  }

  afterInput() {
    const old = this.text, now = this.area.value, caret = this.area.selectionEnd;
    if (old === now) return;
    // Work out which range changed. The cursor resolves ambiguous cases.
    let from = Math.min(this.before ? this.before[0] : caret, caret);
    let oldEnd = old.length - (now.length - caret), newEnd = caret;
    if (oldEnd < from || old.slice(0, from) !== now.slice(0, from) || old.slice(oldEnd) !== now.slice(newEnd)) {
      from = 0;
      while (from < old.length && from < now.length && old[from] === now[from]) from++;
      oldEnd = old.length; newEnd = now.length;
      while (oldEnd > from && newEnd > from && old[oldEnd - 1] === now[newEnd - 1]) { oldEnd--; newEnd--; }
    }
    const cut = this.seals.filter((x) => from === oldEnd ? from > x.a && from < x.b : from < x.b && oldEnd > x.a && !(from <= x.a && oldEnd >= x.b));
    if (cut.length) {
      // Input that could not be intercepted hit a sealed sentence. Take it
      // back rather than lose the sentence, and open it for the next try.
      this.area.value = old;
      this.area.setSelectionRange(from, from);
      this.enqueue({ type: 'open', seals: cut });
      return;
    }
    this.remember(newEnd - oldEnd === 1 && !/\s/.test(now.slice(from, newEnd)));
    const removed = old.slice(from, oldEnd);
    this.shift(from, oldEnd, newEnd);
    this.text = now;
    this.changed(from, removed);
  }

  changed(at, removed) {
    this.marks = [];
    // A line break ended this sentence. With the break gone, it opens again.
    const soft = removed.startsWith('\n') && this.seals.find((x) => x.soft && x.b === at);
    if (soft) this.enqueue({ type: 'open', seals: [soft] });
    else if (this.lag && removed && this.live) {
      const last = this.lastClosed(this.sel[0]);
      if (last && last.tok) this.enqueue({ type: 'open', seals: [last] });
    }
    this.edge = this.sel[1];
    this.render();
    this.onedit();
    this.scan();
    this.look();
  }

  // shift moves all ranges after an edit and drops those that were deleted.
  shift(from, oldEnd, newEnd) {
    const d = newEnd - oldEnd;
    const move = (l) => l.filter((x) => {
      if (x.b <= from) return true;
      if (x.a < oldEnd) return false;
      x.a += d; x.b += d;
      return true;
    });
    this.seals = move(this.seals);
    this.pending = move(this.pending);
    this.wrong = move(this.wrong);
  }

  // hits lists the seals an operation would cut into, which must be opened first.
  hits(op) {
    const [a, b] = this.range(op);
    const inserts = op.type.startsWith('insert') && !/^\s/.test(op.data);
    return this.seals.filter((x) => a === b
      ? (a > x.a && a < x.b) || (x.soft && a === x.b && inserts)
      : a < x.b && b > x.a && !(a <= x.a && b >= x.b));
  }

  range({ type, at }) {
    if (at) return at;
    const [s, t] = this.sel;
    if (s !== t || !type.startsWith('delete')) return [s, t];
    const left = this.text.slice(0, s), right = this.text.slice(s);
    const len = (str, re) => (str.match(re) || [''])[0].length;
    if (type === 'deleteWordBackward') return [s - len(left.slice(-400), /(?:[\p{L}\p{N}_]+|[^\s\p{L}\p{N}_]+|^)\s*$/u), s];
    if (type === 'deleteWordForward') return [s, s + len(right.slice(0, 400), /^\s*(?:[\p{L}\p{N}_]+|[^\s\p{L}\p{N}_]+)?/u)];
    if (/LineBackward$/.test(type)) return [Math.min(left.lastIndexOf('\n') + 1, Math.max(0, s - 1)), s];
    if (/LineForward$/.test(type)) { const n = right.indexOf('\n'); return [s, n < 0 ? this.text.length : s + Math.max(1, n)]; }
    if (type === 'deleteContentForward') return [s, s + len(right, /^[\s\S]/u)];
    return [s - len(left.slice(-2), /[\s\S]$/u), s];
  }

  // Operations that need the program run one after another. Keys pressed
  // meanwhile line up behind them, so fast typing never gets out of order.
  enqueue(op) {
    this.queue.push(op);
    if (!this.running) this.run();
  }

  async run() {
    this.running = true;
    const epoch = this.epoch;
    try {
      while (this.queue.length && epoch === this.epoch) await this.perform(this.queue.shift());
    } catch (e) {
      if (epoch === this.epoch) { this.queue = []; this.onerror(e); }
    }
    if (epoch === this.epoch) { this.running = false; this.scan(); }
  }

  async perform(op) {
    if (op.type === 'open') {
      await this.unseal(op.seals);
      if (op.caret !== undefined) this.area.setSelectionRange(op.caret, op.caret);
      op.done?.();
      return;
    }
    if (op.at && this.text.slice(...op.at) !== op.was) return; // no longer there
    const epoch = this.epoch;
    for (let hit; (hit = this.hits(op)).length;) {
      await this.unseal(hit);
      if (epoch !== this.epoch) return;
    }
    const [a, b] = this.range(op);
    this.replace(a, b, op.type.startsWith('delete') ? '' : op.data, op.parts);
    if (op.back === undefined) return;
    const back = op.back >= b ? op.back + op.data.length - (b - a) : Math.min(op.back, a);
    this.area.setSelectionRange(back, back);
  }

  // correct replaces the word at x. The cursor then goes back to where the
  // writing was going on, if that is given.
  correct(x, word, back) { this.enqueue({ type: 'insertReplacementText', data: word, at: [x.a, x.b], was: this.text.slice(x.a, x.b), back }); }

  // opened opens one sealed sentence and waits until that is done.
  opened(x) { return new Promise((done) => this.enqueue({ type: 'open', seals: [x], caret: x.a + 1, done })); }

  replace(a, b, data, parts = []) {
    if (a === b && !data) return;
    this.remember(false);
    const removed = this.text.slice(a, b), end = a + data.length;
    this.shift(a, b, end);
    this.text = this.text.slice(0, a) + data + this.text.slice(b);
    this.seals = this.seals.concat(parts.map((x) => ({ ...x, a: x.a + a, b: x.b + a }))).sort((x, y) => x.a - y.a);
    this.area.value = this.text;
    this.area.setSelectionRange(end, end);
    this.changed(a, removed);
  }

  // insert puts text at the cursor, as if it had been typed.
  insert(data) { this.enqueue({ type: 'insertText', data }); this.area.focus(); }

  // --- sealing ---------------------------------------------------------------

  // lastClosed finds the last finished sentence before pos, sealed or not.
  lastClosed(pos) {
    let best = null;
    const see = (x) => { if (x.b <= pos && (!best || x.b > best.b)) best = x; };
    this.seals.forEach(see);
    for (const [g, h] of this.gaps()) for (const x of spans(this.text.slice(g, h))) if (!x.open) see({ a: g + x.a, b: g + x.b });
    return best;
  }

  gaps() {
    const taken = [...this.seals, ...this.pending].sort((x, y) => x.a - y.a), out = [];
    let i = 0;
    for (const x of taken) { if (x.a > i) out.push([i, x.a]); i = Math.max(i, x.b); }
    if (i < this.text.length) out.push([i, this.text.length]);
    return out;
  }

  // scan seals every sentence that is finished, and every other one the cursor
  // is not in. With all set, it seals everything.
  async scan(all = false) {
    if (!this.live || this.composing || this.running) return;
    const here = !all && document.activeElement === this.area;
    const keep = here && this.lag ? this.lastClosed(this.sel[0]) : null;
    const jobs = [];
    for (const [g, h] of this.gaps()) {
      for (const x of spans(this.text.slice(g, h))) {
        const job = { a: g + x.a, b: g + x.b, soft: x.soft, reach: x.open ? h : g + x.b };
        if (here && this.inUse(job)) continue;
        if (keep && !keep.tok && keep.a === job.a) continue;
        job.text = this.text.slice(job.a, job.b);
        jobs.push(job);
      }
    }
    if (!jobs.length) return;
    this.pending.push(...jobs);
    const epoch = this.epoch;
    let tokens;
    try {
      tokens = await this.askSeal(jobs.map((j) => j.text));
    } catch (e) {
      if (epoch === this.epoch) { this.pending = []; this.onerror(e); }
      return;
    }
    if (epoch !== this.epoch) return;
    const live = this.live && !this.composing;
    let done = 0;
    jobs.forEach((j, i) => {
      if (!this.pending.includes(j)) return; // edited meanwhile
      this.pending.splice(this.pending.indexOf(j), 1);
      j.reach = j.b;
      if (!live || this.text.slice(j.a, j.b) !== j.text || (here && !j.soft && this.inUse(j))) return;
      this.swap(j.a, j.b, glyphs(tokens[i].s, j.b - j.a));
      this.seals.push({ a: j.a, b: j.b, tok: tokens[i].s, soft: j.soft, bad: !!tokens[i].bad });
      this.wrong = this.wrong.filter((x) => x.b <= j.a || x.a >= j.b);
      done++;
    });
    jobs.forEach((j) => { j.text = ''; });
    if (done) {
      this.seals.sort((x, y) => x.a - y.a);
      this.undos = []; this.redos = []; // they held the sentence in the clear
      this.render();
    }
    this.look(); // it forgets what is sealed now
  }

  // inUse tells whether the cursor is in a sentence. Right behind its full stop
  // counts as out: that is the moment it gets sealed.
  inUse(x) {
    const [s, t] = this.sel;
    return x.soft ? s <= x.reach && t >= x.a : s < x.b && t > x.a;
  }

  // swap exchanges text for something of the same length, cursor untouched.
  swap(a, b, text) {
    const { selectionStart, selectionEnd, selectionDirection } = this.area;
    this.area.setRangeText(text, a, b, 'preserve');
    // Despite its name, "preserve" would leave the replaced text selected.
    this.area.setSelectionRange(selectionStart, selectionEnd, selectionDirection);
    this.text = this.area.value;
  }

  async unseal(list) {
    const epoch = this.epoch;
    const texts = await this.askOpen(list.map((x) => x.tok));
    if (epoch !== this.epoch) return;
    list.forEach((x, i) => {
      if (!this.seals.includes(x) || texts[i].length !== x.b - x.a) return;
      this.seals.splice(this.seals.indexOf(x), 1);
      this.swap(x.a, x.b, texts[i]);
    });
    this.render();
    this.look();
  }

  openAt(pos) {
    const x = this.seals.find((y) => pos >= y.a && pos <= y.b);
    if (x) this.enqueue({ type: 'open', seals: [x], caret: Math.max(x.a + 1, Math.min(pos, x.b - 1)) });
  }

  // setLive switches live encryption for the whole text.
  async setLive(on) {
    this.live = on;
    if (on) return this.scan();
    this.pending = [];
    if (this.seals.length) this.enqueue({ type: 'open', seals: [...this.seals] });
  }

  moved() {
    if (this.edge >= 0 && this.sel[1] !== this.edge) { this.edge = -1; this.render(); }
    if (this.live) this.scan();
    this.speller?.moved();
  }

  // --- clipboard, undo, keys -------------------------------------------------

  // Sealed sentences are copied as ciphertext, always as a whole. Pasting them
  // back in this window restores them; anywhere else they are just noise.
  copying() {
    let [s, t] = this.sel;
    this.clip = null;
    if (s === t) return;
    const inside = this.seals.filter((x) => x.a < t && x.b > s);
    if (!inside.length) return;
    s = Math.min(s, inside[0].a); t = Math.max(t, inside[inside.length - 1].b);
    this.area.setSelectionRange(s, t);
    this.clip = { text: this.text.slice(s, t), parts: inside.map((x) => ({ ...x, a: x.a - s, b: x.b - s })) };
  }

  paste(e) {
    if (this.area.readOnly || (!this.live && !this.seals.length)) return;
    e.preventDefault();
    const data = e.clipboardData.getData('text/plain').replace(/\r\n?/g, '\n');
    if (data) this.enqueue({ type: 'insertFromPaste', data, parts: this.clip && this.clip.text === data ? this.clip.parts : [] });
  }

  remember(typing) {
    const now = Date.now();
    if (!(typing && this.undos.length && now - this.typed < 1500)) {
      const [s, t] = this.before || this.sel;
      this.undos.push({ text: this.text, seals: this.seals.map((x) => ({ ...x })), s, t });
      if (this.undos.length > HISTORY) this.undos.shift();
    }
    this.typed = typing ? now : 0;
    this.redos = [];
  }

  travel(back) {
    if (this.running || this.composing) return;
    const from = back ? this.undos : this.redos, to = back ? this.redos : this.undos;
    const st = from.pop();
    if (!st) return;
    const [s, t] = this.sel;
    to.push({ text: this.text, seals: this.seals.map((x) => ({ ...x })), s, t });
    this.text = st.text; this.seals = st.seals; this.pending = []; this.marks = []; this.wrong = []; this.typed = 0;
    this.area.value = st.text;
    this.area.setSelectionRange(st.s, st.t);
    this.render();
    this.onedit();
    this.look();
  }

  keydown(e) {
    const mod = e.ctrlKey || e.metaKey, k = letter(e);
    if (mod && !e.altKey && (k === 'z' || k === 'y')) {
      e.preventDefault();
      if (!this.area.readOnly) this.travel(k === 'z' && !e.shiftKey);
    } else if (e.key === 'F2') {
      e.preventDefault();
      this.openAt(this.area.selectionStart);
    } else if (e.key === 'Tab' && !mod && !e.altKey && !e.shiftKey && this.area.selectionStart !== 0 && this.text[this.area.selectionStart - 1] === '\n') {
      e.preventDefault();
      this.insert('  ');
    }
  }

  // mark highlights search terms until the next edit.
  mark(ranges) {
    this.marks = ranges;
    this.render();
    this.layer.querySelector('mark')?.scrollIntoView({ block: 'center' });
  }

  // render draws the layer behind the text area. It gives the area its height,
  // and it is what you see of the text whenever something is sealed.
  render() {
    // The word being typed is not underlined before it is finished.
    const typing = (x) => x.a < this.edge && x.b >= this.edge && this.sel[0] === this.edge && this.sel[1] === this.edge;
    const styled = [...this.seals.map((x) => ({ a: x.a, b: x.b, tag: 'span', cls: x.bad ? 'seal bad' : 'seal', x })), ...(this.seals.length ? [] : this.marks.map(([a, b]) => ({ a, b, tag: 'mark' }))),
      ...this.wrong.filter((x) => !typing(x)).map((x) => ({ a: x.a, b: x.b, tag: 'span', cls: 'bad', x }))].sort((x, y) => x.a - y.a);
    const parts = [];
    let i = 0;
    for (const x of styled) {
      if (x.a < i) continue;
      if (x.a > i) parts.push(this.text.slice(i, x.a));
      const node = el(x.tag, x.cls, this.text.slice(x.a, x.b));
      node.stands = x.x; // what a right click on it is about
      parts.push(node);
      i = x.b;
    }
    parts.push(this.text.slice(i) + ' ');
    this.layer.replaceChildren(...parts);
    this.area.classList.toggle('ghost', this.seals.length > 0);
  }
}
