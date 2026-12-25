// Finds sentences, following the same rules as internal/live/live.go.
const ENDERS = '.!?…\u037e؟।', WIDE = '。！？｡', CLOSERS = '"\'”’»)]}`';
const isEnd = (c) => ENDERS.includes(c) || WIDE.includes(c);
const isSpace = (c) => /\s/.test(c);
const hasWord = (s) => /[\p{L}\p{N}]/u.test(s);

// closes reports whether the character at i ends a sentence. The point in 3.14
// or droo.foo does not.
function closes(text, i) {
  const c = text[i];
  if (WIDE.includes(c)) return true;
  if (!ENDERS.includes(c)) return false;
  const n = text[i + 1];
  return n === undefined || isSpace(n) || isEnd(n) || CLOSERS.includes(n);
}

// spans returns the sentences in text as [a, b) ranges. "soft" sentences were
// ended by a line break or by the end of the text; the latter are also "open".
export function spans(text) {
  const out = [];
  let i = 0;
  while (i < text.length) {
    while (i < text.length && isSpace(text[i])) i++;
    if (i >= text.length) break;
    const a = i;
    let b = text.length, soft = true, open = true;
    for (let j = a; j < text.length; j++) {
      if (text[j] === '\n') { b = j; open = false; break; }
      if (closes(text, j)) {
        for (j++; j < text.length && (isEnd(text[j]) || CLOSERS.includes(text[j])); j++);
        b = j; soft = open = false;
        break;
      }
    }
    i = b;
    if (soft) while (b > a && isSpace(text[b - 1])) b--;
    if (hasWord(text.slice(a, b))) out.push({ a, b, soft, open });
  }
  return out;
}
