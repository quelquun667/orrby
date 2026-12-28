# Back up and restore

Last checked: 2026-12-05, on a binary built from `main` at 413e6c87 (version 1.3.0-1, schema 38), without Docker, local storage, `TZ=Europe/Paris`. Server A: Alex (administrator) and Sam, a 6 MiB file of random bytes, a text file, a PNG with its thumbnail, a mounted space and the Notes component. Tried: **Administration** > **Backup** read in a browser at 1440 x 900 (the download, the schedule and **Run now** were driven by the API with `curl`-style requests, not clicked); `orrby backup --out` with a passphrase file, with `ORRBY_BACKUP_PASSPHRASE` and typed at a terminal, and its refusals (no passphrase, a short one, a file that exists, a relative path); `orrby backup check` on a good file, with a wrong passphrase, on a cut file and on a file that is not a backup; a restore at the setup wizard of a new server B (from the folder, and from a file sent by tus in two parts) and, in a browser, the choice, passphrase and summary steps of the wizard on a third new server; the sign-in of both accounts and the SHA-256 of all three files, and the thumbnail, on the restored server. Not tried: Docker (`docker exec`, `docker cp`; only `docker compose config` was run on the override below, and it read), S3 (read from the code), an archive of a newer or an older version, a full disk, a bucket that does not answer, the final screens of the wizard (the restore ran by the API), a phone. The old methods below were last checked as their own lines say.

