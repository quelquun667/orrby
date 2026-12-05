# Back up and restore

Last checked: 2026-12-05, on a binary built from `main` at 413e6c87 (version 1.3.0-1, schema 38), without Docker, local storage, `TZ=Europe/Paris`. Server A: Alex (administrator) and Sam, a 6 MiB file of random bytes, a text file, a PNG with its thumbnail, a mounted space and the Notes component. Tried: **Administration** > **Backup** read in a browser at 1440 x 900 (the download, the schedule and **Run now** were driven by the API with `curl`-style requests, not clicked); `orrby backup --out` with a passphrase file, with `ORRBY_BACKUP_PASSPHRASE` and typed at a terminal, and its refusals (no passphrase, a short one, a file that exists, a relative path); `orrby backup check` on a good file, with a wrong passphrase, on a cut file and on a file that is not a backup; a restore at the setup wizard of a new server B (from the folder, and from a file sent by tus in two parts) and, in a browser, the choice, passphrase and summary steps of the wizard on a third new server; the sign-in of both accounts and the SHA-256 of all three files, and the thumbnail, on the restored server. Not tried: Docker (`docker exec`, `docker cp`; only `docker compose config` was run on the override below, and it read), S3 (read from the code), an archive of a newer or an older version, a full disk, a bucket that does not answer, the final screens of the wizard (the restore ran by the API), a phone. The old methods below were last checked as their own lines say.

