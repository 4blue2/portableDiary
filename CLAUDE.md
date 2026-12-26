# CLAUDE.md

This file provides guidance to Claude Code (claude.ai/code) when working with code in this repository.

portableDiary is an encrypted diary that runs from a USB stick on Windows, Linux and macOS: one static Go program (no cgo) with its interface embedded, drawn by whatever browser the computer has. [README.md](README.md) explains it to users, [docs/SECURITY.md](docs/SECURITY.md) says what it protects against and what was never tested, [docs/FORMAT.md](docs/FORMAT.md) describes the files.

## Never do this

- **`dist/portableDiary/diary/` is the user's real, private diary, in daily use.** Do not read, open, copy, change or delete it, and do not delete `dist`. A program started from `dist` without `--data` opens it, so always pass `--data <scratch folder>`. Leave it out when copying `dist` anywhere.
- **`tools/build/signing.key` signs updates.** Never print, publish, replace or regenerate it. Copies in use accept only versions signed with it. If the build says it is missing, stop and ask the user. Do not empty `internal/update/public.key`, even though the message mentions that.
- **`internal/vault/testdata/v*` are diaries written by released versions.** Never change or delete them. If one stops opening, the code is wrong, not the diary.
- **Never run `git clean` with `-x` or `-X`, or `git stash --all`.** Git ignores the diary and the signing key, so these remove both, and git has no copy to restore.
- Stop only programs that you started, by process id. A running `portableDiary.exe` may be the user writing.

## Several agents at once

- This folder is the `master` branch, and the only place where releases are made. Work on anything bigger than a quick fix in a worktree with a branch of its own: `git worktree add .claude/worktrees/<name> -b <name>`. Commit there. Merge into `master` when the user asks for it, then run all tests again here.
- A worktree has no `dist` and no `signing.key`, and needs neither: everything except a release works there. Do not copy the key into it.
- Raise the version number only when making a release, not in a branch. Otherwise every branch conflicts there.
- One release build at a time. A second one deletes the unfinished folders (`dist/.new-*`) of the first.
- Test in a box: `go run ./tools/box` runs all tests of your working copy, with changes that are not committed, in a Podman container of its own. It gets the files that git knows or would add and nothing else, so the diary, `dist` and the signing key cannot get in. Never give it a folder of this computer (`--volume`, `--mount`), and never `git add -f` an ignored file, because that would put it in the box.
- Boxes do not disturb each other. Two full runs at a time are fine; each box may use 3 GB and Podman has 8 for all. If Podman does not answer, run `podman machine start`. Never stop, reset or prune Podman: other projects of the user are in there. Remove only containers called `portablediary-<your worktree>-…`.
- The box is Linux. What only exists on Windows has to be tested outside, before a merge: `go test ./...` and the end-to-end tests with a drive letter. Do the same for how things look at a certain display scaling. Outside a box, one end-to-end run at a time on this computer, also across worktrees, or different scenarios (`ONLY=`): each scenario has a fixed debugging port, from 9333 up. Only `writing` uses the drive letter.
- `origin` is the GitHub repository `4blue2/portableDiary`. It is public: everyone can read a push at once, and it cannot be taken back. Push only when the user asks. Never add ignored files with `git add -f`: the signing key or the diary would leave this computer.

## Commands

Environment variables are written for Bash.

```bash
# In a box, from any worktree. What a command changes in there is gone afterwards.
go run ./tools/box                    # everything: about two minutes
go run ./tools/box code               # gofmt, vet for all systems, Go and editor tests
ONLY=spelling go run ./tools/box e2e  # the browser tests, or one scenario of them
SOAK=30s go run ./tools/box go test -count=1 -run '^TestNothingIsLostByPasting$' ./internal/vault

# The rest runs on this computer itself.

# A program of your own, without touching dist. The interface is embedded, so
# build again after changing anything in web/.
go build -o <scratch>/pd.exe ./cmd/portablediary

# Look at it: copy a sample diary, start, and open the address it prints (it
# works once). The passphrase is oldPass in internal/vault/update_test.go.
cp -r internal/vault/testdata/v1.3.0/. <scratch>/data
<scratch>/pd.exe --data <scratch>/data --no-browser --keep

# Tests
go test ./...
go test -count=1 -run '^TestSpelling$' ./internal/server
SOAK=30s go test -count=1 -run '^TestNothingIsLostByPasting$' ./internal/vault   # random days, crashes and pasted copies
node --test web/test/editor.test.mjs
node --test --test-name-pattern='F7' web/test/editor.test.mjs

# End to end, in a real browser. Q is a free drive letter, needed on Windows only.
# ONLY is one of writing, copies, idle, spelling, updating, installed, moving, shortcuts, offline, replacing.
ONLY=spelling node web/test/e2e.mjs <scratch>/pd.exe "C:/Program Files/Google/Chrome/Application/chrome.exe" Q

# Before you finish: it has to compile and be clean for all three systems
gofmt -l cmd internal tools web
for os in windows linux darwin; do GOOS=$os go vet ./...; done
```

