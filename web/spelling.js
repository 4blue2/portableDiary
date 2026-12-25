// Spell checking for the editor. The program finds the mistakes and knows the
// corrections; this keeps the underlines in place and runs the list of
// suggestions, which works without a mouse:
//
//   select a misspelled word    its list opens
//   F7, Shift+F7                 list for the nearest mistake before or after the cursor
//   up, down, Enter, Esc         choose, correct, close
//
// The cursor stays in the text the whole time, so typing always goes there.
export class Spelling {
  constructor({ ed, check, recheck, suggest, learn, view, say, delay = 150 }) {
    Object.assign(this, { ed, check, recheck, suggest, learn, view, say, delay });
    this.known = new Map(); // line -> where its mistakes are
    this.missing = new Set();
    this.menu = null; // the open list: { x, word, items, on, back }
    this.turn = 0;
    this.asking = -1; // the word whose suggestions are on their way
    this.nearing = false; // F7 is looking for a mistake
    this.held = []; // keys pressed meanwhile
    ed.speller = this;
    ed.area.addEventListener('keydown', (e) => this.keydown(e), true);
    ed.area.addEventListener('beforeinput', (e) => this.beforeInput(e), true);
    ed.area.addEventListener('contextmenu', (e) => this.context(e));
    ed.area.addEventListener('blur', () => this.close());
  }

  // --- underlines --------------------------------------------------------------

  // refresh works out the underlines from what is known and asks about the rest.
  // Lines that are no longer in the text, sealed sentences above all, are forgotten.
  refresh() {
    const { ed } = this, found = [], known = new Map();
    this.missing = new Set();
    for (const [g, h] of ed.gaps()) {
      for (let a = g, b; a < h; a = b + 1) {
        b = ed.text.indexOf('\n', a);
        if (b < 0 || b > h) b = h;
        const line = ed.text.slice(a, b), hit = this.known.get(line);
        if (hit) {
          known.set(line, hit);
          for (let i = 0; i < hit.length; i += 2) found.push({ a: a + hit[i], b: a + hit[i + 1] });
        } else if (/\S/.test(line)) {
          this.missing.add(line);
          for (const x of ed.wrong) if (x.a >= a && x.b <= b) found.push(x);
        }
      }
    }
    this.known = known;
    const same = found.length === ed.wrong.length && found.every((x, i) => x.a === ed.wrong[i].a && x.b === ed.wrong[i].b);
    if (!same) { ed.wrong = found; ed.render(); }
    if (this.menu && !found.some((x) => x.a === this.menu.x.a && ed.text.slice(x.a, x.b) === this.menu.word)) this.close();
    clearTimeout(this.timer);
    if (this.missing.size) this.timer = setTimeout(() => this.ask(), this.first ? this.delay : 0);
    this.first = true;
  }

  async ask() {
    clearTimeout(this.timer);
    const lines = [...this.missing];
    if (!lines.length) return;
    let found;
    try { found = await this.check(lines); } catch { return; } // if the program is gone or locked, others say so
    lines.forEach((l, i) => this.known.set(l, found[i]));
    this.refresh();
  }

  // settled waits until sealing is over and every word has been checked.
  async settled() {
    const { ed } = this;
    for (let i = 0; i < 400 && (ed.running || ed.pending.length); i++) await new Promise((r) => setTimeout(r, 5));
    for (let i = 0; i < 5 && this.missing.size; i++) await this.ask();
  }

  // --- the list ------------------------------------------------------------------

  // moved opens the list when a misspelled word is selected, and closes it when
  // the selection goes elsewhere.
  moved() {
    const x = this.selected();
    if (!x) { this.dismissed = ''; return this.close(); }
    if ((this.menu ? this.menu.x.a : this.asking) === x.a) return; // open already, or about to be
    if (this.dismissed !== `${x.a}-${x.b}`) this.show(x);
  }

  selected() {
    const { ed } = this;
    let [s, t] = ed.sel;
    if (s === t || t - s > 200) return null;
    const text = ed.text.slice(s, t);
    s += text.match(/^[^\p{L}\p{N}]*/u)[0].length;
    t -= text.match(/[^\p{L}\p{N}]*$/u)[0].length;
    return ed.wrong.find((x) => x.a === s && x.b === t) || null;
  }

  async show(x, back) {
    const { ed } = this, word = ed.text.slice(x.a, x.b), turn = ++this.turn;
    this.asking = x.a;
    let list;
    try { list = await this.suggest(word); } catch { list = null; }
    if (turn === this.turn) this.asking = -1;
    if (list) this.open(turn, x, word, list, back);
    else this.dismissed = `${x.a}-${x.b}`;
    this.release();
  }