Second check, 2026-12-05, on a binary built from `main` at 73972fcb (schema 38), local storage, without Docker: `orrby backup --out` into the backup folder right after the first start (the folder was there, empty, mode 700); a restore from the folder at the wizard of a new server B, by the API (accounts, three files with the same SHA-256, the thumbnail), and its log; the same restore on a server B whose folder already held an object of another server. Not tried: S3 against a real service (the project's tests restore into a MinIO bucket), the browser steps of the wizard (the upload that goes on after a restart, **Give up the upload**, **Go to the sign-in**: read from the web code and its tests), a phone.

Orrby can write one encrypted file that holds the whole server, and read it back at setup on a new machine. This is the backup to use. Copying the data volume yourself ([Back up the volume yourself](#back-up-the-volume-yourself)) still works and is kept for when you prefer it.

## Back up from Orrby

### In the browser

Open **Administration** > **Backup**. Under **Back up now**:

1. Type a **Passphrase** of at least 12 characters, with no other rule, then the same one under **Confirm the passphrase**. The counter under the field shows `0 characters of at least 12`.
2. Select **Back up now**. If you signed in a while ago, Orrby asks for your password first (see [Confirm it is you](accounts.md#confirm-it-is-you)).
3. The browser downloads `orrby-backup-<date>T<time>Z.orrby` (UTC) as the archive is made. **Keep the page open until the download ends**: a file that stops short is useless, and Orrby cannot tell your browser it is incomplete (`orrby backup check` below does).

The page shows the size to expect before encryption (6.8 MB for server A) and, while a backup runs, its step and how many files are done. Only one backup runs at a time: asking for a second answers that one is already being made.

**The passphrase cannot be recovered.** Nobody, you included, can open the file without it. Keep it somewhere that is not this server.

### What the archive holds

One file, encrypted with a passphrase (the age format, the same as the archive of [Export and import your data](export-import.md)). Inside, in this order and nothing else:

- the **database** (a consistent copy taken when the backup starts): accounts, rights, settings, the names and settings of the spaces, share links, the data of the components;
- **`secret.key`**, so that the secrets of the vault (S3 keys, the secrets of single sign-on and of the directory, the keys behind two-step sign-in) are not lost on a new machine;
- **the files**: every object the copy names, that is the files, their versions, the old contents of the history component, the objects of the components, and the **thumbnails** of the managed spaces (Orrby does not make a thumbnail again when its object is missing). On local disk or on S3;
- a closing record, listing any object the database names that the storage no longer had (the backup does not fail for it; the page, the log and `orrby backup` say how many).

It does **not** hold:

- the uploads in progress, and the copies in `backups/` (the copies Orrby takes before a migration or a component change);
- the secret of the Tools container;
- **the files of the mounted spaces** and their thumbnails: only their settings (name, path). Back those folders up as you do today;
- `docker-compose.override.yml` and `.env`: keep them with the archive.

The archive holds `secret.key` and the database. It is encrypted, so whoever holds it cannot read it without the passphrase, but store it as carefully as the server.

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

It reads the whole file and writes nothing. Run it on the copy you keep, not only on the one just made. For a good file:

```
Step: database
Backup: orrby-backup.orrby
Orrby v1.3.0-1-g413e6c87, schema 38, made 2026-12-04T23:21:35Z: 2 accounts, 3 spaces, storage local
4 objects, 6376421 bytes
The backup is complete and readable.
```

A wrong passphrase gives `The passphrase does not open this backup`; a file cut short (a download that stopped) gives `The backup is incomplete: it ends before its closing record`; anything else gives `This is not an Orrby server backup, or one this version cannot read`. All exit with code 1. With Docker, run it where the file is: `docker exec` needs the file inside the container.

## Scheduled backups

Orrby can write a backup by itself, in a folder of the server. It is **off by default**. In **Administration** > **Backup**, under **Automatic backup**:

1. Turn on **Turn the automatic backup on**.
2. Choose **How often** (**Every day** or **Every week**, with the **Day of the week**) and the **Time**. The time is the server's: the page says `Server time (Europe/Paris).` The Docker image runs in UTC; set `TZ` to change it (see [Configuration](configuration.md#tz)).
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

## Restore on a new server

A backup is restored **at the setup of a new Orrby**, before any account exists. It replaces nothing on a server already set up: to go back on a server in use, see [Upgrade and roll back](upgrade.md) and [Restore the volume](#restore-the-volume).

1. Install Orrby as for a new server ([Installation](installation.md)): if you used `docker-compose.override.yml` or a `.env`, put them next to the Compose file, and put the folders of the mounted spaces back at the same paths. Do not start the wizard yet.
2. Get the archive where Orrby can read it, in one of two ways:
   - copy it into the backup folder of the new server (`/data/server-backups` by default, or `ORRBY_BACKUP_DIR`), which Orrby has already created at its first start: with Docker, `docker cp orrby-backup.orrby orrby:/data/server-backups/`. Any file name that ends in `.orrby` will do, and the file must be readable by the user id 1000;
   - or send it from your browser in the wizard (see below).
3. Open Orrby, enter the setup code ([the setup code](installation.md#the-setup-code)). The wizard asks **What do you want to do?** with two choices: **Install a new server** and **Restore a backup** (`Take up an installation saved by Orrby: the accounts, the files and the settings come back as they were.`).
4. The four steps are **Backup**, **Passphrase**, **Summary**, **Restore**:
   - **Backup**: **In the server's folder** lists the files of the folder (with **Refresh**) and says where to copy them when it is empty. **From this device**: **Choose a .orrby file** sends the file by a resumable upload; an upload that stopped goes on from where it stopped when you choose the same file again, **also after Orrby restarted**: the setup code changes at each start, so the wizard asks for the new code, then offers to go on, and the same file continues from what the server already holds (the same name and size are needed; an upload the server holds without a name is never continued). **Give up the upload** erases it on the server; if the server is still writing the last part, the wizard says so and the button tries again;
   - **Passphrase**: the one typed when the backup was made. A wrong one gives `The passphrase does not match this backup.`;
   - **Summary** (**What the backup contains**): the date, the Orrby version, the number of accounts, spaces and files, the size, the storage (**On this machine's disk**, or the S3 bucket), and the **Mounted spaces** with, for each, whether the folder is there on this machine. A folder that is missing is not an error: its space stays offline until you put the folder back at the same path. For a backup from an older version, the summary adds `The database will be updated to this version of Orrby.`;
   - **Restore**: asks `Restore this backup?` (the content replaces this empty installation, then Orrby restarts by itself), then follows the restore.
5. When it is done, Orrby **restarts by itself** in the same process. The page says **Restore finished** and `Orrby is restarting. This page waits for its answer.`, then, when Orrby answers again, `Orrby answers again.` with the **Go to the sign-in** button, and puts the focus on it (a screen reader also hears that the button is ready). It never leaves by itself: select **Go to the sign-in**. Sign in with an account of the old server: accounts, passwords, rights and spaces are as they were. On server A's 7 MB, the restarted server answered 1.8 seconds after the **Restore** request.

Checked on the restored server B, from the folder and from an upload: both accounts signed in, the three files had the SHA-256 they had on A, and the thumbnail was served. What the restore does with what the new server already had: its own database and key go aside in `/data/backups/before-restore-<date>T<time>Z` (see below), and everything else of the new server is the archive's.

### Versions

- A backup from a **newer** version of Orrby than the one you run is refused before anything is written (`This backup comes from a newer version of Orrby than this one. Install the latest version, then try again.`). Install the newer version, then restore.
- A backup from an **older** version is restored, and its database is migrated at the start that follows, like an update (with the copy taken before a migration, see [Upgrade and roll back](upgrade.md)). The summary says so beforehand. This path was read from the code and its tests, not run.

### S3 storage

With S3 storage the archive holds the files too. They are written to **the bucket the backup names** (its endpoint, bucket and prefix, with the S3 keys from the vault in the archive): create that bucket first if it is gone, with the same name. An object that is already there with the same size is kept, not written again. If the bucket does not answer, the restore stops with `The backup's S3 bucket does not answer. Check the network and the rights, then try again.` The restore into a bucket is run by the project's tests against a MinIO bucket (the objects are found in it); it was not run against a real S3 service for this page.

A restore into a bucket does not keep a record of what it writes (the record of [the cleanup after a restore](#after-a-restore-the-cleanup-of-unused-objects) is for local disk only). When a try fails, the objects it wrote stay in the bucket, and a restore of another archive into the same bucket does not remove them. They are not named by the database you end up with, so they only take room. What to do:

- if the bucket and its prefix serve only the restored server (the old one is gone), delete them with the tool you use for the bucket, or leave them: once the cleanup runs on the restored server, it deletes the objects nothing names after 24 hours (unless it finds so many that it holds, see below);
- if the old server still uses the bucket, **delete nothing**: those objects have the same keys as the old server's own.

If the bucket was used by the old server, which may still run, objects that the backup does not name may be in it. **The daily cleanup of unused objects then stays held on the restored server**: the restored database gets new cleanup tokens, and the marker the old one left in the bucket does not match them, so nothing is deleted. The log says `orphan sweep held` with `the storage was last swept by another database`. Orrby deletes nothing until you remove the marker, once you know that no other server uses the bucket and the files added since the backup are not wanted: delete the object `<prefix>00000000-0000-0000-0000-000000000000` of the bucket with the tool you use for it (the same step as at the end of "Roll back" in [Upgrade and roll back](upgrade.md#roll-back)). Until then, only unused objects pile up.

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

Last checked: 2026-11-15, with a database that held one stored secret.

Without the key file, Orrby still starts and the files stay reachable, but the stored secrets are locked. The log says so:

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

When a `secret.key.old-<date>` file sits next to the key, the log names it (`A previous key was set aside as secret.key.old-...`): Orrby sets the key it replaces aside under that name and never deletes it. If it is the right one, copy it back as `secret.key` and restart. Without any copy of the key, the secrets cannot be recovered and have to be entered again. This includes the keys behind the codes of two-step sign-in: an app's code cannot be typed in again, so each person turns two-step sign-in on again and scans a new QR code (they sign in with a recovery code meanwhile). While the vault is locked, turning it on answers that the vault is locked: reset the vault first (**Administration** > **Storage**), which lists what it erases, then turn it on again. See [Accounts](accounts.md#the-key-and-secretkey). When no secret is stored yet (no S3 storage, for example), a missing `secret.key` costs nothing: Orrby creates a new one at the next start, and logs these two lines, which need nothing from you:

```
"msg":"created the secret key: back it up with orrby.db, or every secret will have to be entered again"
"msg":"the key check was made with another secret.key, but no secret was stored: recorded the current key"
```

Putting the old key back as above logs the second line again.
