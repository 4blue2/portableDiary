#!/usr/bin/env python3
"""Reads a portableDiary folder without portableDiary, following FORMAT.md.

    pip install cryptography argon2-cffi pynacl twofish
    python reader.py path/to/diary > my-diary.txt

The path is a diary folder, or a file made with Export.

This is a way out if the program ever stops working. The output is not
encrypted, so be careful where you put it.
"""
import base64, getpass, hashlib, hmac, importlib.util, json, os, struct, sys, types, unicodedata, zipfile
from pathlib import Path

from argon2.low_level import Type, hash_secret_raw
from cryptography.hazmat.primitives import hashes
from cryptography.hazmat.primitives.ciphers.aead import AESGCM
from cryptography.hazmat.primitives.kdf.hkdf import HKDF
from nacl.bindings import crypto_aead_xchacha20poly1305_ietf_decrypt as xchacha_open

try:
    import imp  # the twofish package still wants this; Python 3.12 dropped it
except ModuleNotFoundError:
    imp = types.ModuleType("imp")
    imp.find_module = lambda name: (None, importlib.util.find_spec(name).origin)
    sys.modules["imp"] = imp
from twofish import Twofish


def dual(a, b, salt, info, n):
    x = HKDF(hashes.SHA512(), n, salt, (info + "|sha2").encode()).derive(a)
    y = HKDF(hashes.SHA3_512(), n, salt, (info + "|sha3").encode()).derive(b)
    return bytes(p ^ q for p, q in zip(x, y))


def twofish_ctr(key, iv, data):
    cipher, n, out = Twofish(key), int.from_bytes(iv, "big"), bytearray()
    for i in range(0, len(data), 16):
        block = cipher.encrypt(((n + i // 16) % (1 << 128)).to_bytes(16, "big"))
        out += bytes(p ^ q for p, q in zip(data[i:i + 16], block))
    return bytes(out)


def unseal(master, label, blob):
    if blob[:4] != b"PDR1":
        raise ValueError("not a sealed record")
    label, salt, body, tag = label.encode(), blob[4:36], blob[36:-64], blob[-64:]
    k = dual(master[:64], master[64:], salt, "portableDiary/v1/record", 212)
    aes, chacha, two, n1, n2, iv, mac = (k[a:b] for a, b in [(0, 32), (32, 64), (64, 96), (96, 108), (108, 132), (132, 148), (148, 212)])
    want = hmac.new(mac, struct.pack(">Q", len(label)) + label + blob[:36] + body, hashlib.sha512).digest()
    if not hmac.compare_digest(want, tag):
        raise ValueError("wrong key or damaged data")
    inner = AESGCM(aes).decrypt(n1, xchacha_open(twofish_ctr(two, iv, body), label, n2, chacha), label)
    return inner[4:4 + struct.unpack(">I", inner[:4])[0]]


def master_key(head, passphrase, keyfile=b""):
    s = next(x for x in head["slots"] if x["kind"] == "passphrase")
    k = s["kdf"]
    p = unicodedata.normalize("NFKC", passphrase).encode()
    secret = struct.pack(">Q", len(p)) + p + keyfile
    s1, s2 = base64.b64decode(k["argon2id_salt"]), base64.b64decode(k["scrypt_salt"])
    a = hash_secret_raw(secret, s1, k["argon2id_time"], k["argon2id_memory_kib"], k["argon2id_lanes"], 64, Type.ID)
    b = hashlib.scrypt(a + secret, salt=s2, n=1 << k["scrypt_log_n"], r=k["scrypt_r"], p=k["scrypt_p"], maxmem=1 << 30, dklen=64)
    kdf = "argon2id(t=%d,m=%d,p=%d,s=%s)+scrypt(n=%d,r=%d,p=%d,s=%s)" % (
        k["argon2id_time"], k["argon2id_memory_kib"], k["argon2id_lanes"], s1.hex(), k["scrypt_log_n"], k["scrypt_r"], k["scrypt_p"], s2.hex())
    label = "slot|%s|%s|passphrase|%s|%s" % (base64.b64decode(head["id"]).hex(), head["generation"], str(s["needs_key_file"]).lower(), kdf)
    return unseal(dual(a + b, a + b, None, "portableDiary/v1/kek", 128), label, base64.b64decode(s["wrapped_key"]))


def main():
    folder = Path(sys.argv[1])
    if folder.is_file():
        folder = zipfile.Path(folder) / "diary"
    head = json.loads((folder / "vault.json").read_text())
    keyfile = b""
    if next(x for x in head["slots"] if x["kind"] == "passphrase")["needs_key_file"]:
        print("Key file: ", end="", file=sys.stderr, flush=True)
        keyfile = hashlib.sha512(Path(input()).read_bytes()).digest()
    master = master_key(head, os.environ.get("DIARY_PASSPHRASE") or getpass.getpass("Passphrase: "), keyfile)
    days = []
    shards = [d for d in (folder / head["generation"]).iterdir() if d.is_dir()]
    for f in (f for d in shards for f in d.iterdir() if f.name.endswith(".pde")):
        try:
            days.append(json.loads(unseal(master, "entry|" + f.name[:-4], f.read_bytes())))
        except ValueError as e:
            print(f"{f.name}: {e}", file=sys.stderr)
    for d in sorted(days, key=lambda d: d["d"]):
        print(f"\n===== {d['d']} =====\n\n{d['t']}")


if __name__ == "__main__":
    main()