  open(turn, x, word, list, back) {
    const { ed } = this;
    const now = this.selected(); // the cursor may have moved on meanwhile
    if (turn !== this.turn || !now || now.a !== x.a || ed.text.slice(x.a, x.b) !== word) return;
    const items = list.map((w) => ({ text: w, run: () => ed.correct(x, w, back) }));
    items.push({ text: `Add “${word.replace(/['’]s$/, '')}” to my dictionary`, extra: true, run: () => this.add(word, back) });
    this.menu = { x, word, items, on: list.length ? 0 : -1, back };
    this.draw();
  }

  draw() { this.view.show(this.menu, (i) => this.pick(i)); }

  close() {
    this.turn++;
    this.asking = -1;
    if (!this.menu) return;
    this.menu = null;
    this.view.hide();
  }

  // dismiss closes the list for good, until the word is selected again.
  dismiss() {
    const { x, back } = this.menu;
    this.dismissed = `${x.a}-${x.b}`;
    this.close();
    this.leave(back);
  }

  pick(i) {
    const { items } = this.menu;
    this.close();
    items[i]?.run();
  }

  // leave puts the cursor back, which also seals a sentence opened for this.
  leave(back) {
    if (back === undefined) return;
    this.ed.area.setSelectionRange(back, back);
    this.ed.moved();
  }

