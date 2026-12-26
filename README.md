# portableDiary

An encrypted diary in one small program. It runs from a USB stick on Windows,
Linux and macOS, with nothing to install.

## Use it

Download `portableDiary-<version>.zip` from
[Releases](https://github.com/4blue2/portableDiary/releases), unpack it, and copy the
folder to a USB stick, or anywhere on a computer.

| System | Start |
| --- | --- |
| Windows 10 or later | double-click `portableDiary.exe` |
| Linux (x64, ARM64) | `sh start-linux.sh` |
| macOS 12 or later | double-click `portableDiary.app` |

Windows and macOS may warn you the first time, because the program does not carry a
paid certificate. `README.txt` in the folder says how to start it anyway.

It needs a browser on the computer, because that draws its window: Chrome, Edge,
Brave, Chromium, Vivaldi or Firefox. The diary is created next to the program, in the folder
`diary`, so the whole folder can move around.

- **Days** shows a calendar per year. Each day is its own page and its own file.
- **Search** finds words, dates, or both. `"exact phrase"`, `-without`, and dates
  like `2026`, `2026-07`, `24/12/2026`, `last month` or `2026-01..2026-03` work.
- **Live encryption** (`Ctrl+E`) encrypts each sentence at its full stop.
  Backspace over the full stop brings it back.
- **Spelling** mistakes are underlined. Select the word (Shift and arrow keys) or
  right-click it for a list of corrections. `F7` goes straight to the last mistake,
  Enter corrects it, and you are back where you were writing. The checker is part
  of the program and works offline, in American and British English.
- **Import** (`Ctrl+I`) and **Export** (`Ctrl+O`) take the diary to another computer, see below.
- **Vault** has import and export, settings, a readable copy as text files, passphrase,
  recovery code and the integrity check.

Keep an exported file somewhere else as a backup, and your recovery code on paper.

## Take it to another computer

Connect the stick, start portableDiary on that computer, and choose **Import**. Enter
where the stick is, such as `E:` or `/run/media/me/STICK`, or pick the diary from the list
of those it found by itself. Then enter the passphrase. If there was no diary yet, this
one is now there completely, with the same passphrase. If there was one, the days of both
come together: new days are added, later changes are taken over, and where a day was
changed on both sides, both texts are kept.

Without the stick, choose **Export**. This writes the whole diary, still encrypted, into one
file, `portableDiary-<date>-<time>.diary`. Take it along in any way you like, and import it there.
It opens only with the passphrase (and key file) or the recovery code of that diary.

Import again whenever you like, in either direction. Copies of the same diary do not ask
for the passphrase. An import only reads the other side, and never deletes a day. The
versions of the program may differ: every version reads the diaries of all earlier ones,
and if a diary is too new, it says so and changes nothing.

## Installed on Linux

On Arch Linux, Omarchy and other x64 systems with pacman, these commands download the
package, check it, and install it:

```
curl -fLO https://github.com/4blue2/portableDiary/releases/latest/download/portablediary.pkg.tar.zst
curl -fLO https://github.com/4blue2/portableDiary/releases/latest/download/portablediary.pkg.tar.zst.sha256
sha256sum -c portablediary.pkg.tar.zst.sha256
sudo pacman -U portablediary.pkg.tar.zst
```

Start it from the menu, or with `portablediary`. The same commands install a newer
version, and `sudo pacman -R portablediary` removes it.

An installed program keeps the diary in `~/portableDiary/diary`, and is not updated in
Vault. Updating or removing the package never touches the diary.

To bring in the diary from a stick, choose **Import**. To work directly on the stick
instead, start it with `portablediary --data <path of the folder "diary">`.

## Update it

The program and the diary are separate. An update replaces the program and never
the folder `diary`, and every version opens the diaries of all versions before it.

**Vault → Update** asks where the new version is. Paste the path of
`portableDiary-<version>.zip`, or of the folder it is in, and press Enter. The
program checks that the version is genuine, installs it for all systems, and starts
again. It remembers the place, and also looks next to itself and in the downloads,
so the next version is usually found by itself.

A copy older than 1.3 has no such button. Close the diary and copy what is inside
the folder in the zip file over the `portableDiary` folder. On a Mac, copy the items
and not the folder itself, because macOS replaces a whole folder with all that is in it.

If an older copy of the diary is copied over a newer one by accident, the program
notices when you unlock, and puts the newer text back.

Read [docs/SECURITY.md](docs/SECURITY.md) for what this protects against and what
it cannot, and [docs/FORMAT.md](docs/FORMAT.md) for the file format.
[docs/reader.py](docs/reader.py) can read a diary without this program.

## Build it

You need Go 1.26 or later. For a program to try out, this is enough:

```
go build ./cmd/portablediary
```

It keeps its diary next to itself, in the folder `diary`. This makes the finished folder
with the programs for all systems, and the zip:

```
go run ./tools/build
```

The build first opens a diary of every earlier version (`internal/vault/testdata`)
and stops if one of them does not work. It then replaces the program in
`dist/portableDiary`, but not a diary in there, and writes the zip for updating.

The first build makes `tools/build/signing.key`. Copies in use only accept updates
signed with it, so **back it up and keep it private**. If it is lost, they can only be
updated by copying files. The key of the released versions is not in here, so in a copy of
this repository the build stops. Empty `internal/update/public.key` first, and it makes a
key of your own; your programs then accept only your versions. To release a version, raise `latest` in
`tools/build/main.go` and the numbers in `tools/build/assets/app.rc`.

Tests:

```
go test ./...
node --test web/test/editor.test.mjs
node web/test/e2e.mjs dist/portableDiary/portableDiary.exe "C:/Program Files/Google/Chrome/Application/chrome.exe" Q
```

The last one drives a finished build in a real browser and takes about 70 seconds. `Q` is a free
drive letter that it uses as a pretend USB stick; leave it out on Linux.

With [Podman](https://podman.io/), `go run ./tools/box` runs all of them in a container
that gets a copy of the source and nothing else, so several copies can be tested at
once. It tests the Linux version. The first time it downloads what it needs.

To include updating from the window, make an earlier version with
`go run ./tools/build -version 1.2.9 -dist <folder>`, and set `OLD` to that folder and
`NEW` to `dist`.

## Package it

[packaging/arch](packaging/arch) is the recipe for Arch Linux. It is also the whole
folder that goes to `pkgbuilds/portablediary` in
[Omarchy's repository](https://github.com/omacom/omarchy-pkgs). It downloads a version
from GitHub, so that version has to be there first, as a public release with the tag
`v<version>`. Then set `pkgver`, and on Arch run `updpkgsums` and `makepkg` in that folder.
Upload the result to the same release as `portablediary.pkg.tar.zst`, with its checksum in
`portablediary.pkg.tar.zst.sha256`: the commands above always take them from the newest one.

| Folder | What is in it |
| --- | --- |
| `internal/crypt` | ciphers, key derivation, protected memory |
| `internal/vault` | files, index, search, import, export, passphrase change |
| `internal/live` | splitting text into sentences |
| `internal/spell` | spell checker and its word list |
| `internal/update` | checking and installing a new version |
| `internal/server` | encrypted connection between window and program |
| `internal/launch` | finding a browser, deciding where the diary lives |
| `web` | the interface |
| `packaging` | recipe and menu entry for Linux packages |
| `tools/box` | runs the tests in a container |
| `tools/build` | makes `dist` |
| `tools/words` | makes the word list |

## Licence

portableDiary is free to use, change and share under the [MIT licence](LICENSE).

The font is Monaspace Argon (SIL Open Font License). The word list comes from
[SCOWL](http://wordlist.aspell.net/), see `internal/spell/LICENSE.txt`. The look is inspired by
[droo.foo](https://droo.foo/).
