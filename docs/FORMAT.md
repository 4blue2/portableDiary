# The diary format, version 1

This describes the files in enough detail to write an independent reader, so
the diary stays readable even if this program is long gone.
[reader.py](reader.py) is such a reader, in about 90 lines of Python. It also reads
exported files.

## Files

```
diary/
  vault.json                  key file (the only unencrypted content)
  lock                        empty, held while the diary is open
  e-xxxxxxxxxx/               one "generation": everything under one master key
    key.json                  copy of vault.json
    index.pde                 encrypted index and settings
    a/ … 7/                   32 shard folders, by first letter of the file name
      <32 letters>.pde        one day
      <32 letters>.old        the version of that day from before the last session
      pack-<8 letters>        spare copies of all days in this folder (`pack` before 1.2)
```

Changing the passphrase builds a new generation with a new master key, switches
`vault.json` over to it, and then deletes the old one.

A folder `.import-…` is an import that was interrupted. It is not part of the
diary and is deleted the next time.

## Exported files

`portableDiary-<date>-<time>.diary` is a zip archive, not compressed, of the folder
above: `diary/vault.json` and `diary/e-…/` with `key.json`, `index.pde`, and all days
with their earlier versions. The files are the same, byte for byte, so it opens with the
passphrase, key file or recovery code that the diary had at that moment. Spare
copies and `lock` are left out. Until 1.3 these files were called
`portableDiary-backup-….zip`. They are the same inside and can still be imported.

## Building blocks

`dual(a, b, salt, info, n)` = HKDF-SHA-512(secret `a`, `salt`, `info + "|sha2"`, `n` bytes)
XOR HKDF-SHA3-512(secret `b`, `salt`, `info + "|sha3"`, `n` bytes).

A master key is 128 random bytes. `M1` is its first half, `M2` its second half.

### Sealed record

```
"PDR1" | salt (32) | body | tag (64)
```

1. `k = dual(M1, M2, salt, "portableDiary/v1/record", 212)`, cut into: AES key 32,
   ChaCha key 32, Twofish key 32, GCM nonce 12, XChaCha nonce 24, CTR IV 16,
   MAC key 64.
2. `tag` = HMAC-SHA-512(MAC key, length of label as uint64 | label | "PDR1" | salt | body).
   Check it before anything else.
3. Decrypt `body` with Twofish-256 in CTR mode, then XChaCha20-Poly1305, then
   AES-256-GCM. Both AEADs use the label as additional data.
4. The result is: text length as uint32 | text | zero padding.

Integers are big-endian. The label depends on what the record is:

| Record | Label | Padded to |
| --- | --- | --- |
| Day (`.pde`, `.old`) | `entry\|` + file name without extension | 4096 bytes |
| Index | `index` | 4096 bytes |
| Wrapped master key | see below | not padded |

### File names

`base32lower(HMAC-SHA-512(dual(M1, M2, none, "portableDiary/v1/names", 64), date)[:20])`
with the date as `YYYY-MM-DD` and the alphabet `a–z2–7`.

## Opening

`vault.json` has one slot per way in: `passphrase` and, optionally, `recovery`.

1. The secret `P` is the passphrase in Unicode form NFKC, or for a recovery code
   the 20 bytes it encodes (Crockford base32, 32 characters, then 4 check characters).
2. `S` = length of `P` as uint64 | `P` | SHA-512 of the key file, if one is used.
3. `A` = Argon2id(`S`, argon2id_salt, time, memory, lanes, 64 bytes).
4. `B` = scrypt(`A` | `S`, scrypt_salt, 2^log_n, r, p, 64 bytes).
5. The key-encryption key is `dual(A | B, A | B, none, "portableDiary/v1/kek", 128)`.
   Use it as a master key to open `wrapped_key`, with the label
   `slot|<id hex>|<generation>|<kind>|<needs_key_file: true or false>|<kdf>`, where `<kdf>` is
   `argon2id(t=…,m=…,p=…,s=<salt hex>)+scrypt(n=<log_n>,r=…,p=…,s=<salt hex>)`.

The content is the master key.

## Contents

A day is JSON: `d` date, `r` revision, `c` created and `u` updated (Unix time),
`h` digests of earlier versions (used when merging), `t` the text.

The index is JSON: `days` maps dates to revision `r`, words `w`, characters `c`,
updated `u`, first line `t`, and `s`, the last 9 bytes of that day's file.
Further `deleted`, `settings`, `words` (the user's own dictionary, since
1.1), `packs` (folder letter to name of its pack, since 1.2) and `replaced`
(earlier generations). It can be rebuilt from the day files.

A `pack` is `"PDP1"` followed by, for each day: file name (32), length as
uint32, and the sealed record. It is only a copy and can be deleted.
Every pack gets a new random name when it is written. One that the index does not
name is compared with the days when the diary is opened: if it holds later text,
the diary was overwritten with an older copy, and the text is put back.
