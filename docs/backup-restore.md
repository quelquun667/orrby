# Back up and restore

Last checked: 2026-11-29, on an image built from `main` at 9ce2cfe (schema 36) with Docker Compose and the `deploy/docker-compose.yml` of that commit, local storage. A 0.7.0 install (two accounts, a 5 MiB file of random bytes and a text file) was backed up as written below, updated to `main`, put back by the copy, then deleted with `docker compose down -v` and restored in the same folder after `docker compose create`: both files came back with the same SHA-256, and the account signed in. The trial used the project name `d331b` (so the volume was `d331b_data`, where yours is `orrby_data`), the container name `orrby-d331b` and port 18355 in place of `orrby` and 8080. The section "Without Docker" was not run: see it. "If secret.key is lost": 2026-11-29, same image, run with no stored secret; the case with a stored secret was read in the code (`internal/secrets/secrets.go`) and its test (`internal/secrets/key_test.go`), not run.

Everything Orrby keeps is in the `/data` volume (`orrby_data` with the Compose file of this repository), except your settings and the existing folders (see the end of [Back up](#back-up)):

| In `/data`   | What it is                                                                                                                                                                                                                                                                                                                      |
| ------------ | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `orrby.db`   | The database. While Orrby runs, part of it can still be in `orrby.db-wal`, so the files of a running server are not a consistent copy: stop the container first.                                                                                                                                                                |
| `secret.key` | The key that encrypts the stored secrets (S3 keys, client secrets, and the keys behind the codes of two-step sign-in). Keep it with `orrby.db`.                                                                                                                                                                                                                                    |
| `files/`     | The files themselves. `files/objects/00/00000000-0000-0000-0000-000000000000` is not a file of yours: it is the marker of Orrby's daily cleanup, written again when Orrby starts, so its checksum changes after a restore.                                                                                                      |
| `previews/`  | The thumbnails and previews of the files in existing folders.                                                                                                                                                                                                                                                                   |
| `uploads/`   | Uploads in progress.                                                                                                                                                                                                                                                                                                            |
| `run/`       | The socket the `orrby` command talks to while Orrby runs. Nothing to keep: it is in the archive as an empty folder, and Orrby makes the socket again at start.                                                                                                                                                                 |
| `backups/`   | Copies of the database that Orrby takes before it migrates it (see [Upgrade and roll back](upgrade.md)), before it adds or erases a component (see [Copies taken before a component change](#copies-taken-before-a-component-change)), and before an administrator resets the vault (**Administration** > **Storage**, or `orrby secrets reset`). **This is not a backup**: it sits in the same volume as the data, and holds no file. |

## Back up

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

## Restore

This replaces everything in the volume with the archive. If the volume still holds data you may want, make a backup of it first. With S3 storage the archive holds the database but not the files: the files added to the bucket after the backup are named by no row of the restored database. Orrby then stops its daily cleanup of those objects instead of deleting them (log line `orphan sweep held`): see the end of "Roll back" in [Upgrade and roll back](upgrade.md#roll-back) to let it run again once you are sure.

The archive also brings back the two-step sign-in of the day it was made: recovery codes that were replaced since then become valid again, and two-step sign-in that was turned off since then is on again. After a restore, ask everyone who uses two-step sign-in to make new recovery codes (**My account** > **Make new recovery codes**, see [Accounts](accounts.md#after-restoring-an-older-backup)), and check that nobody who turned it off on purpose has it back.

On a new server, first get the folder of the Compose file back: fetch `docker-compose.yml` as in [Installation](installation.md#docker-compose), copy your own `docker-compose.override.yml` and `.env` next to it (the archive holds `/data` only), put the existing folders back as said at the end of [Back up](#back-up), and create the container and its volume without starting them:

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

To get erased data back, put the copy taken just before the erase in place of `orrby.db` as in step 2 of "Roll back" in [Upgrade and roll back](upgrade.md#roll-back), with `COPY=orrby-before-addons-...` instead. Everything written after the copy (files added, accounts changed) is lost with it: take a backup first ([Back up](#back-up)).

## Version history

Last checked: 2026-11-19, against `internal/history` and `internal/addonhost/history.go` and their tests, not yet on a release image.

With the Version history component added, an old version of a file is not a copy: it is the object the file had in the storage (`files/objects/`, or the S3 bucket), and only `orrby.db` says which file and which date it belongs to. **Back up the database and the storage together**, in the same backup (the archive of [Back up](#back-up) does): a database without its objects lists versions whose content is gone (410 `version_gone` when one is opened, and the log line `old version missing`), and objects without their database are named by nothing.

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