All scenarios together take about 70 seconds. `replacing` (updating from the window) runs only with `OLD` and `NEW` set, see README.md.

## Release

1. Raise `latest` in `tools/build/main.go` and the four numbers in `tools/build/assets/app.rc`, then in `tools/build/assets`: `windres -O coff -F pe-x86-64 app.rc -o ../../../cmd/portablediary/rsrc_windows_amd64.syso`. Without a higher number, copies in use refuse the update.
2. `go run ./tools/build`. It stops if a diary of an earlier version does not open, saves a sample diary of the new version in `internal/vault/testdata` (commit it), replaces the program in `dist/portableDiary` and writes the signed zip. It works while the diary is open.
3. Check that the user's diary is the same as before: compare a hash of names, sizes and contents, without looking at it.

The user updates copies in Vault → Update with that zip, so keep `dist/portableDiary-<version>.zip` in place.

`packaging/arch` builds a version from its public GitHub release, tag `v<version>`. Only after that release exists, set `pkgver` there and fill the checksum with `updpkgsums`; until then the recipe stays at the last published version, so that it always works. Then build it on a clean Arch and upload it to that release as `portablediary.pkg.tar.zst`, with `portablediary.pkg.tar.zst.sha256`: the install commands in README.md take both from the newest release and fail without them. Publishing a release or submitting the package is up to the user.

## How it fits together

`cmd/portablediary` starts `internal/server` on a random loopback port, and `internal/launch` opens a browser window with a throwaway profile. The program ends when the window closes.

**Where the diary is.** Next to the program, so that the folder can move. A program in a folder `bin` that is not called `portableDiary-…` counts as installed (`launch.Installed`): it uses `~/portableDiary/diary` and does not update itself. A diary that is already next to the program always wins.

**Window and program.** Everything goes through one encrypted channel (`web/channel.js` and `internal/server/channel.go`, which must match), set up with a one-time secret in the address. A feature is a `rpc('name', {…})` in `web/app.js` and a `case "name"` in `internal/server/calls.go`: `call` for what works at any time, `callLocked` before unlocking, `callOpen` after. Settings are fields of `vault.Settings`, checked in `clean()`.

**Vault** (`internal/vault`). One encrypted file per day under a name that says nothing, an encrypted index, and per shard folder a "pack" with a second copy of the days.
- The day files are the diary; index and packs can be rebuilt.
- Methods ending in `Locked` expect `v.mu` to be held.
- Unlocking returns early and checks the files in the background (`load`). Tests call `v.Wait()`.
- Never write over a file in place. `writeFile` writes a temporary file and renames it, so that pulling the stick never leaves half a file.
- Changing the passphrase writes a whole new generation (`e-…`) and then switches over.
- Import (`transfer.go`, `source.go`) copies the files if there is no diary yet, and merges day by day into an open one. `Locate` accepts whatever a user may enter: a file, a diary folder, the program folder, a whole drive. An exported file (`.diary`) is a zip of the encrypted files.
- Merging and rescuing newer text after an old copy was pasted over the diary share one set of rules, `weighLocked` and `takeLocked`. A change in one is a change in the other.
- A new version must open every older diary. New index fields are optional, and a change to the files also goes into `docs/FORMAT.md` and `docs/reader.py`.

**Live encryption.** The program encrypts a finished sentence and the page keeps only the ciphertext ("seal"), drawn exactly as long as the sentence so that the cursor stays in place. Whatever the server answers about a sealed sentence must not reveal its text; spelling, for example, only says that something in it is wrong. The rules for splitting sentences exist twice, in `internal/live/live.go` and `web/sentences.js`, both tested against `internal/live/testdata/sentences.json`.

**Updating** (`internal/update`). `bin/VERSION.txt` lists every file with its SHA-256 and `bin/VERSION.sig` signs the list. Installing checks everything first, then exchanges files by renaming, the running program last, and puts the old ones back if anything fails. It never touches `diary`.

## What the user wants

- Never lose what was written. This comes before every feature.
- Everything works with the keyboard alone. Give a new feature a key, list it in Help (`web/app.js`), and handle keys typed faster than the interface reacts.
- Light and fast, like Notepad++ and Rufus: no framework, no npm packages, no Go modules beyond `golang.org/x`. The program never goes online.
- It looks like [droo.foo](https://droo.foo/): monospaced, square borders, black and white unless the user picks another theme.
- The interface says what happened in plain words, without technical terms. What a user needs to know also goes into `tools/build/assets/README.txt`, the only document on the stick.
