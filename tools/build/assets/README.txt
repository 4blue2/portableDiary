portableDiary
=============

Copy this whole folder to a USB stick, or anywhere on a computer.

  Windows   double-click  portableDiary.exe
  macOS     double-click  portableDiary.app
  Linux     run           sh start-linux.sh

It needs a browser on the computer (Chrome, Edge, Brave, Chromium or Firefox).
It opens in a private window of its own and deletes its temporary files when
you close it.

Your diary is the folder called "diary", which appears the first time you use
it. It is encrypted. To move or copy the diary, take the whole portableDiary
folder.

To update the program, open Vault, choose "Update", and paste the path of the zip
file with the new version. Your diary is not changed.

You can also do it by hand: close the program and copy what is in the folder of
the zip file into your portableDiary folder. On a Mac, copy the items inside the
folder and not the folder itself, because macOS would replace the whole folder and
the diary with it.

Before you unplug the stick, lock the diary and close the window.

Keep a backup: open Vault, then "Back up now". A stick can break or get lost.

Windows or macOS may warn you the first time, because the program does not
carry a paid certificate.
  Windows   choose "More info", then "Run anyway"
  macOS     open Terminal, type  xattr -dr com.apple.quarantine  and a space,
            drag the portableDiary folder into the window, and press Enter
