# What portableDiary protects, and what it does not

## Your passphrase matters most

The ciphers will not be broken. If anyone ever reads your diary, it will be
because they guessed the passphrase, watched you type it, or found the diary
open. Five random words are better than any extra cipher.

## Someone finds or copies the stick

They see how many days you wrote on, roughly how long each entry is (rounded up
to 4 KB), and when files were last changed. They do not see text, dates, names
or settings.

| Layer | What it is |
| --- | --- |
| Passphrase to key | Argon2id (256 MB), then scrypt (128 MB). "Paranoid" uses 1 GB and 512 MB |
| First cipher | AES-256-GCM |
| Second cipher | XChaCha20-Poly1305 |
| Third cipher | Twofish-256 in CTR mode |
| Seal over everything | HMAC-SHA-512 |
| Key derivation | HKDF-SHA-512 XOR HKDF-SHA3-512, with a new random salt for every save |

The three ciphers have unrelated designs and independent keys, so all three
would have to fall before your text does. All keys are 256 bits, which is also
considered safe against quantum computers.

If you want a second factor, use a key file and keep it away from the stick.

An exported file is as well protected as the diary itself: it holds the same encrypted
files. It keeps the passphrase it was made with, so if you change the passphrase because
somebody knows it, delete the files you exported before. "Save as text files" is the only
thing that writes readable text.

## Someone changes files on the stick

Damaged, swapped, deleted or rolled-back files are noticed when you unlock, and
repaired from the spare copy where possible. If an older copy of the diary is
copied over it, the newer text is found in the spare copies and put back. Your own
dictionary and the settings go back to the older state, and days that you deleted
since then are there again. If the *whole* folder is removed and an older copy put
in its place, that cannot be noticed.

They could also replace the program itself with one that records your passphrase.
If the stick was out of your hands, compare `portableDiary.exe` (or the file for
your system) with the `SHA256SUMS.txt` that you kept at home, or copy the
program over from home again.

## Updates

The program never goes online. It installs a new version only from a place that you
name or confirm, and only if the list of its files is signed (Ed25519) with the key of
whoever built it, and every file matches its SHA-256 in that list. It refuses older
versions. So a fake or damaged version in your downloads cannot get in this way. If
an update fails or is interrupted, the old files go back.

This depends on `tools/build/signing.key` on the computer where the program is
built: whoever has that file can make versions that your copies accept. The signature
also does not help if someone replaces the files on the stick directly, see above.

## Using a computer that is not yours

- The diary opens in a separate browser profile without extensions, in private
  mode. The profile is deleted afterwards. The end-to-end test searches it for
  leftovers of the text.
- Browsers contact their maker by themselves whenever they start. The window of
  the diary cannot: everything but this computer is out of its reach. The
  end-to-end test checks that in Chromium's own log.
- If only Safari or an unknown browser is available, the diary opens in the
  normal browser, where extensions may be able to read the page, and which goes
  online as it always does.
- Passphrase and text are encrypted even between the window and the program, and
  no other program or web site can connect to it.
- Keys are kept in memory that is not written to the swap file, and wiped on
  lock. Text that is on the screen passes through the browser's memory, which no
  program can fully control.

**This does not help against a computer that is already compromised.** A
keylogger records what you type before any encryption can happen. Do not open the
diary on a computer you have reason to distrust.

## Live encryption

It protects against people looking over your shoulder, screenshots, and screen
sharing. A finished sentence is encrypted by the program under a key that exists
only until you lock, and the page keeps just the ciphertext. The sentence you are
typing right now is visible, and the length of the hidden ones is too.

If a hidden sentence may contain a spelling mistake it is underlined as a whole,
so someone watching learns that much about it, but not the word.

It adds nothing to the protection of the files, which are always encrypted.

## Spell checking

The word list is part of the program. Nothing you type is sent anywhere, and the
browser's own spell checker, which in some browsers is an online service, is
switched off for the diary. Words that you add, such as names, are stored in the
encrypted index.

## What was tested, and what was not

The cryptographic building blocks come from the Go project. How they are put
together here is original work. It has automated tests, but no independent
expert has audited it.

| Checked by running it | How |
| --- | --- |
| Windows 11 with Chrome | end-to-end test of the finished program |
| Linux x64 with Chromium | the same test, in a Debian container, from a drive that does not allow programs to run |
| Arch Linux x64 with Chromium | the same test, with the program installed as a package, in a container |
| Updating from the window | Windows and Linux: a finished older version replaces itself with the new one and starts it |
| Linux x64 with Firefox | typing, live encryption, spelling, saving and closing |
| Linux ARM64 | starts, and the encryption tests pass, in an emulator |
| The file format | [reader.py](reader.py) decrypts a diary using other cryptographic libraries |

**Not run anywhere yet:** the macOS version (it is only known to compile), a
physical USB stick (a virtual drive took its place), Edge and Brave, Firefox on
Windows, and a real Ubuntu desktop, where Firefox and Chromium come as snaps.
Try the program on your own computers before you rely on it.