Second check, 2026-12-05, on a binary built from `main` at 73972fcb (schema 38), local storage, without Docker: `orrby backup --out` into the backup folder right after the first start (the folder was there, empty, mode 700); a restore from the folder at the wizard of a new server B, by the API (accounts, three files with the same SHA-256, the thumbnail), and its log; the same restore on a server B whose folder already held an object of another server. Not tried: S3 against a real service (the project's tests restore into a MinIO bucket), the browser steps of the wizard (the upload that goes on after a restart, **Give up the upload**, **Go to the sign-in**: read from the web code and its tests), a phone.

Third check, 2026-12-06: the off-site copy and the restore from a bucket, with their own "Last checked" line in [Off-site copy](#off-site-copy). The other sections were not run again.

Fourth check, 2026-12-11, for [Without a passphrase](#without-a-passphrase): the image built from the pull request that adds it (#106, 02706e83, schema 40), with Docker, local storage and a MinIO server for the off-site copy. Server A: Alex and Sam (Sam with two-step sign-in), the Notes and Calendar components, a protected link and three files (45,088,795 bytes in all). Tried: a backup with and without a passphrase of the same data, `orrby backup check` on both, a cut copy and a copy with one byte changed, the restore of both on new volumes through the setup API (compared table by table and file by file), the automatic backup without a passphrase into the folder and the bucket, going back to a passphrase, and the image of 1.7.0 given the archive. Not tried: the screens of the restore wizard in a browser for this part (their texts are read from the interface's message files), the choice of the address at a restore (read from the code and its tests), and the decryption of the S3 keys by a copy made from a restored server (the copy is paused after a restore).

Orrby can write one file that holds the whole server, encrypted with a passphrase (or, from 1.8.0, without one: [Without a passphrase](#without-a-passphrase)), and read it back at setup on a new machine. This is the backup to use. Copying the data volume yourself ([Back up the volume yourself](#back-up-the-volume-yourself)) still works and is kept for when you prefer it.

## Back up from Orrby

### In the browser

Open **Administration** > **Backup**. Under **Back up now**:

1. Type a **Passphrase** of at least 12 characters, with no other rule, then the same one under **Confirm the passphrase**. The counter under the field shows `0 characters of at least 12`.
2. Select **Back up now**. If you signed in a while ago, Orrby asks for your password first (see [Confirm it is you](accounts.md#confirm-it-is-you)).
3. The browser downloads `orrby-backup-<date>T<time>Z.orrby` (UTC) as the archive is made. **Keep the page open until the download ends**: a file that stops short is useless, and Orrby cannot tell your browser it is incomplete (`orrby backup check` below does).

The page shows the size to expect before encryption (6.8 MB for server A) and, while a backup runs, its step and how many files are done. Only one backup runs at a time: asking for a second answers that one is already being made.

**The passphrase cannot be recovered.** Nobody, you included, can open the file without it. Keep it somewhere that is not this server.

### Without a passphrase

A passphrase is advised, but not required. Tick **Back up without a passphrase** under **Back up now** and the button becomes **Download without a passphrase**; no passphrase is asked.

- **What the file holds, in the clear.** The database and `secret.key`: whoever gets the file reads everything, the files, the accounts, the two-step secrets and the S3 keys. Orrby says so under the box, in the list of backups (the label **No passphrase**) and in the Journal, where the line is drawn as a warning. Keep the file where you would keep your passwords.
- **It is still an age file**, whose key is written in its header: it cannot be opened with `tar`, nor with `age -d`. Read it with `orrby backup check` or with the restore, which need no passphrase for it. An archive with a passphrase still asks for it: sending none answers `backup_passphrase_needed`. The reason for the format: age checks the header and every block of 64 KiB before it gives one byte back, so a file that was cut or damaged is refused whole, which a plain `tar` would not do.
- **It costs nothing more to make.** For the same data, back to back (45,088,795 bytes of files), the file without a passphrase took 162 ms and was 45,913,677 bytes; the one with a passphrase took 1,027 ms (the passphrase goes through scrypt) and was 45,913,718 bytes. One measure each, on a busy machine.
- **Orrby 1.8.0 or later is needed to read it.** See [Versions](#versions): an older Orrby calls the file damaged.
- **Nothing proves who made it.** A passphrase also proves that the archive is yours: no one else could have made a file that opens with it. Without one, anyone who can write to the backup folder or to the bucket can put an archive of their own there, with their accounts and their address, and the wizard restores it without asking for anything. Restore an archive without a passphrase only if you made it yourself.
- **Check it before you rely on it.** `orrby backup check --in <file>` asks nothing for such a file and says what it holds (the output is in [Check a backup](#check-a-backup)). A copy cut short, and a copy with one byte changed, were both refused with `The backup is incomplete: it ends before its closing record`.
- **The restore wizard** skips the passphrase step for such a file (the step reads `not needed`) and says `This backup has no passphrase: restore it only if you made it yourself.` Restored on a new volume, the file without a passphrase and the one with a passphrase gave the same server: of the 79 tables of the database, 73 were identical, and the 6 others differ by what a server writes about itself (the Journal and its counter, the sessions and last sign-ins of the sign-in made on A between the two backups, and the settings that belong to each restored server: the markers of the cleanup of unused objects and of the pause of the off-site copy). The three files had the same SHA-256 on both, `secret.key` was the same, Sam signed in with the password and the two-step code, Alex signed in, the note was there, the protected link refused without its password and served the file with it, and the S3 keys were still saved.
- **Automatic backup**: ticking **Back up without a passphrase** there erases the saved passphrase when you save (tried: the page then reports no passphrase saved), and going back to a passphrase asks for a new one: saving without one answers `Choose a passphrase to turn on the automatic backup.` (400 `passphrase_required`), and with one it goes through. A client that saves the schedule without the field `no_passphrase` (a script written for 1.7.0) goes back to a passphrase: it has to send one. The backups already in the folder keep the label **No passphrase** in the list.
- **Old backups stay open.** Backups already made without a passphrase stay readable by anyone who gets them, even after you set a passphrase again: erase them from the folder (`/data/server-backups` by default; with Docker, `docker exec orrby rm /data/server-backups/<file>`) and from the bucket if needed. Orrby erases them only when the **Backups kept** rotation does.
- **Off-site copy**: the copies sent to a bucket have no passphrase either, and the list **In the bucket** shows the same label. Tried with MinIO: turning the copy on sent the file at once, and its SHA-256 in the bucket was the one of the file in the folder (`da5bb61e...`).
- **Command line**: `orrby backup --out <file> --no-passphrase` never asks anything and prints a warning. It cannot go with `--passphrase-file` or `ORRBY_BACKUP_PASSPHRASE`: it refuses and writes nothing.

### What the archive holds

One file, in the age format (the same as the archive of [Export and import your data](export-import.md)), encrypted with a passphrase, or, for a [backup without a passphrase](#without-a-passphrase), with a key written in its header.

Encrypting an archive with a passphrase, and opening it again to check or restore it, takes **about 256 MiB of memory** for a moment: the passphrase goes through scrypt (work factor 18, 128 x 8 x 2^18 bytes). Every backup takes it once, a scheduled one or the one Orrby runs two minutes after a start to make up for a missed time included. On a server with little memory, leave that much free.

Inside, in this order and nothing else:

- the **database** (a consistent copy taken when the backup starts): accounts, rights, settings, the names and settings of the spaces, share links, the data of the components;
- **`secret.key`**, so that the secrets of the vault (S3 keys, the secrets of single sign-on and of the directory, the keys behind two-step sign-in) are not lost on a new machine;
- **the files**: every object the copy names, that is the files, their versions, the old contents of the history component, the objects of the components, and the **thumbnails** of the managed spaces (Orrby does not make a thumbnail again when its object is missing). On local disk or on S3;
- a closing record, listing any object the database names that the storage no longer had (the backup does not fail for it; the page, the log and `orrby backup` say how many).

It does **not** hold:

- the uploads in progress, and the copies in `backups/` (the copies Orrby takes before a migration or a component change);
- the secret of the Tools container;
- **the files of the mounted spaces** and their thumbnails: only their settings (name, path). Back those folders up as you do today;
- `docker-compose.override.yml` and `.env`: keep them with the archive.

The archive holds `secret.key` and the database. With a passphrase, whoever holds it cannot read it without the passphrase, but store it as carefully as the server. Without one, it is as open as the server: whoever holds it reads everything.

### Encrypted files and backups

Last checked: 2026-12-17, by reading the code of this version (`internal/serverbackup`, `internal/api`) and its tests; not run with a real server and a real bucket for this page.

When the [files are encrypted](files.md#encryption) in the bucket (1.12.0), the archive still holds them **in the clear**, with the database (which says the encryption is on) and `secret.key`. This is on purpose: the archive is encrypted by its own passphrase, and a restore on a new server needs nothing but the archive and the passphrase.

- **A backup made without a passphrase** therefore holds all your files in the clear, and `secret.key`. Orrby does not send such an archive off site while the encryption is on or being turned on: the [off-site copy](#off-site-copy) skips it and says so in its warnings (`unprotected_refused`), and the checkup of the encryption warns while the copy would be refused. Give the backups a passphrase.
- **Archives without a passphrase already sent off site before the encryption was turned on stay in the bucket**, with the files in the clear and `secret.key`, until you remove them. Orrby does not remove them: it counts them (the journal of each copy says how many were sent without a passphrase, and the window of the encryption warns) and you delete them at the provider.
- **A backup made during the pass** that encrypts the existing files is complete: it holds each file once, in the clear, and the restored server goes on with the pass.

**Restore.** The restore reads the state of the encryption from the archive's database:

- **an archive made before the encryption** (or by Orrby 1.11.1 or older) is restored in the clear, even on a bucket that holds files encrypted since: the files of the archive are written again, and the encrypted objects that the database no longer names are cleaned up with the other unused objects. The screen of the restore says "Files will be stored in the clear: this backup was made before the files were encrypted."
- **an archive made while the encryption was on** is restored on a bucket with the files encrypted again with the same key (`orrby backup check` and the screen say "Files will be encrypted in the bucket after the restore.")
- **to the local disk** (a server that has no bucket any more, [see below](#restore-to-the-local-disk-instead)): the files are stored in the clear on the disk, the encryption is turned off and its key is removed from the vault: "Files will be stored in the clear on this server's disk."
- **an object already in the bucket is kept only if it is encrypted with the key of the archive**, and has the size the archive says. Any other (in the clear, with another key, damaged) is written again from the archive, and the restore does not stop for it. This is what happens when you restore a backup of a key that was turned off, then on again with another key.

### With the `orrby backup` command

The command asks the running Orrby to write the file, so it works from a script and for a server too big to download through a browser. The file is written by Orrby: give an **absolute path of a file that does not exist yet**, in a folder that exists and that Orrby's own account can write to. The file is made as `<file>.tmp` (readable by its owner only) and put in place when it is complete.

With Docker, write inside the container, copy the file out, then remove it:

```sh
docker exec -it orrby orrby backup --out /data/orrby-backup.orrby
docker cp orrby:/data/orrby-backup.orrby .
docker exec orrby rm /data/orrby-backup.orrby
```

Without Docker, as the account that runs Orrby (`ORRBY_DATA_DIR` is how the command finds Orrby, as in [Installation](installation.md#binary-and-systemd)):

```sh
sudo -u orrby env ORRBY_DATA_DIR=/var/lib/orrby orrby backup --out /srv/backups/orrby-backup.orrby
```

The backup folder of the automatic backups ([The folder](#the-folder)) exists from the first start, so `--out` can write into it before any automatic backup ran (tried: the folder was there, empty, and the file was written). **Do not name the file like the automatic ones**: a name of the form `orrby-backup-<date>T<time>Z.orrby` in that folder counts for the **Backups kept** rotation, which can erase it. Take another name, for example `manual-<date>.orrby`: it is listed, downloadable and offered by the setup wizard like the others, and the rotation never touches it.

The passphrase is never an argument (every user of the machine sees arguments, and your shell keeps them). The command takes it from the first of these that exists:

1. `--passphrase-file <file>`: the file holds the passphrase (a line end after it is ignored);
2. the environment variable `ORRBY_BACKUP_PASSPHRASE` (with Docker: `docker exec -e ORRBY_BACKUP_PASSPHRASE=... orrby ...`, which your shell history keeps);
3. at a terminal, asked twice without echo (with Docker, `docker exec -it`).

What it printed for server A:

```
Step: database
Files: 0 of 4 (704512 of 7080933 bytes)
Backup: /srv/backups/orrby-backup.orrby
Orrby v1.3.0-1-g413e6c87, schema 38, made 2026-12-04T23:21:35Z: 2 accounts, 3 spaces, storage local
4 objects, 6376421 bytes
```

It took 0.9 s for 7 MB. Its refusals, all with exit code 1 and nothing written: `No passphrase: give --passphrase-file <file>, set ORRBY_BACKUP_PASSPHRASE, or run the command in a terminal.`; `The passphrase must have at least 12 characters.`; and, for a file that exists or a path that is not absolute, `The backup failed: give the absolute path of a new file, in a folder that exists and that Orrby can write to`. If Orrby is stopped, the command says so: it needs the running server. The path of the data folder must leave room for the socket (`<data>/run/orrby.sock` is limited to 107 bytes by the system): a longer one is refused with a message that suggests a short link.

### Check a backup

```sh
orrby backup check --in orrby-backup.orrby --passphrase-file pp.txt
```

It reads the whole file and writes nothing. For a backup made without a passphrase, leave `--passphrase-file` out: it asks for nothing. Run it on the copy you keep, not only on the one just made. For a good file:

```
Step: database
Backup: orrby-backup.orrby
Orrby v1.3.0-1-g413e6c87, schema 38, made 2026-12-04T23:21:35Z: 2 accounts, 3 spaces, storage local
4 objects, 6376421 bytes
The backup is complete and readable.
```

For a file made without a passphrase the output says so (1.8.0, schema 40):

```
Step: database
Backup: /arch/open.orrby
Orrby 1.8.0, schema 40, made 2026-12-11T18:22:44Z: 2 accounts, 2 spaces, storage local
Without a passphrase: anyone who has this file reads everything in it.
3 objects, 45088795 bytes
The backup is complete and readable.
```

Since 1.12.1, when the output is not a terminal (a log file, a pipe, a scheduled task), no `Step:` or `Files:` line is written as the check goes: a line such as `Files: 4 of 5` read later looked like a file missing. One line of the totals comes instead, just before the verdict: `Files: <read> of <counted> (<bytes read> of <bytes counted> bytes)`, the database included in the bytes. The two first numbers differ only when an object went missing while the backup was being written; the line `Warning: <n> objects the database names were missing from the storage` above it then counts them (with those already missing before). At a terminal, the lines come as before, at most one every 2 seconds. Last checked: 2026-12-25, against `TestBackupCheckProgressOffTerminal` and `TestBackupCheckTotalsAgreeWithTheMissing` (a real backup whose object went missing during its writing), not on a release binary.

Since 1.12.0, for a backup made while the [files were encrypted](files.md#encryption), `orrby backup check` adds one line saying what a restore to a bucket will do (it does not know the server it will be restored to, so it says nothing for a backup made before the encryption):

```
Files will be encrypted in the bucket after the restore.
```

The screen of the restore knows the server and the disk, and says one of three sentences: that one, "Files will be stored in the clear: this backup was made before the files were encrypted." (on a server that encrypts its files), or "Files will be stored in the clear on this server's disk." (a restore to the local disk of an encrypted backup).

A wrong passphrase gives `The passphrase does not open this backup`; a file cut short (a download that stopped), or with one byte changed, gives `The backup is incomplete: it ends before its closing record (serverbackup: the archive ends before its closing record: the file is cut or damaged: failed to decrypt and authenticate payload chunk, file may be corrupted or tampered with).`; anything else gives `This is not an Orrby server backup, or one this version cannot read`. All exit with code 1. With Docker, run it where the file is: `docker exec` needs the file inside the container.

## Scheduled backups

Orrby can write a backup by itself, in a folder of the server. It is **off by default**. In **Administration** > **Backup**, under **Automatic backup**:

1. Turn on **Turn the automatic backup on**.
2. Choose **How often** (**Every day** or **Every week**, with the **Day of the week**) and the **Time**. The time is the server's: the page says `Server time (Europe/Paris).` It follows the machine, or the zone chosen in **Administration** > **About** (see [Configuration](configuration.md#tz)); the Docker image alone runs in UTC.
3. Set **Backups kept**, from 1 to 90. After each successful backup, Orrby erases the oldest ones beyond that number. It only ever erases files named like its own (`orrby-backup-<date>T<time>Z.orrby`); other files of the folder are left alone, and so are the files you wrote with `orrby backup --out` under another name (see [With the `orrby backup` command](#with-the-orrby-backup-command)).
4. Type the **Passphrase** (12 characters or more). Orrby keeps it in the vault of secrets (the same place as the S3 keys) and never shows it. **Change the passphrase** replaces it; the old backups keep the old one.
5. Save. Orrby asks for your password if you signed in a while ago.

**Run now** writes a backup in the folder at once with the saved passphrase (save the changes first). The list **Backups in the folder** shows every `.orrby` file of the folder, whatever its name (not a link, a sub-folder or a hidden name), newest first, dated by its name when Orrby made it and by its modification time otherwise, with **Download** (it asks you to confirm it is you); **Last backup in the folder** says when, how big, how long, and why it failed if it did.

If Orrby was off at the chosen time, it makes up for it: two minutes after a start, when the last good backup is older than a day (a week, for weekly), it runs one. If an automatic backup fails, the **Overview** page shows `The last automatic backup failed on <date>.` with a link to the backup page. A backup that works clears it, and so does turning the automatic backup off. A **Run now** that fails does not raise it.

### The folder

By default the folder is `server-backups` inside the data folder (`/data/server-backups`), created readable by its owner only. The page shows the folder, its free space, and, when it is on the same disk as the data, `This folder is on the same disk as the data. A backup on the same disk is lost with it: mount another disk here.` Orrby creates the folder at each start; if it cannot (a mounted disk that is not writable), it says so in the log and starts anyway. You cannot choose another folder in the page: set `ORRBY_BACKUP_DIR`, an absolute path ([Configuration](configuration.md#orrby_backup_dir)).

A backup on the disk that fails is lost with it. **Put the folder on another disk**:

With Docker, in `docker-compose.override.yml` (next to `docker-compose.yml`, see [Set options](installation.md#set-options)), mount the disk at the folder and name it:

```yaml
services:
  orrby:
    environment:
      ORRBY_BACKUP_DIR: /backups
    volumes:
      - /mnt/backup-disk/orrby:/backups
```

Make the folder first and give it to user id 1000, the user Orrby runs as in the container (Docker would otherwise create it owned by root, and the page would say `Orrby cannot write in this folder`):

```sh
sudo install -d -o 1000 -g 1000 -m 0700 /mnt/backup-disk/orrby
docker compose up -d
```

`docker compose config` read this override together with `deploy/docker-compose.yml` and showed `ORRBY_BACKUP_DIR: /backups` and the bind mount `/mnt/backup-disk/orrby` on `/backups`. It was not started. If you already have a `volumes:` list in the override (for [existing folders](installation.md#existing-folders-on-the-server)), add the line to it.

Without Docker, mount the disk (an entry of `/etc/fstab`), make a folder on it that the account of Orrby owns, and set the variable in the unit:

```ini
Environment=ORRBY_BACKUP_DIR=/mnt/backup-disk/orrby
```

then `sudo systemctl daemon-reload && sudo systemctl restart orrby`. A folder that does not exist, or that Orrby cannot write in, is shown on the page (`This folder does not exist and cannot be created`, `Orrby cannot write in this folder`) and the automatic backup cannot be turned on.

## Off-site copy

Last checked: 2026-12-06, on a binary built from the pull request of the off-site copy (#58, schema 39), against a MinIO server (path-style, no TLS) on a Linux machine, with the `mc` client built from source. Tried: the policy below, created with `mc` and given to a new user; the copy of three backups with that user's keys (the folder held three, **Archives kept in the bucket** was 2, and an old archive had been put in the bucket first: the two newest were sent, the old one was removed, the oldest of the folder was not sent); the same copy with each of the seven rights taken out in turn; a second server at the setup wizard, listing and downloading with a read-only user, by the API. Not tried: a public provider (AWS and the others below are written from their documentation and from what Orrby sends), a versioned bucket, a bucket with object locking, an archive big enough to go in several parts, and the pause after a restore (read from the code and its tests). The screens were not driven in a browser for this page.

An automatic backup in the folder of the server is lost with the server's disk. The off-site copy sends each backup to an S3 bucket, a service that is not on the same machine. It is **off by default**.

### What is copied

- **Copied**: the files of the backup folder that Orrby itself named: the automatic backups and **Run now** (`orrby-backup-<date>T<time>Z.orrby`).
- **Copied as they are**: a backup made [without a passphrase](#without-a-passphrase) goes to the bucket without one, and the list **In the bucket** labels it **No passphrase**.
- **Not copied**: a download from your browser, a file you wrote with `orrby backup --out` under another name, a half-written `.tmp`. The copy never reads anything else in the folder.
- **Removed from the bucket**: only files with a name of the same form, directly under the folder of the copies (below). Another name, a sub-folder or another application's object in the bucket is never touched.

### Turn it on

Open **Administration** > **Backup**, section **Off-site copy**. Turn on **Copy the backups to an S3 bucket** and fill in:

| Field | What to put |
| --- | --- |
| **Endpoint URL** | The address of the service, with no path: `https://s3.eu-west-3.amazonaws.com`, `http://minio:9000`. |
| **Region (optional)** | The region of the bucket. Empty means `us-east-1`. |
| **Bucket** | The name of an existing bucket. Orrby does not create it. |
| **Folder of the copies in the bucket** | **Required.** The copies go in this folder (a prefix such as `orrby-main/`; the default is `orrby-backups/`), and only they are removed there. **One folder per server** (see below). |
| **Path-style addressing** | On for MinIO and most self-hosted services, off for AWS. |
| **Access key**, **Secret key** | The keys of a user that has only the rights listed [below](#rights-to-give-the-keys). Both together, or both empty to keep the ones saved. |
| **Archives kept in the bucket** | From 1 to 365 (14 by default). |

Save. Orrby asks for your password if you signed in a while ago. The keys go to the vault of secrets (the same place as the S3 keys of the storage and the passphrase of the backup): they are never shown again, never in the log, never in the audit journal. Leaving both fields empty keeps the saved keys, but only while the endpoint and the bucket stay the same: a new address always asks for the keys again. With the vault locked (`secret.key` missing), the keys can be neither saved nor read.

When you save with the switch on, Orrby **tests the bucket** before it keeps anything: it writes a small object under `<folder>.orrby-test/`, reads it back and deletes it. In a bucket with versioning on, it deletes that object's version by its id, so nothing of it stays. In a bucket whose versioning was turned on and then suspended, the delete leaves an empty delete marker under that object's name (`<folder>.orrby-test/<random>`, 0 bytes, no data): it holds nothing and can stay or be deleted by hand. When the keys may not delete a version (no `s3:DeleteObjectVersion`, AWS name), the test still passes, but the 64 KiB object stays under `<folder>.orrby-test/` as an old version with a delete marker, and the log says so (a `WARN` line, "the test object stays"). Such leftovers hold random bytes, no file: you can delete them by hand (this paragraph: checked 2026-12-25 against `TestS3TestObjectDeletedByVersion`, `TestS3MinioVersionedLeavesNothing` on MinIO with versioning on, and a trial on MinIO with versioning suspended; not on a public provider). The same checks as the **Storage** step of the setup show which one fails (the address, the keys, the clock, the bucket, writing, reading, deleting), and nothing is saved until all pass. A copy starts at once after the save.

The setting is refused (`The copies must go elsewhere than the server's files: choose another bucket, or a folder outside theirs.`) when the server's files are on S3 in the same bucket and the two folders overlap. With the same bucket and two folders that do not overlap, Orrby accepts it and warns: `This bucket also holds the server's files, under another folder. If the bucket is lost or emptied, the files and their copies go together: prefer another bucket.`

### When a copy starts, and what it does

A copy starts:

- after each backup written in the folder (automatic, or **Run now**);
- when you turn it on, or save it with another endpoint, bucket or folder;
- with **Copy now**, to try again without waiting (the setting must be saved and on);
- two minutes after Orrby starts, if the last copy failed or was cut by a stop of Orrby;
- one hour after the end of a failed copy, again and again until one works. The page says `Next automatic try around <date>.`

One copy runs at a time, and never while a backup is being written: a request made then waits for the end of the backup. A backup can start while a copy runs.

A copy lists the bucket, sends what the bucket lacks (the newest first), then removes what is beyond **Archives kept in the bucket**. The number counts the newest archives by the date in their name, in the folder and in the bucket together, and **the newest backup of the folder always keeps one of the places**. So the bucket can hold more than the folder (the folder keeps 7, the bucket 30: the old ones stay in the bucket), and a folder that keeps more than the bucket sends only the newest ones. Nothing is removed from the bucket before the newest archive is there: a copy that cannot send it ends in failure and removes nothing. An archive is checked after its upload (its size in the bucket must be the file's size), and a short one is removed. A second copy right after the first sends and removes nothing.

The section shows the copy that runs (the archive being sent, the numbers sent and removed), the **Last copy** (done, failed or interrupted, how long, what was sent and removed) and **In the bucket**, the list read at the end of the last copy.

### Failures and alerts

- A failed copy shows its reason in **Last copy**: the bucket did not answer (address, network, certificate), the service refused the keys or the operation (a clock too far off does that too), the bucket does not exist or is in another region, the size in the bucket is wrong, the keys cannot be read (vault locked), or the backup folder cannot be read. The log says more: `off-site copy failed`, with the code, never a key.
- The **Overview** page shows `The last off-site copy failed on <date>.` with a link to the backup page. A copy that works clears it, and so does turning the copy off. A copy cut by a stop of Orrby raises nothing. If the automatic backup itself failed, the alert of the backup is the one shown.
- **The provider refused to remove an old archive** (object locking, retention, a key that may not delete): the old archive stays in the bucket, the copy counts as done, and the page shows a warning. Give the key the right to delete, or add a lifecycle rule at the provider that removes the old ones.
- The audit journal has two lines: `backup.offsite_settings` (what changed, whether the keys changed, never the keys) and `backup.offsite_copy` (the trigger, how many were sent and removed, the reason when it failed).

### Rights to give the keys

Give the keys of the copy **only** the rights on the folder of the copies, so that a key stolen from the server cannot read or delete anything else. Orrby calls exactly these, for the copy, its test and the restore:

| Right | Used for |
| --- | --- |
| `s3:ListBucket` on the bucket, for the folder (condition `s3:prefix`) | listing the folder, finding out whether the bucket exists, and the test |
| `s3:GetObject` | checking the size of an archive after its upload, the read of the test, the download of a restore |
| `s3:PutObject` | the upload of an archive (a big one goes in several parts) and the write of the test |
| `s3:DeleteObject` | removing an old archive and the object of the test |
| `s3:ListBucketMultipartUploads`, `s3:ListMultipartUploadParts`, `s3:AbortMultipartUpload` | clearing an upload that was cut, before a name is sent again or removed, and when an upload fails |

As a policy, for the bucket `my-bucket` and the folder `orrby-main/`. `ListBucketMultipartUploads` has no condition on purpose: MinIO refuses `s3:prefix` there (`unsupported condition keys`).

```json
{
  "Version": "2012-10-17",
  "Statement": [
    {
      "Effect": "Allow",
      "Action": ["s3:ListBucketMultipartUploads"],
      "Resource": "arn:aws:s3:::my-bucket"
    },
    {
      "Effect": "Allow",
      "Action": ["s3:ListBucket"],
      "Resource": "arn:aws:s3:::my-bucket",
      "Condition": {"StringLike": {"s3:prefix": ["orrby-main/*"]}}
    },
    {
      "Effect": "Allow",
      "Action": ["s3:GetObject", "s3:PutObject", "s3:DeleteObject", "s3:AbortMultipartUpload", "s3:ListMultipartUploadParts"],
      "Resource": "arn:aws:s3:::my-bucket/orrby-main/*"
    }
  ]
}
```

What the trial showed, with this policy and a small archive (590 KB, sent in one piece): the copy worked. Without `s3:ListBucket`, the test passed and the copy failed with `The bucket refused the keys`. Without `s3:GetObject`, `s3:PutObject` or `s3:DeleteObject`, the test refused the save (reading, writing or deleting marked as a problem). The three rights on uploads in several parts were not needed for a small archive: they stay in the policy because Orrby calls them for a big one and to clear a cut upload, which this trial did not make.

To **restore only** (the [setup wizard](#restore-from-an-s3-bucket)), a key that reads is enough: `s3:ListBucket` (with the same condition) and `s3:GetObject`, nothing else. Tried: a user with only these two listed the folder and downloaded an archive with the same SHA-256 as the file in the folder; the same user got `The bucket cannot be read.` (`denied`) on another folder.

### An example with MinIO

Tried, on MinIO with `mc` (put the policy above in `policy.json`, with your bucket and folder):

```sh
mc alias set minio http://minio:9000 <root user> <root password>
mc mb minio/my-bucket
mc admin policy create minio orrby-copy policy.json
mc admin user add minio orrby-copy-user <a long secret>
mc admin policy attach minio orrby-copy --user orrby-copy-user
```

In Orrby: **Endpoint URL** `http://minio:9000`, **Region** empty, **Bucket** `my-bucket`, **Folder of the copies in the bucket** `orrby-main/`, **Path-style addressing** on, **Access key** `orrby-copy-user` and its secret. The local network is accepted; only the addresses of the cloud metadata services are refused. To see the copies: `mc ls minio/my-bucket/orrby-main/`; `mc ls --incomplete --recursive minio/my-bucket/orrby-main/` lists uploads left half-way (none after a copy that ended).

### An example with a public provider

Not tried: written from the settings AWS S3 documents. Create the bucket and an IAM user, give the user the policy above, create an access key for it, then in Orrby: **Endpoint URL** `https://s3.eu-west-3.amazonaws.com` (the endpoint of the region), **Region** `eu-west-3`, **Path-style addressing** off, the bucket, the folder and the keys. Other providers that speak S3 take the same fields, with the endpoint and the path-style setting their documentation gives.

### Good habits

- **One folder per server.** Two servers that send to the same bucket under the same folder remove each other's archives, because each one keeps only its own **Archives kept in the bucket**. Give each server its own folder (`orrby-main/`, `orrby-test/`).
- **Turn on versioning or a lifecycle rule at the provider**, on the bucket of the off-site copy. This is not advice for the bucket that holds the files of an encrypted server: there, old versions keep the files in the clear ([Old versions at the provider](files.md#old-versions-at-the-provider)). The rotation of Orrby keeps the newest archives; it is not a history. A server that is broken into could remove every copy with the key it holds. With **versioning** on the bucket, a removal only adds a mark and the archive can be brought back; add a lifecycle rule that removes old versions after a delay you choose (30 days here) and that **aborts incomplete multipart uploads** (7 days): Orrby clears the ones it knows, but a crash in the middle of the upload of a name that is never sent again leaves its parts, which take room. On AWS, for the folder `orrby-main/` (not run):

  ```sh
  aws s3api put-bucket-versioning --bucket my-bucket --versioning-configuration Status=Enabled
  aws s3api put-bucket-lifecycle-configuration --bucket my-bucket --lifecycle-configuration '{"Rules":[{"ID":"orrby","Status":"Enabled","Filter":{"Prefix":"orrby-main/"},"NoncurrentVersionExpiration":{"NoncurrentDays":30},"AbortIncompleteMultipartUpload":{"DaysAfterInitiation":7}}]}'
  ```

  Object locking, where the provider offers it, also makes a removal fail: Orrby shows the warning above and goes on.
- **Write the passphrase and the keys down somewhere other than this server.** Without the passphrase the archive cannot be opened, and without the keys you cannot reach the bucket from a new machine. A passphrase you change later applies to the next backups only: the archives already in the bucket keep the old one.
- **Check one copy now and then**: download it from the bucket and run `orrby backup check --in <file>` on it ([Check a backup](#check-a-backup)).

### After a restore: the copy is paused

The restored database brings the setting of the old server, bucket and folder included. If the old server still runs (a trial restore, a move that is not finished), its copies and the restored server's would remove each other's. So **the first start of a restored server turns the copy off** as soon as a bucket was set, whether it was on or not. The page says:

`This server was restored, and its off-site copy stays off until it is saved again. If the old server still sends its copies to this bucket, choose another prefix before turning it on.`

The log has `off-site copy paused after a restore` (with the endpoint, the bucket and the folder), and the **Last copy** and **In the bucket** list of the old server are forgotten. To start again: open **Administration** > **Backup**, change **Folder of the copies in the bucket** if the old server is still alive, turn the switch on and save. The saved keys come back with the archive, so you do not need to type them again unless the bucket changes.

The restore leaves a mark in the data folder, `restored-pause-pending`, that the first start removes once the copy is paused. If it cannot remove it, the log says `remove the mark of the pause after a restore: it will be tried again at the next start`, and nothing else changes: the copy is not paused again. A later restore into the same data folder replaces the mark, so that its own first start pauses the copy too. If the file cannot be replaced either (an immutable file, or one owned by another user), Orrby does not start, and its error names `restored-pause-pending`: remove that file from the data folder by hand, then start again. This last case is written from the code, not tried.

## Restore on a new server

A backup is restored **at the setup of a new Orrby**, before any account exists. It replaces nothing on a server already set up: to go back on a server in use, see [Upgrade and roll back](upgrade.md) and [Restore the volume](#restore-the-volume).

1. Install Orrby as for a new server ([Installation](installation.md)): if you used `docker-compose.override.yml` or a `.env`, put them next to the Compose file, and put the folders of the mounted spaces back at the same paths. Do not start the wizard yet.
2. Get the archive where Orrby can read it, in one of three ways:
   - copy it into the backup folder of the new server (`/data/server-backups` by default, or `ORRBY_BACKUP_DIR`), which Orrby has already created at its first start: with Docker, `docker cp orrby-backup.orrby orrby:/data/server-backups/`. Any file name that ends in `.orrby` will do, and the file must be readable by the user id 1000;
   - or send it from your browser in the wizard (see below);
   - or let the wizard download it from the bucket of the [off-site copy](#off-site-copy) ([Restore from an S3 bucket](#restore-from-an-s3-bucket)).
3. Open Orrby, enter the setup code ([the setup code](installation.md#the-setup-code)). The wizard asks **What do you want to do?** with two choices: **Install a new server** and **Restore a backup** (`Take up an installation saved by Orrby: the accounts, the files and the settings come back as they were.`).
4. The four steps are **Backup**, **Passphrase**, **Summary**, **Restore**:
   - **Backup**: **In the server's folder** lists the files of the folder (with **Refresh**) and says where to copy them when it is empty. **From this device**: **Choose a .orrby file** sends the file by a resumable upload; an upload that stopped goes on from where it stopped when you choose the same file again, **also after Orrby restarted**: the setup code changes at each start, so the wizard asks for the new code, then offers to go on, and the same file continues from what the server already holds (the same name and size are needed; an upload the server holds without a name is never continued). **Give up the upload** erases it on the server; if the server is still writing the last part, the wizard says so and the button tries again. **From an S3 bucket** lists the copies of the bucket and downloads one (see [Restore from an S3 bucket](#restore-from-an-s3-bucket));
   - **Passphrase**: the one typed when the backup was made. A wrong one gives `The passphrase does not match this backup.` For a backup made [without a passphrase](#without-a-passphrase) the step reads `not needed`, and the wizard says so;
   - **Summary** (**What the backup contains**): the date, the Orrby version, the number of accounts, spaces and files, the size, the storage (**On this machine's disk**, or the S3 bucket), and the **Mounted spaces** with, for each, whether the folder is there on this machine. A folder that is missing is not an error: its space stays offline until you put the folder back at the same path. For a backup from an older version, the summary adds `The database will be updated to this version of Orrby.`;
   - **Restore**: asks `Restore this backup?` (the content replaces this empty installation, then Orrby restarts by itself), then follows the restore.
5. When it is done, Orrby **restarts by itself** in the same process. The page says **Restore finished** and `Orrby is restarting. This page waits for its answer.`, then, when Orrby answers again, `Orrby answers again.` with the **Go to the sign-in** button, and puts the focus on it (a screen reader also hears that the button is ready). It never leaves by itself: select **Go to the sign-in**. Sign in with an account of the old server: accounts, passwords, rights and spaces are as they were. On server A's 7 MB, the restarted server answered 1.8 seconds after the **Restore** request.

Checked on the restored server B, from the folder and from an upload: both accounts signed in, the three files had the SHA-256 they had on A, and the thumbnail was served. What the restore does with what the new server already had: its own database and key go aside in `/data/backups/before-restore-<date>T<time>Z` (see below), and everything else of the new server is the archive's.

### The address after a restore

A backup brings the address saved in **Administration** > **Security** with it (see [Orrby's address](configuration.md#orrbys-address)), and a restored server keeps it. When the wizard is open at another address than the one the backup was made at, it says so and asks which one to keep: **Keep <the backup's address> (the backup's)**, chosen by default, or **Use <this page's address> (this page's)**. After the restore, Orrby accepts only that address for sign-ins and changes. The choice is written in the same step as the database. Nothing is asked when the backup has no address, when it is the page's own, or when `ORRBY_BASE_URL` is set (it wins).

A kept address that does not lead to the new server blocks every change; the command that clears it, on the server, is `orrby admin reset-address` ([the command](configuration.md#if-the-address-is-wrong)). This part is read from the code and its tests; the screens were not run in a browser.

### Restore from an S3 bucket

A new server can fetch a backup straight from the bucket of the [off-site copy](#off-site-copy), so you do not need the file on your own machine.

1. Install Orrby as for any restore (step 1 above) and open the wizard with the setup code. Choose **Restore a backup**.
2. In the **Backup** step, choose **From an S3 bucket** (**Pick a backup in a bucket**), then fill in the **Endpoint URL**, **Region**, **Bucket**, **Folder of the copies in the bucket** (the one the copies were put in, for example `orrby-main/`), **Path-style addressing**, **Access key** and **Secret key**. A key that only reads is enough (see [the rights](#rights-to-give-the-keys)).
3. **Show the backups** lists the `.orrby` files directly under that folder, newest first, with their date and size (the 100 newest; `Only the 100 newest are shown.` says there are more).
4. Choose one and select **Download the chosen backup**. Orrby downloads it itself, into the folder of the uploads of the wizard, and shows the progress. When it ends, the steps go on as for a file sent from your device: **Passphrase**, **Summary**, **Restore**.

The keys are used for this download only. They stay in the memory of the running Orrby and are written nowhere: not in the uploads folder, not in the log, not in the data folder (tried: after a download, the secret key was found in no file of the data folder of the new server).

**If Orrby restarts during the download** (or the machine does), the part already received stays on the server. The setup code changes at each start: the wizard asks for the new code, then says `A download was left half-way`, with the received size. The address, bucket and folder are filled in again; **type the two keys again** and select **Resume the download**: it goes on from the byte where it stopped. If the archive changed in the bucket meanwhile, the download stops with `The backup changed in the bucket during the download. Start again: it will begin from zero.` **Abandon the download** removes the part received. A part that nobody resumes is removed after 24 hours, like a file you sent. The download needs the free space of the archive, as an upload does: without it, the wizard says so before it starts.

Tried: the list and the download with a read-only key (above, an archive of 590 KB, same SHA-256 as the file in the backup folder, the key in no file). Not tried here: the resume after a restart (read from the code and its tests), and the screens in a browser.

### Versions

- A backup from a **newer** version of Orrby than the one you run is refused before anything is written (`This backup comes from a newer version of Orrby than this one. Install the latest version, then try again.`). Install the newer version, then restore.
- A backup made **without a passphrase** needs 1.8.0 or later to be read. An older Orrby (tried with the image of 1.7.0) does not say so. The restore wizard answers `400` `backup_invalid` (`This file is not a complete Orrby server backup.`) and installs nothing, as if the file were damaged. `orrby backup check` asks for a passphrase first: `No passphrase: give --passphrase-file <file>, set ORRBY_BACKUP_PASSPHRASE, or run the command in a terminal.`, and, for one of fewer than 12 characters, `The passphrase must have at least 12 characters.` The file is sound: install 1.8.0 or later, then restore it. From 1.8.0 on, Orrby says `This backup comes from a newer version of Orrby than this one` for any protection it does not know.
- A backup from an **older** version is restored, and its database is migrated at the start that follows, like an update (with the copy taken before a migration, see [Upgrade and roll back](upgrade.md)). The summary says so beforehand. This path was read from the code and its tests, not run.

### S3 storage

With S3 storage the archive holds the files too. They are written to **the bucket the backup names** (its endpoint, bucket and prefix, with the S3 keys from the vault in the archive): create that bucket first if it is gone, with the same name. An object that is already there with the same size is kept, not written again. If the bucket does not answer, the restore stops with `The backup's S3 bucket does not answer. Check the network and the rights, then try again.` The restore into a bucket is run by the project's tests against a MinIO bucket (the objects are found in it); it was not run against a real S3 service for this page.

A restore into a bucket keeps a record of the objects it creates, in the file `restore-written-s3` of the data folder (readable by its owner only). The first line says which bucket and folder it is for (the address, the bucket and the prefix, never a key of access), then one object key per line (the key is the object's name without the prefix). Only an object that the restore creates where there was none is recorded: an object that was already there with another size is written again but not recorded, so it is never erased. When a try fails or is left, the record does the cleaning, and only in these cases:

- **Another restore into the same bucket and folder**: the recorded objects that the restored database does not name are erased from the bucket.
- **A normal setup to the same bucket and folder** (`POST /api/v1/setup`), or **the next start of the installed server**: the recorded objects that its database does not name are erased, then the record goes. What could not be erased stays recorded for the next start.
- **Anything else** (another bucket, or local disk): nothing is erased, because Orrby has no keys for the old bucket. The record is renamed `restore-left-in-bucket-<date>T<time>Z.txt` in the data folder, which Orrby never erases, and the log has a line `restore: objects an earlier restore wrote stay in a bucket this server does not use`, with the number of objects, the address, the bucket, the folder and the path of the list.

After a restore that succeeds, the record is gone: the restored database names everything in it.

What to do with a list that was left: these objects did not exist before the try, so they can be deleted with the tool of the bucket, **unless the old server still uses that bucket and folder**, where they may be its own files. The first line of the list starts with `# s3`; the other lines are keys, to put after the folder. For `mc`:

```sh
tail -n +2 restore-left-in-bucket-<date>T<time>Z.txt | while read -r key; do mc rm "minio/my-bucket/<folder>$key"; done
```

Read the list first: this whole part is written from the code: this page's trial did not cut a restore, so the record, the cleaning and the list left were not seen running.

If the bucket was used by the old server, which may still run, objects that the backup does not name may be in it. **The daily cleanup of unused objects then stays held on the restored server**: the restored database gets new cleanup tokens, and the marker the old one left in the bucket does not match them, so nothing is deleted. The log says `orphan sweep held` with `the storage was last swept by another database`. Orrby deletes nothing until you remove the marker, once you know that no other server uses the bucket and the files added since the backup are not wanted: delete the object `<prefix>00000000-0000-0000-0000-000000000000` of the bucket with the tool you use for it (the same step as at the end of "Roll back" in [Upgrade and roll back](upgrade.md#roll-back)). Until then, only unused objects pile up.

### Restore to the local disk instead

Since 1.10.0, when the bucket an archive names does not answer (or no longer exists), the wizard stops with `The backup's S3 bucket does not answer. Check the network and the rights, then try again.` and offers **Restore to the local disk instead** (through the API, `POST /api/v1/setup/restore` answers `202`, then the restore fails with the code `restore_storage_unreachable`, read by `GET /api/v1/setup/restore`; nothing was put in place). It writes the files of the archive to the disk of the new server, and Orrby then uses the local storage (through the API: `storageFallback` set to `local`, only for the archive of a server that used S3; any other value is refused with `400`). The disk needs room for all the files: the wizard checks it first. The settings and keys of the S3 storage the backup named are not kept. To go back to S3 later, use [Change storage](files.md#change-storage).

### Back up and a change of storage

A server backup and a [change of storage](files.md#change-storage) exclude each other:

- A change of storage is refused while a backup runs (`409`, `backup_running`).
- A backup (**Administration** > **Backup**, `orrby backup`, the backup of the folder, the off-site copy) is refused from the start of a change until its switch (`409`, `storage_move_running`). The **automatic backup** does not fail: it waits one hour and tries again. After the switch, backups are allowed again, even while the old storage is kept.

Make the backup **before** the change: the window that confirms it says when the last one was made.

An archive made **before** a change and restored **after** it brings back the storage it named: the restored server is on the old storage again, and the files of the archive are written there (to the bucket it names for S3: create it first if it is gone, or use [Restore to the local disk instead](#restore-to-the-local-disk-instead)). An archive made **after** the switch names the new storage.

A restore **forgets the old storage that was kept**, as if you had chosen **Forget the old storage…**: the restored database no longer follows it, and nothing is erased in it. If you want the space back, empty it by hand with the tool of the storage. A change of storage that was open when the archive was made is closed too. An archive made by a version before 1.10.0 is restored as it is.

**Erase the old storage…** and **Forget the old storage…** are described in [Change storage](files.md#change-storage). Erasing is refused while the current storage does not answer, and stops when something was written to the old storage after the switch (`old_in_use`: another installation writes there, for example an archive restored on another server that took this storage for its own, or another application in the same bucket). Erasing also ends such a restored copy: an Orrby restored elsewhere from an archive made before the change keeps using the old storage, and stops working once it is erased. **Forget the old storage…** never touches the old storage.

### After a restore: the cleanup of unused objects

Once a day, Orrby deletes the stored objects that nothing names any more (first tour one hour after a start). Before it deletes anything it checks the marker object it left in the storage, `00000000-0000-0000-0000-000000000000` (under the prefix, for S3): if the marker is not the one of this database, it deletes nothing (`orphan sweep held` in the log).

**On a new local disk, nothing to do.** The new server marks its storage at its first start, before the wizard. The restored database takes that marker over: after the restore and the restart, the log has no `orphan sweep held` (tried on server B). This holds when the storage holds only what the backup names. The cleanup stays **held** in two cases:

- **the marker is another server's**: a bucket that the old server still uses (above). The log says `orphan sweep held` with `the storage was last swept by another database`;
- **the local storage holds objects the backup does not name**: a data folder that was used before. The log says `restore: the storage holds objects the restored database does not name; the restored server's sweep will hold` during the restore, then `orphan sweep held` at each start (tried on server B: the log named the object).

Nothing is lost when it holds, only unused files are not cleaned. To let the cleanup run, check that no other server uses the storage and that you do not want the files the backup does not name, then remove the marker and restart Orrby: `docker exec orrby rm /data/files/objects/00/00000000-0000-0000-0000-000000000000` (without Docker, the same file under the data folder; for S3, the object `<prefix>00000000-0000-0000-0000-000000000000` of the bucket, as at the end of "Roll back" in [Upgrade and roll back](upgrade.md#roll-back)). **The next tour deletes every object that nothing names and that is older than 24 hours.**

**What a restore that fails leaves on local disk.** A restore writes the keys of its objects to the file `restore-written` in the data folder, then the objects. If it fails or is left, a new try of the same archive goes on with them. They are erased when something else follows: another archive restored (the ones its database does not name go), a normal setup, or the next start once setup is done. You do nothing, and the file is gone after a restore that succeeds.

### Two-step sign-in

The archive also brings back the two-step sign-in of the day it was made: recovery codes that were replaced since then become valid again, and two-step sign-in that was turned off since then is on again. After a restore, ask everyone who uses two-step sign-in to make new recovery codes (**My account** > **Make new recovery codes**, see [Accounts](accounts.md#after-restoring-an-older-backup)), and check that nobody who turned it off on purpose has it back.

## What stays fragile

- **A restore that stopped goes on by size only.** If a restore stops (a full disk, Orrby stopped), you run it again and it keeps every object that is already in the storage **with the right size**. It does not compare the content: an object of the right size but wrong content is kept. Run the restore again on a clean storage if you doubt one. On local disk, what a failed restore wrote and that another restore or a setup does not need is removed by Orrby itself.
- **The old files stay.** `/data/backups/before-restore-<date>T<time>Z` holds the database and key the new server had before the restore. Orrby never removes these folders. They hold nothing of yours, and cost little: delete them when the restored server works.
- **A bucket that is full or does not answer** stops the restore (`The backup's S3 bucket does not answer...`); what it wrote before stays in the bucket (see [S3 storage](#s3-storage) for what to do with it).
- **`orrby backup --out` checks no free space before it writes.** The backup of the folder and the download of **Administration** do (`There is not enough free space to make the backup.`); the command only finds out when the disk is full, then stops, removes its partial file and says `there is not enough free space for the backup`. Look at the free space of the folder first. A file of the folder that a stopped backup left half-written (`.tmp`) is removed by the next backup; a `<file>.tmp` that the command finds in its way is not removed for you, and the message gives the `rm` to run.
- **A backup is not a copy of the mounted folders**, and the passphrase is not recoverable (above).
- **A backup without a passphrase is open to whoever has it**, and proves nothing about who made it ([Without a passphrase](#without-a-passphrase)).
- **The page cannot tell a cut download from a whole one.** If your browser's download stopped on the way, the file is incomplete: check it with `orrby backup check`.

## Back up the volume yourself

Last checked: 2026-11-29, on an image built from `main` at 9ce2cfe (schema 36) with Docker Compose and the `deploy/docker-compose.yml` of that commit, local storage. A 0.7.0 install (two accounts, a 5 MiB file of random bytes and a text file) was backed up as written below, updated to `main`, put back by the copy, then deleted with `docker compose down -v` and restored in the same folder after `docker compose create`: both files came back with the same SHA-256, and the account signed in. The trial used the project name `d331b` (so the volume was `d331b_data`, where yours is `orrby_data`), the container name `orrby-d331b` and port 18355 in place of `orrby` and 8080. The section "Without Docker" was not run: see it. "If secret.key is lost": 2026-11-29, same image, run with no stored secret; the case with a stored secret was read in the code (`internal/secrets/secrets.go`) and its test (`internal/secrets/key_test.go`), not run.

This is the method of 1.0 to 1.3, which has no passphrase: it copies the volume with Orrby stopped. Prefer it when you want the exact files of a stopped server, for example before an update you can undo, or when the server is too big for the backup above. Everything Orrby keeps is in the `/data` volume (`orrby_data` with the Compose file of this repository), except your settings and the existing folders (see the end of [Back up the volume](#back-up-the-volume)):

| In `/data`   | What it is                                                                                                                                                                                                                                                                                                                      |
| ------------ | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `orrby.db`   | The database. While Orrby runs, part of it can still be in `orrby.db-wal`, so the files of a running server are not a consistent copy: stop the container first.                                                                                                                                                                |
| `secret.key` | The key that encrypts the stored secrets (S3 keys, client secrets, and the keys behind the codes of two-step sign-in). Keep it with `orrby.db`.                                                                                                                                                                                                                                    |
| `files/`     | The files themselves. `files/objects/00/00000000-0000-0000-0000-000000000000` is not a file of yours: it is the marker of Orrby's daily cleanup, written again when Orrby starts, so its checksum changes after a restore.                                                                                                      |
| `previews/`  | The thumbnails and previews of the files in existing folders.                                                                                                                                                                                                                                                                   |
| `uploads/`   | Uploads in progress.                                                                                                                                                                                                                                                                                                            |
| `run/`       | The socket the `orrby` command talks to while Orrby runs. Nothing to keep: it is in the archive as an empty folder, and Orrby makes the socket again at start.                                                                                                                                                                 |
| `backups/`   | Copies of the database that Orrby takes before it migrates it (see [Upgrade and roll back](upgrade.md)), before it adds or erases a component (see [Copies taken before a component change](#copies-taken-before-a-component-change)), and before an administrator resets the vault (**Administration** > **Storage**, or `orrby secrets reset`). **This is not a backup**: it sits in the same volume as the data, and holds no file. |

### Back up the volume

Run these in the folder that holds `docker-compose.yml`. The archive is written in the current folder, readable by you only:

```sh
docker compose stop
docker run --rm -v orrby_data:/data -v "$PWD":/backup alpine:3.24 \
  sh -c "umask 077 && tar -czf /backup/orrby-data-$(date +%F).tar.gz -C /data . && chown $(id -u):$(id -g) /backup/orrby-data-$(date +%F).tar.gz"
docker compose start
```

Stopping the container takes the consistent copy: after a clean stop, `/data` holds `orrby.db` alone, without `orrby.db-wal` or `orrby.db-shm`. Orrby is unavailable while it is stopped.

Move the archive to another disk or another machine: a backup in the same place as the volume is lost with it. To restore, copy it back into the folder that holds `docker-compose.yml`: the commands below read it from there. **An archive that holds `secret.key` and `orrby.db` gives the stored secrets to whoever holds the archive**: store it as carefully as the server itself.

The archive holds neither your settings nor the files of the existing folders. Back them up separately, and keep them with the archive:

- `docker-compose.override.yml` and `.env`, if you have them, from the folder that holds `docker-compose.yml`;
- the folders that `docker-compose.override.yml` mounts under `/mnt` (`/srv/movies`, `/srv/photos` in [Installation](installation.md#existing-folders-on-the-server)): Orrby shows them where they are and never copies them into `/data`. Only their thumbnails are in the archive (`previews/`).

On a new server, put those folders back at the same paths on the host before you restore: the spaces of the restored database point to their paths under `/mnt` (`/mnt/movies`), and `docker-compose.override.yml` mounts the host folders there.

### Restore the volume

This replaces everything in the volume with the archive. If the volume still holds data you may want, make a backup of it first. With S3 storage the archive holds the database but not the files: the files added to the bucket after the backup are named by no row of the restored database. Orrby then stops its daily cleanup of those objects instead of deleting them (log line `orphan sweep held`): see the end of "Roll back" in [Upgrade and roll back](upgrade.md#roll-back) to let it run again once you are sure.

The archive also brings back the two-step sign-in of the day it was made: recovery codes that were replaced since then become valid again, and two-step sign-in that was turned off since then is on again. After a restore, ask everyone who uses two-step sign-in to make new recovery codes (**My account** > **Make new recovery codes**, see [Accounts](accounts.md#after-restoring-an-older-backup)), and check that nobody who turned it off on purpose has it back.

On a new server, first get the folder of the Compose file back: fetch `docker-compose.yml` as in [Installation](installation.md#docker-compose), copy your own `docker-compose.override.yml` and `.env` next to it (the archive holds `/data` only), put the existing folders back as said at the end of [Back up the volume](#back-up-the-volume), and create the container and its volume without starting them:

```sh
docker compose create
```

Without this step, the `docker run` below creates the volume itself, and every later Compose command warns ``volume "orrby_data" already exists but was not created by Docker Compose. Use `external: true` to use an existing volume``: Orrby works the same, and the warning can be ignored.

Then, on the same server or a new one, run these in the folder that holds `docker-compose.yml`, with the archive copied next to it. Name the archive to restore in `ARCHIVE`:

```sh
ARCHIVE=orrby-data-2026-11-16.tar.gz
docker compose stop
docker run --rm -e ARCHIVE=$ARCHIVE -v orrby_data:/data -v "$PWD":/backup alpine:3.24 \
  sh -c 'find /data -mindepth 1 -delete && tar -xzf /backup/$ARCHIVE -C /data && chown -R 1000:1000 /data'
docker compose up -d
```

Orrby runs as user id 1000 in the container, so everything in `/data` has to belong to 1000:1000 (the `chown`).

The log (`docker logs orrby`) then shows `database ready` and `orrby listening`, with no setup code: Orrby opens on its sign-in page, not on the setup wizard. Sign in and check that your files are there. Accounts, passwords, rights, the names of the spaces and the open sessions come back with the database: a browser that was signed in stays signed in. The archive must come from the same Orrby version or an older one: see [Upgrade and roll back](upgrade.md) for what happens with a newer database. An archive made by an older version is migrated at the first start, like an update: the log then shows `copying the database before migrating` and `database copied before migrating` before `database ready`, and `/data/backups` holds the copy. Restoring a 0.7.0 archive on `main` took the copy `orrby-35-to-36-<date>.db`.

### Calendar sync after the volume is put back

Last checked: 2026-12-07, on a binary built at `v1.5.0-55-g95e06b79` (local storage, then a database put back over a newer one).

With the **Calendar sync (CalDAV)** component, a phone or a computer keeps ETags and tokens that name a state of the calendar. A database put back goes back in time, and a device could take an old state for the current one. Orrby gives every device a new "sync generation" so that all of them load their calendars again; what you do depends on where the files are:

- **Local storage**: the database and the file that marks the storage come back together, and Orrby cannot see it. After the restart, run once, on the server:

  ```sh
  docker exec orrby orrby sync renew
  ```

  Without Docker, as the user Orrby runs as, with the same `ORRBY_DATA_DIR`: `orrby sync renew` (the same way as `orrby admin reset-password` in [Accounts and sign-in](accounts.md#locked-out-a-temporary-password); Orrby must be running). It prints `Done: every phone and computer that syncs its calendars loads them again at its next sync.` and logs `calendar sync: a new sync generation, devices load their calendars again`. Tried.
- **S3 storage**, where the objects stay while the database goes back: nothing to do. At the start, Orrby sees that the storage was last swept by another database and draws a new generation by itself, once, with the line `calendar sync: the database is older than the storage (a copy put back): a new sync generation, devices load their calendars again` (level `WARN`, next to `orphan sweep held`). The trial put an older database over a newer one on local storage, which gave the same line, because the storage's marker then named another database, as it does with S3. A **restore of a whole backup** at the setup does it too, as the code and its tests say (not run again here).

Do it also if you only suspect it: a new generation costs the devices one full reload and nothing else.

### Restoring a copy made before 1.0

Last checked: 2026-11-29, on an image built from `main` at 9ce2cfe: a 0.7.0 archive restored with `ORRBY_BASE_URL=https://orrby.example` (so over https, the cookies are named `__Host-orrby_session`), then the tests named below.

A copy made before 1.0 has no `host_cookies_since` row in the table `settings`. Orrby writes it at the first start after the restore, once, with the date of that start (`internal/api/cookies.go`), so every session in the copy counts as older than 1.0. Over https, a browser that was signed in stays signed in: Orrby accepts its cookie under the old name (`orrby_session`) once and sets it again under `__Host-orrby_session` (the trial: 200, then the `__Host-` cookie set and the old one cleared). Nothing to do. A session opened after the restore is never accepted under the old name (trial: 401; `TestHostCookieFreshSessionUnderOldNameRefused`, `TestAdoptLegacySessionPure`). Orrby has no command that signs everybody out: if you want it, each person signs out of the app, or you give an account a temporary password (`orrby admin reset-password <user>`, which ends that account's sessions and tokens, local accounts only). Over plain http, nothing changes.

## Without Docker (binary and systemd)

Not run for this page, written from the layout of [Installation](installation.md#binary-and-systemd): the data folder is `/var/lib/orrby` and the service is `orrby`. The reasoning is the same as above: stop Orrby, archive the folder, start it again.

```sh
sudo systemctl stop orrby
sudo tar -czf "orrby-data-$(date +%F).tar.gz" -C /var/lib/orrby .
sudo systemctl start orrby
```

To restore, stop Orrby, empty `/var/lib/orrby`, extract the archive in it, give it back to the service user, and start:

```sh
sudo systemctl stop orrby
sudo find /var/lib/orrby -mindepth 1 -delete
sudo tar -xzf orrby-data-2026-11-16.tar.gz -C /var/lib/orrby
sudo chown -R orrby:orrby /var/lib/orrby
sudo systemctl start orrby
```

The archive holds `secret.key` and `orrby.db`: keep it readable by root only (`sudo chmod 600` on it), and move it off the machine.

## Copies taken before a component change

Last checked: 2026-11-18, against the tests of `internal/addonhost` (`TestApplyEraseCopiesThenDropsEverything`, `TestApplyWithTheSampleAddon`), and on a binary of `main` where adding Notes took the copy `backups/orrby-before-addons-<date>.db`.

Before it adds a component (its tables are created or updated) or erases one's data, Orrby copies the database to `/data/backups/orrby-before-addons-<date>T<time>Z.db` (UTC; `-2`, `-3`... when two copies fall in the same second). Removing a component and keeping its data takes no copy: nothing is dropped. Orrby keeps the 5 newest of these copies and removes the older ones; the copies taken before a migration are counted apart and never removed by them.

When the copy cannot be written (no space, `/data/backups` not writable), nothing changes: the component is neither added nor erased.

To get erased data back, put the copy taken just before the erase in place of `orrby.db` as in step 2 of "Roll back" in [Upgrade and roll back](upgrade.md#roll-back), with `COPY=orrby-before-addons-...` instead. Everything written after the copy (files added, accounts changed) is lost with it: take a backup first ([Back up the volume](#back-up-the-volume)).

## Version history

Last checked: 2026-11-19, against `internal/history` and `internal/addonhost/history.go` and their tests, not yet on a release image.

With the Version history component added, an old version of a file is not a copy: it is the object the file had in the storage (`files/objects/`, or the S3 bucket), and only `orrby.db` says which file and which date it belongs to. **Back up the database and the storage together**, in the same backup (the archive of [Back up the volume](#back-up-the-volume) does): a database without its objects lists versions whose content is gone (410 `version_gone` when one is opened, and the log line `old version missing`), and objects without their database are named by nothing.

The version ids the screens and links use are sealed with a key derived from `secret.key`. A restored `orrby.db` with the `secret.key` of the same archive keeps them. With a new key (possible only when no secret was stored, see below), the history still works, but an address of a version taken before (a bookmark, a link sent to someone) no longer opens.

While the secret store is locked (`secret.key` missing or of another installation, see below), the component is in error: its screens and routes answer 503 `addon_in_error` and no version can be read or restored. Recording goes on, on purpose: the triggers of the core write every change whatever the component's state, and the start of the timeline does not move. Once the right `secret.key` is back and Orrby restarted, the whole history is there, the changes made while it was locked included.

## If secret.key is lost

Last checked: 2026-12-18 for the paragraph on encrypted files (a MinIO bucket, `secret.key` removed: `503 storage_unavailable` on every read and upload); 2026-11-15 for the rest, with a database that held one stored secret.

Without the key file, Orrby still starts and the files on the local disk stay reachable (the files in an S3 bucket do not: their keys are stored secrets), but the stored secrets are locked. The log says so:

```
"level":"ERROR","msg":"secret.key is missing but orrby.db holds 1 secret: restore it from your backup, then restart Orrby"
```

Put back the `secret.key` of the archive made with that `orrby.db` (the other files of the volume stay as they are), then restart:

```sh
ARCHIVE=orrby-data-2026-11-16.tar.gz
docker compose stop
docker run --rm -e ARCHIVE=$ARCHIVE -v orrby_data:/data -v "$PWD":/backup alpine:3.24 \
  sh -c 'tar -xzf /backup/$ARCHIVE -C /data ./secret.key && chown 1000:1000 /data/secret.key'
docker compose up -d
```

The log then says `secret key matches 1 stored secret`. A key of another installation gives `secret.key does not match the stored secrets`: the same fix applies.

**With the encryption of the files turned on** (added in 1.12.0 and read from the code, not run on a real bucket) ([Encryption](files.md#encryption)), the files key lives in the vault, so a lost `secret.key` without any copy also locks the files. The S3 keys are in the same vault, so Orrby cannot open the bucket at all: every read and every upload answers `503 storage_unavailable` (not `files_key_locked`, which only appears when the bucket opens and the files key does not), **Administration** > **Storage** says "Blocked: vault locked", and a running pass is held. The recovery key you downloaded brings everything back. Reset the vault with it, giving the file as it was downloaded. With Docker, read it on the standard input (`--recovery-key -`), which needs `--yes` since the standard input is then taken by the key:

```sh
docker exec -i orrby orrby secrets reset --yes --recovery-key - < orrby-files-key-2026-12-17.txt
```

Without Docker, `orrby secrets reset --recovery-key <file>` reads the file and asks to confirm. The reset takes a copy of the database first, as it always does, then stores the files key again from the recovery key: the encrypted files can be read again once the S3 keys, which the reset erased with the other secrets (two-step codes too), are entered again in **Administration** > **Storage**: until then the answer stays `503 storage_unavailable`. A reset **without** the recovery key is refused (`files_encrypted`, "files are encrypted: give their recovery key, nothing was erased") and a recovery key that is not the one in use is refused too (`recovery_key_mismatch`), each time with nothing changed. Without `secret.key` and without the recovery key, the encrypted files cannot be read by anyone.

When a `secret.key.old-<date>` file sits next to the key, the log names it (`A previous key was set aside as secret.key.old-...`): Orrby sets the key it replaces aside under that name and never deletes it. If it is the right one, copy it back as `secret.key` and restart. Without any copy of the key, the secrets cannot be recovered and have to be entered again. This includes the keys behind the codes of two-step sign-in: an app's code cannot be typed in again, so each person turns two-step sign-in on again and scans a new QR code (they sign in with a recovery code meanwhile). While the vault is locked, turning it on answers that the vault is locked: reset the vault first (**Administration** > **Storage**), which lists what it erases, then turn it on again. See [Accounts](accounts.md#the-key-and-secretkey).

**Version history**: while the vault is locked, the **Version history** component is in error (`503 addon_in_error`), since it seals the ids of the versions with a key derived from `secret.key`; no version is lost, and changes keep being recorded. Once the vault is reset (**Administration** > **Storage** or `orrby secrets reset`, with or without the recovery key), the component starts again on its own, without a restart, with every version of before. The ids of the versions change with the new key: a link to a version copied before the reset no longer opens, while the version itself is still listed in the history of its file. Only the component put in error by the locked vault starts again: one in error for another reason, or whose update failed, stays as it is. Last checked: 2026-12-25, against `TestVaultResetBringsHistoryBackWithoutRestart` (local disk), `TestVaultResetStartsOnlyAHistoryInErrorForTheLockedStore` and `TestVaultResetLeavesOtherHistoriesAlone`.

When no secret is stored yet (no S3 storage, for example), a missing `secret.key` costs nothing: Orrby creates a new one at the next start, and logs these two lines, which need nothing from you:

```
"msg":"created the secret key: back it up with orrby.db, or every secret will have to be entered again"
"msg":"the key check was made with another secret.key, but no secret was stored: recorded the current key"
```

Putting the old key back as above logs the second line again.
