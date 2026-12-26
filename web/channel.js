// The encrypted line to the program. See internal/server/channel.go.
const enc = new TextEncoder(), dec = new TextDecoder();
export const b64 = (b) => { let s = ''; for (const c of new Uint8Array(b)) s += String.fromCharCode(c); return btoa(s); };
const unb64 = (s) => Uint8Array.from(atob(s.replace(/-/g, '+').replace(/_/g, '/')), (c) => c.charCodeAt(0));
const join = (...p) => { const o = new Uint8Array(p.reduce((n, x) => n + x.length, 0)); let i = 0; for (const x of p) { o.set(x, i); i += x.length; } return o; };
const nonce = (n) => { const b = new Uint8Array(12); new DataView(b.buffer).setBigUint64(4, BigInt(n)); return b; };

async function proof(secret, side, ...parts) {
  const k = await crypto.subtle.importKey('raw', secret, { name: 'HMAC', hash: 'SHA-256' }, false, ['sign']);
  return new Uint8Array(await crypto.subtle.sign('HMAC', k, join(enc.encode(side), ...parts)));
}

let keys, counter = 0, heard = 0;

// takeSecret finds the one-time secret: from the address when the program opens
// this window, or from the session after a reload.
function takeSecret() {
  const h = location.hash.slice(1);
  if (h) history.replaceState(null, '', '/');
  const s = h || sessionStorage.getItem('resume');
  sessionStorage.removeItem('resume');
  return s && unb64(s);
}

export async function connect() {
  const secret = takeSecret();
  if (!secret) throw new Error('This window was not opened by portableDiary. Close it and start the program again.');
  const pair = await crypto.subtle.generateKey({ name: 'ECDH', namedCurve: 'P-256' }, false, ['deriveBits']);
  const pub = new Uint8Array(await crypto.subtle.exportKey('raw', pair.publicKey));
  const res = await fetch('/hello', { method: 'POST', body: JSON.stringify({ pub: b64(pub), proof: b64(await proof(secret, 'window', pub)) }) });
  if (!res.ok) throw new Error('This one-time address was already used. If you did not open another diary window yourself, something else on this computer did: close the program, and be careful on this computer.');
  const r = await res.json();
  const theirs = unb64(r.pub);
  if (b64(await proof(secret, 'core', pub, theirs)) !== r.proof) throw new Error('The program could not prove its identity. Close this window.');
  const peer = await crypto.subtle.importKey('raw', theirs, { name: 'ECDH', namedCurve: 'P-256' }, false, []);
  const shared = new Uint8Array(await crypto.subtle.deriveBits({ name: 'ECDH', public: peer }, pair.privateKey, 256));
  const ikm = await crypto.subtle.importKey('raw', join(shared, secret), 'HKDF', false, ['deriveBits']);
  const salt = await crypto.subtle.digest('SHA-256', join(pub, theirs));
  const k = new Uint8Array(await crypto.subtle.deriveBits({ name: 'HKDF', hash: 'SHA-256', salt, info: enc.encode('portableDiary/channel') }, ikm, 1024));
  const aes = (b, use) => crypto.subtle.importKey('raw', b, 'AES-GCM', false, [use]);
  keys = { out: await aes(k.slice(0, 32), 'encrypt'), in: await aes(k.slice(32, 64), 'decrypt'), events: await aes(k.slice(64, 96), 'decrypt') };
  // Only good for getting a locked diary after a reload.
  sessionStorage.setItem('resume', b64(k.slice(96)));
}

const failure = (text, code) => Object.assign(new Error(text), { code });

async function post(path, text) {
  const n = ++counter;
  const head = new Uint8Array(8);
  new DataView(head.buffer).setBigUint64(0, BigInt(n));
  const body = new Uint8Array(await crypto.subtle.encrypt({ name: 'AES-GCM', iv: nonce(n), additionalData: enc.encode(path) }, keys.out, enc.encode(text)));
  let res;
  try {
    res = await fetch(path, { method: 'POST', body: join(head, body) });
  } catch {
    throw failure('The program is no longer running.', 'gone');
  }
  if (!res.ok) throw failure('The connection to the program was refused.', 'gone');
  return [res, n];
}

// alive asks whether the program still answers. A broken connection does not mean
// that it has ended: to save a page from its menu, the browser cuts them all, and
// on a slow computer this question with them. So it asks more than once.
async function alive() {
  for (let i = 1, t = Date.now(); ; i++) {
    try { await post('/rpc', '{"m":"status"}'); return true; } catch { /* cut, or ended */ }
    if (i >= 3 && Date.now() - t >= 1000) return false;
    await new Promise((r) => setTimeout(r, 100));
  }
}

export async function rpc(m, p = {}) {
  let r;
  try {
    const [res, n] = await post('/rpc', JSON.stringify({ m, p }));
    r = JSON.parse(dec.decode(await crypto.subtle.decrypt({ name: 'AES-GCM', iv: nonce(n) }, keys.in, await res.arrayBuffer())));
  } catch {
    throw (await alive()) ? failure('The browser interrupted this. Please try again.', 'cut') : failure('The program is no longer running.', 'gone');
  }
  if (r.err) throw failure(r.err, r.code);
  return r.ok;
}

// listen keeps the life line open, and opens it again if only the browser cut it.
// The program ends when it stays broken.
export async function listen(onevent) {
  do {
    try {
      const [res] = await post('/live', 'live');
      const reader = res.body.getReader();
      for (let buf = ''; ;) {
        const { value, done } = await reader.read();
        if (done) break;
        buf += dec.decode(value, { stream: true });
        for (let i; (i = buf.indexOf('\n')) >= 0; buf = buf.slice(i + 1)) {
          const line = unb64(buf.slice(0, i)), n = Number(new DataView(line.buffer).getBigUint64(0));
          if (n <= heard) throw new Error('an old event'); // recorded, and played again
          const plain = await crypto.subtle.decrypt({ name: 'AES-GCM', iv: nonce(n) }, keys.events, line.subarray(8));
          heard = n;
          onevent(JSON.parse(dec.decode(plain)));
        }
      }
    } catch { /* it broke */ }
    await new Promise((r) => setTimeout(r, 100));
  } while (await alive());
  onevent({ e: 'gone' });
}