  async add(word, back) {
    this.leave(back);
    try { await this.learn(word.replace(/['’]s$/, '')); } catch (e) { this.say(e.message); return; }
    this.known.clear();
    this.refresh();
    const { ed } = this, marked = ed.seals.filter((x) => x.bad);
    if (!marked.length) return;
    try { const bad = await this.recheck(marked.map((x) => x.tok)); marked.forEach((x, i) => { x.bad = bad[i]; }); } catch { return; }
    ed.render();
  }

  // near opens the list for the closest mistake before the cursor, or after it,
  // going round at the end. A sealed sentence with a mistake is opened first.
  async near(step) {
    this.nearing = true;
    try { await this.seek(step); } finally { this.nearing = false; this.release(); }
  }

  async seek(step) {
    const { ed } = this;
    const from = this.menu ? this.menu.x.a : ed.sel[0], back = this.menu ? this.menu.back ?? this.menu.x.b : ed.sel[1];
    const here = !this.menu;
    this.close();
    ed.area.focus();
    await this.settled();
    const all = [...ed.wrong, ...ed.seals.filter((x) => x.bad)].sort((x, y) => x.a - y.a);
    if (!all.length) return this.say('No spelling mistakes');
    let x = here && all.find((y) => y.a <= from && y.b >= from);
    if (!x) x = step < 0 ? all.findLast((y) => y.a < from) || all[all.length - 1] : all.find((y) => y.a > from) || all[0];
    if (x.tok) {
      await Promise.race([ed.opened(x), new Promise((r) => setTimeout(r, 3000))]);
      await this.settled();
      const inside = ed.wrong.filter((y) => y.a >= x.a && y.b <= x.b);
      x = step < 0 ? inside[inside.length - 1] : inside[0];
      if (!x) return;
    }
    await this.start(x, back);
  }

  // release passes on the keys that were pressed while the list was opening, so
  // that F7 and a quick Enter do the same as F7, a pause, and Enter.
  release() {
    if (this.nearing || this.asking >= 0) return;
    const keys = this.held;
    this.held = [];
    for (const { key, shiftKey, text } of keys) {
      if (text) { this.ed.insert(text); continue; }
      let used = false;
      this.keydown({ key, shiftKey, replayed: true, preventDefault() { used = true; }, stopImmediatePropagation() {} });
      if (used) continue;
      if (key === 'Backspace') this.ed.enqueue({ type: 'deleteContentBackward' });
      else if ([...key].length === 1) this.ed.insert(key);
    }
  }

  // Dictation and the emoji panel insert text without a key. It has to wait, too,
  // or it would replace the word that F7 has just selected.
  beforeInput(e) {
    if (!this.nearing || e.isComposing || e.inputType !== 'insertText' || !e.data) return;
    e.preventDefault();
    e.stopImmediatePropagation();
    this.held.push({ text: e.data });
  }

  start(x, back) {
    this.ed.area.setSelectionRange(x.a, x.b);
    this.ed.edge = -1;
    this.ed.render();
    return this.show(x, back);
  }

  keydown(e) {
    if (e.isComposing) return;
    const plain = !e.ctrlKey && !e.metaKey && !e.altKey, { menu } = this;
    const mine = (f) => { e.preventDefault(); e.stopImmediatePropagation(); f(); };
    const forList = plain && !e.shiftKey && ['ArrowDown', 'ArrowUp', 'Enter', 'Tab', 'Escape'].includes(e.key);
    if (forList && !menu && this.asking < 0 && !this.nearing && !e.replayed) { // pressed before the last arrow key was released
      const x = this.selected();
      if (x && this.dismissed !== `${x.a}-${x.b}`) this.show(x);
    }
    const wait = this.nearing ? plain && !['Shift', 'Control', 'Alt', 'Meta', 'AltGraph'].includes(e.key) : this.asking >= 0 && forList;
    if (wait) return mine(() => { if (!e.repeat) this.held.push({ key: e.key, shiftKey: e.shiftKey }); });
    if (e.key === 'F7' && plain) return mine(() => { if (!e.repeat) this.near(e.shiftKey ? 1 : -1); });
    if (e.key === 'ContextMenu' || (e.key === 'F10' && e.shiftKey)) {
      const [s, t] = this.ed.sel, x = this.ed.wrong.find((y) => y.a <= s && y.b >= t) || this.selected();
      this.mute = !!x; // the browser's own menu would follow
      if (x) mine(() => this.start(x));
      return;
    }
    if (!menu || !forList) return;
    if (e.key === 'ArrowDown' || e.key === 'ArrowUp') mine(() => {
      const n = menu.items.length;
      menu.on = e.key === 'ArrowDown' ? (menu.on + 1) % n : (Math.max(menu.on, 0) + n - 1) % n;
      this.draw();
    });
    else if (e.key === 'Enter' || e.key === 'Tab') mine(() => { if (menu.on < 0) this.dismiss(); else this.pick(menu.on); });
    else if (e.key === 'Escape') mine(() => this.dismiss());
  }

  async context(e) {
    if (this.mute) { this.mute = false; return e.preventDefault(); }
    let x = document.elementsFromPoint(e.clientX, e.clientY).find((n) => n.stands && (!n.stands.tok || n.stands.bad))?.stands;
    if (!x) return this.close(); // the browser shows its usual menu
    e.preventDefault();
    if (x.tok) {
      await this.ed.opened(x);
      await this.settled();
      x = this.ed.wrong.find((y) => y.a >= x.a && y.b <= x.b);
    }
    if (x) this.start(x);
  }
}

// ListView draws the list inside the box around the text, next to the word.
export class ListView {
  constructor(ed, box) { Object.assign(this, { ed, box }); }

  show({ x, word, items, on }, pick) {
    const list = this.list || document.createElement('div');
    list.className = 'fix';
    list.id = 'fix';
    list.setAttribute('role', 'listbox');
    list.setAttribute('aria-label', 'Suggestions for ' + word);
    list.replaceChildren(...items.map((it, i) => {
      const e = document.createElement('div');
      e.textContent = it.text;
      e.id = 'fix-' + i;
      e.className = (it.extra ? 'extra' : '') + (i === on ? ' on' : '');
      e.setAttribute('role', 'option');
      e.setAttribute('aria-selected', String(i === on));
      e.addEventListener('mousedown', (ev) => ev.preventDefault()); // the cursor stays in the text
      e.addEventListener('click', () => pick(i));
      return e;
    }));
    if (items.length === 1) {
      const none = document.createElement('div');
      none.className = 'none';
      none.textContent = 'No suggestions';
      list.prepend(none);
    }
    const { area } = this.ed;
    if (!this.list) { this.box.append(list); this.list = list; }
    area.setAttribute('aria-controls', 'fix');
    if (on >= 0) area.setAttribute('aria-activedescendant', 'fix-' + on); else area.removeAttribute('aria-activedescendant');
    this.place(x);
  }

  // place puts the list below the word, or above it near the end of the window.
  place(x) {
    const { list } = this, high = document.documentElement.clientHeight;
    let at = this.rect(x.a, x.b);
    if (at.top < 0 || at.bottom > high) {
      window.scrollBy(0, at.top - high / 3);
      at = this.rect(x.a, x.b);
    }
    const box = this.box.getBoundingClientRect(), below = at.bottom + 4 + list.offsetHeight <= high || at.top < list.offsetHeight;
    list.style.top = (below ? at.bottom + 4 : at.top - 4 - list.offsetHeight) - box.top - this.box.clientTop + 'px';
    list.style.left = Math.max(0, Math.min(at.left - box.left - this.box.clientLeft - 10, this.box.clientWidth - list.offsetWidth)) + 'px';
  }

  // rect finds where on the screen a piece of the text is.
  rect(a, b) {
    const walk = document.createTreeWalker(this.ed.layer, NodeFilter.SHOW_TEXT), r = document.createRange();
    for (let n, at = 0, open = false; (n = walk.nextNode()); at += n.length) {
      if (!open && a < at + n.length) { r.setStart(n, a - at); open = true; }
      if (open && b <= at + n.length) { r.setEnd(n, b - at); break; }
    }
    return r.getBoundingClientRect();
  }

  hide() {
    this.list?.remove();
    this.list = null;
    this.ed.area.removeAttribute('aria-activedescendant');
    this.ed.area.removeAttribute('aria-controls');
  }
}
