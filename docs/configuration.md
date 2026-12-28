# Configuration

Last checked: 2026-12-28 for `TZ` and the server's time zone ([TZ](#tz)), on the image of 1.15.0 built from `244c4717` (Docker, new databases, the host at Europe/Paris), with `curl` and a small script on the API of an administrator: a new installation with `deploy/docker-compose.yml` (its `/etc/localtime` line), the change to `America/New_York`, `Pacific/Pago_Pago` and back to **Like the machine** without a restart, the preview `?zone=`, the refusal of `Etc/GMT+12`, the audit log, the name of a zip, a restart with another `TZ` (the `WARN`), a host without `/etc/localtime` (short and long syntax of the volume), and `TZ` set to a name and to a path without any mount. Not run: the screens of **About** and **Backup** in a browser, a change of the clock's offset (summer time) on a running server, and the line of `orrby storage status` after a switch of storage (it printed `Storage move: no storage move`; the day is read from the tests, not from a move on S3). 2026-12-05 for `ORRBY_BACKUP_DIR` (a binary of `main` at 413e6c87: the default folder was `server-backups` under the data folder; the refusal of a relative `ORRBY_BACKUP_DIR` is read from `internal/config`, not run). The rest, last checked 2026-11-29, every `ORRBY_*` variable that `internal/config` and `cmd/orrby-tools` read, against `main` (9ce2cfe): the table has a row for each of them, with its default, and no row for a variable that no code reads. The error messages below are the ones the image built from `main` printed for each wrong value (`ORRBY_PORT`, `ORRBY_HEAVY_JOBS`, `ORRBY_HASH_MAX_MBPS`, `ORRBY_TRUSTED_PROXIES`, `ORRBY_BASE_URL`, `ORRBY_TOOLS_LISTEN`, `ORRBY_FFMPEG`, `ORRBY_DATA_DIR`, and `ORRBY_TOOLS_LISTEN` with `ORRBY_FFMPEG`). Run again on that image: a start with `ORRBY_BASE_URL` set and the refusal of another origin (`403 Cross-origin request refused.`), the Tools container with `ORRBY_TOOLS_LISTEN`. Not run again: the rules of the Tools container and of `ORRBY_FFMPEG` (checked on 2026-11-17, with the tests of `internal/tools`), and the behavior of `ORRBY_HASH_MAX_MBPS` (checked in 0.2 against its tests).

Last checked: 2026-12-11 for `ORRBY_BASE_URL` and [Orrby's address](#orrbys-address) (the pull request #106, in Docker); the other sections were not run again.

Orrby is configured with environment variables, read once at startup: change one, then restart Orrby. A variable that is not set takes its default. A wrong value stops Orrby at startup, with the reason in the log, and nothing is changed. Everything else (storage, users, rights, the audience of the installation) is chosen in the web interface and kept in the database.

Where to set them: with Docker Compose, in a `docker-compose.override.yml` ([Installation](installation.md#set-options)); with systemd, as `Environment=` lines of the unit ([Installation](installation.md#binary-and-systemd)).

| Variable                | Default                       | What it does                                                                                                                                                                                                                                                                                                                                                                                   |
| ----------------------- | ----------------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `ORRBY_PORT`            | `8080`                        | The TCP port Orrby listens on, on all addresses. A whole number from 1 to 65535.                                                                                                                                                                                                                                                                                                               |
| `ORRBY_DATA_DIR`        | `/data`                       | The data folder. Orrby creates it when it is missing and checks that it can write in it. It holds the database (`orrby.db`), the key for the stored secrets (`secret.key`), the files of the managed space on local disk (`files/`), uploads in progress (`uploads/`), the socket of the `orrby` command (`run/`) and the database copies taken before a migration (`backups/`, made when a migration has to run). A relative path is made absolute from where Orrby starts. |
| `ORRBY_MOUNTS_DIR`      | `/mnt`                        | The folder under which Orrby offers existing folders to show as they are: a folder is offered when it is directly inside this one. Orrby never shows a folder outside it, nor the data folder.                                                                                                                                                                                                 |
| `ORRBY_BACKUP_DIR`      | `<ORRBY_DATA_DIR>/server-backups` | The folder where the automatic server backups are written (an absolute path). Orrby creates it, readable by its owner only. See below. |
| `TZ`                    | unset (the machine's zone)    | Not an `ORRBY_*` variable: the time zone of the machine, which the server follows until an administrator picks another in Orrby. See below. |
| `ORRBY_BASE_URL`        | not set                       | The public address of Orrby, for example `https://files.example.com`. Scheme and host (and a port if it is not the usual one), no path. Needed behind a reverse proxy with https: see below. It wins over the address saved in Administration > Security ([Orrby's address](#orrbys-address)).                                                                                                                                                                                                   |
| `ORRBY_TRUSTED_PROXIES` | not set (no proxy is trusted) | The reverse proxies whose `X-Forwarded-For` header is believed: IP addresses or CIDR ranges, separated by commas.                                                                                                                                                                                                                                                                              |
| `ORRBY_TOOLS_LISTEN`    | not set                       | Where Orrby serves files to the Tools container (ffmpeg, for video previews): the name or address of Orrby on the internal network of the Compose file, and a port. Set by `deploy/docker-compose.yml` to `orrby-internal:8090`. See below.                                                                                                                                                       |
| `ORRBY_TOOLS_URL`       | `http://orrby-tools:8081`     | The Tools container, with `ORRBY_TOOLS_LISTEN`.                                                                                                                                                                                                                                                                                                                                                |
| `ORRBY_TOOLS_SECRET_FILE` | `/tools-secret/secret`      | With `ORRBY_TOOLS_LISTEN`: where Orrby writes, at each start, the secret the Tools container asks of every job (an absolute path, in a volume both containers mount). See below.                                                                                                                                                                                                                 |
| `ORRBY_FFMPEG`          | not set                       | Without Docker: the absolute path of the ffmpeg of this machine (`/usr/bin/ffmpeg`), which Orrby then runs itself, with limits. Not together with `ORRBY_TOOLS_LISTEN`. See below.                                                                                                                                                                                                              |
| `ORRBY_FFPROBE`         | next to `ORRBY_FFMPEG`        | With `ORRBY_FFMPEG`: the absolute path of ffprobe, when it is not in the same folder as ffmpeg.                                                                                                                                                                                                                                                                                                |
| `ORRBY_HEAVY_JOBS`      | `1`                           | How many heavy jobs run at once: making previews today, and later content hashes and video posters. A whole number from 1 to 64. Raise it on a machine with spare cores and memory.                                                                                                                                                                                                            |
| `ORRBY_HASH_MAX_MBPS`   | `50`                          | The most the background content hashes read, in megabytes a second. A whole number from 0 (no limit) to 100000.                                                                                                                                                                                                                                                                                |

The Docker image sets `ORRBY_PORT=8080` itself and runs as user id 1000 with `/data` as its working folder. The Compose file publishes port 8080 and mounts the volume `orrby_data` on `/data`. With Docker, to be reached on another port, change the published port (`"9000:8080"`) and leave `ORRBY_PORT` alone.

## ORRBY_PORT

```
ORRBY_PORT=9000
```

A value that is not a number from 1 to 65535 stops Orrby: `ORRBY_PORT must be a port number between 1 and 65535, got "abc"`.

## ORRBY_DATA_DIR

```
ORRBY_DATA_DIR=/var/lib/orrby
```

The folder must belong to the user that runs Orrby and should not be readable by the other users of the machine (mode `0750`): it holds every user's files and `secret.key`, and the setup checkup warns when other users can list it. With Docker, the volume is created with the right owner and mode; with a bind mount (`./data:/data`), make the folder yourself and give it to user id 1000: `sudo install -d -o 1000 -g 1000 -m 0750 data`. Back it up as a whole, from Orrby or with Orrby stopped: [Back up and restore](backup-restore.md).

Orrby stops if the folder cannot be created, is not a folder, or is not writable: `ORRBY_DATA_DIR /data: not writable: ...`.

## ORRBY_BACKUP_DIR

```
ORRBY_BACKUP_DIR=/backups
```

The folder of the automatic server backups ([Scheduled backups](backup-restore.md#scheduled-backups)) and the one the setup wizard lists to restore from. It must be an absolute path: `ORRBY_BACKUP_DIR must be an absolute path (/backups), got "backups"` stops Orrby. Without it, the folder is `server-backups` inside the data folder, which is on the same disk as the data: a backup there is lost with the disk, and **Administration** > **Backup** says so. Mount another disk at this path: [Put the folder on another disk](backup-restore.md#the-folder). Orrby creates the folder, readable by its owner only, at each start (an `orrby backup --out` into it works before any automatic backup); if it cannot, the log says so and Orrby starts anyway. Every regular `.orrby` file of the folder is listed and offered to the setup wizard, whatever its name; only the names `orrby-backup-<date>T<time>Z.orrby` count for the rotation of **Backups kept**.

## TZ

```
TZ=Europe/Paris
```

The server's time zone says at what time the logs are written, the automatic backup runs, and a few dates the server writes (below). Orrby takes it, in this order, from:

1. the zone an administrator chose in **Administration** > **About**, section **Server time** (see [Choose the zone in Orrby](#choose-the-zone-in-orrby));
2. else `TZ`, a name of the IANA list (`Europe/Paris`);
3. else `/etc/localtime`;
4. else UTC.

Steps 2 to 4 are the machine's zone: it is what the setting **Like the machine** follows, and the page shows it. With `TZ` the name is known (`Asia/Kolkata`); with the `/etc/localtime` of Docker, which is a copy of the host's file without its name, Orrby shows the abbreviation and the offset (`CET (UTC+01:00)`) and, in the answer of the settings, the zones it could be (`Europe/Monaco`, `Europe/Paris`). An unknown name in `TZ` gives UTC, without a `WARN`. So does a path (`TZ=/usr/share/zoneinfo/Europe/Paris`): write the name only. The image holds no zone files and needs none: `TZ=Asia/Kolkata` alone works.

**With Docker**, the image has no `/etc/localtime` and no `TZ`, so the machine's zone is UTC. `deploy/docker-compose.yml` (and `docker-compose.s3.yml`) mounts the host's file in the container, read-only, for `orrby` and `orrby-tools`:

```yaml
    volumes:
      - /etc/localtime:/etc/localtime:ro
```

Orrby then follows the host's zone. The binary without Docker follows the system's zone as it is.

**If your host has no `/etc/localtime`** (a NAS that keeps its zone elsewhere, a minimal host), check before the first `docker compose up -d` (`ls -l /etc/localtime`): the line of the file does not fail, it does worse. With this short syntax Docker creates what is missing, **an empty directory owned by root at that path on the host**, and Orrby starts without any error or `WARN`, reads a directory instead of a zone, and falls back to UTC (`server time zone`, `"label":"UTC","source":"none"`). With the long syntax (`type: bind`) Docker refuses to start the container (`invalid mount config for type "bind": bind source path does not exist`), and Compose leaves the volumes it had created. What to do: take the line out (for `orrby` and `orrby-tools`) and either choose the zone in Orrby, or set `TZ=Europe/Paris` in the `environment:` of `docker-compose.override.yml`. If Docker already created the directory, remove it (`sudo rmdir /etc/localtime`, which refuses a directory that is not empty) before putting the file back.

**A new installation** follows the machine: its setting is **Like the machine**.

**A server installed before 1.15.0** keeps the time it had. At its first start in 1.15.0, Orrby notes the zone it ran in then, once: the one `TZ` named, else UTC when the machine's zone was UTC all year (the Docker image without the line above), else it follows the machine (a binary on a system with its own zone). So a Docker server stays in UTC even after you add the `/etc/localtime` line to the Compose file, until an administrator chooses something else in Orrby: the times of its logs and of its backup do not move by themselves. When the zone of the server is not the one of the browser of an administrator, **About** and **Backup** say it ("The server is on UTC time, your browser on Paris time.") and offer the browser's zone; the button only makes the choice, which needs **Save** like any other. The notice goes away for good as soon as an administrator has chosen a zone in Orrby, **or kept the current one** (the second button, **Keep the current time**, which also needs **Save**): until then it stays, on an updated server that noted UTC as on a new installation whose machine is at UTC.

### Choose the zone in Orrby

**Administration** > **About**, **Server time**: pick **Like the machine**, or a zone of the list, and **Save**. The **Backup** page shows `Server time (<zone>).` with a **Change** link to this section. No restart. A backup set at 02:00 stays at 02:00 in the new zone, which moves the real moment it starts: the confirmation window says when the next backup will be, and the audit log keeps the old and the new value. A backup that was already announced is not lost: if its moment comes before the next 02:00 of the new zone, it runs at that moment (changing from `Asia/Kolkata`, announced at 20:30 UTC, to `Europe/Paris` after Paris's 02:00 shows 20:30 UTC again, then the following ones at 02:00 Paris), at worst two backups less than a day apart.

What follows the server's zone:

- the time of the logs, written with its offset (`2026-12-28T02:00:00+01:00`); the lines written before the zone is read at start are in the machine's zone;
- the time of the automatic backup;
- the date in the name of a zip that has no folder name to take (`Orrby-2026-12-27.zip` for two files chosen together, when it was already the 28th in UTC). A zip of a single folder is named after the folder (`Dossier.zip`), without a date;
- the date of the recovery file of the files key;
- the day of the switch that `orrby storage status` shows.

What does not: the Calendar, the Reminders and CalDAV keep the zone of the browser, or the one of the event ([CalDAV](caldav.md#time-zones)). The names of the backup files stay in UTC (`orrby-backup-<date>T<time>Z.orrby`).

**Changes of time.** A time set for the automatic backup that does not exist one day (02:30 when the clock jumps from 02:00 to 03:00) runs just after the jump, shifted by its length (03:30). A time that happens twice runs once, the first time.

**If the machine's zone changes** while the setting is **Like the machine** (a new host, a new `TZ`), the times move with it. Orrby reads the machine's zone once, at start: a change on the host counts at the next start of Orrby (with Docker, of the container). Orrby then says it, in the log (`WARN`, `server time zone: the machine's zone changed since the last start`) and in the audit log. A zone name saved in the setting that a later version no longer accepts is read as **Like the machine**, with a `WARN`; the server starts all the same.

## ORRBY_MOUNTS_DIR

```
ORRBY_MOUNTS_DIR=/srv/shares
```

Used by "existing folders" storage, chosen in the setup wizard or in Administration, Storage. With Docker, bind-mount the folders under this one: see [Installation](installation.md#existing-folders-on-the-server).

## ORRBY_BASE_URL

```
ORRBY_BASE_URL=https://files.example.com
```

- With `https`, session cookies are marked `Secure`: Orrby must then be opened through that https address. Orrby says so at startup (`ORRBY_BASE_URL is https: session cookies are Secure, so Orrby must be opened over https`). Over https, Orrby's cookies are named with the `__Host-` prefix (`__Host-orrby_session`, `__Host-orrby_sso`, `__Host-orrby_device_<user id>`): a browser then refuses a cookie of that name set by another site of the same domain.
- It is the only address Orrby accepts as the origin of a write (a login, an upload). Without it, and without an address saved in **Administration** > **Security** ([Orrby's address](#orrbys-address)), Orrby accepts the address the browser used, whatever the name.

**Set it even on a home network.** Without `ORRBY_BASE_URL`, Orrby answers to any host name. A web page you open elsewhere can then pass for Orrby: its name is first resolved to the attacker's server, then to Orrby's local address (DNS rebinding), and the page, now "the same site", can try passwords on Orrby's login from your computer and read the answers. It sends none of your cookies, so it does not get your session, but it gets around the fact that Orrby is reachable from your network only. With `ORRBY_BASE_URL` set (`http://192.0.2.10:8080` is fine on a home network), Orrby refuses a write whose origin is any other name.

**Then open Orrby through that address only.** With `ORRBY_BASE_URL` set, Orrby reached by any other name (`nas.local`, another IP address of the machine, a VPN name) answers `403 Cross-origin request refused` to the login and to every change (an upload, a new folder). Pick the one address everyone uses, and use it on every device.
- The setup log line gets a `setup_url` that fills the setup code in. A setup code is good for one hour after its last use: the line printed with a new code has a new `setup_url` too ([The setup code](installation.md#the-setup-code)).
- The setup checkup uses it to look at the certificate (valid, not about to expire, matching the name).

The usual port is left out (`https://files.example.com:443` is kept as `https://files.example.com`), as browsers do. Anything but a bare `http` or `https` address is refused: `ORRBY_BASE_URL must look like https://files.example.com, got "files.example.com"`.

## Orrby's address

Last checked: 2026-12-11, on the image built from the pull request that adds it (#106, 02706e83, schema 40), in Docker. Tried: the command `orrby admin reset-address` (every message below, with and without `ORRBY_BASE_URL`), the field and its confirmation window in **Administration** > **Security**, the band shown from another address, and the addresses of **My account** > Calendar sync and Network drive. Not tried: a real single sign-on provider after a change of address (only the tests, with a stand-in provider), and a real public https certificate.

Without `ORRBY_BASE_URL`, the address can be saved in **Administration** > **Security**, in the box **Orrby's address**: the address people open Orrby at, without a path (`https://files.example.com`). It does what the variable does (see [ORRBY_BASE_URL](#orrby_base_url)): Orrby accepts only that address for sign-ins and changes, cookies are `Secure` for an https address, share links, the Calendar and Network drive addresses and the return address of single sign-on start with it.

- **The variable wins.** While `ORRBY_BASE_URL` is set, the box is read-only and says `Set by ORRBY_BASE_URL on the server: it wins. To change it here, remove the variable from the Compose file and restart Orrby.` An address saved before stays kept and takes effect again if you remove the variable (the log says `ORRBY_BASE_URL is set and wins over the address saved in Administration > Security`).
- **Saving.** The box is saved with **Save**, like the other settings. A window asks first: `Orrby will only accept <address> for sign-ins and changes.`, with the command that clears the address and **Copy the command** buttons. It adds a warning when it applies:
  - the page is not open at that address (`This page is not open at that address: it will no longer be able to save anything. Reopen Orrby at <address> after saving.`; the button becomes **Save anyway**). This is the normal case behind a proxy that rewrites the address: you save the public address from the local one;
  - the address is `https` and you are on `http` (`You are on http: cookies will become secure, and everyone on http will be signed out. Only save if <address> really answers over https.`);
  - you leave an `https` address (`Everyone may be signed out once.`), or you go to one (`People who are signed in may have to sign in again once.`);
  - single sign-on is added (`The return address of single sign-on becomes <address>/api/v1/auth/sso/callback: change it at your provider too.`).
  An administrator who signed in a while ago is asked for the password first ([Confirm it is you](accounts.md#confirm-it-is-you)).
- **At once.** The new address applies from the answer of the save, without a restart. Orrby saves it in its normalized form: the usual port and a trailing slash are removed (`https://files.example.com:443` is saved as `https://files.example.com`), as for the variable. An address Orrby refuses (not `http` or `https`, no host, a path, a query) is shown under the box.
- **From another address.** A page opened at an address other than the saved one shows the band `Orrby is set to <address>: from this page, your changes will be refused.` with a link to the right address. Tried: the page of the direct port of the container showed it after the address of a proxy was saved; the proxy's own page kept working.
- **What does not follow.** A share link already sent keeps the address it was sent with: copy it again from Orrby. The return address of single sign-on changes at your provider by hand. The header `Strict-Transport-Security` (`max-age=31536000`) that Orrby sends over an https address stays in the browsers that got it for a year, whatever you save afterwards: do not save an `https` address that does not answer over https.
- **No new data.** The address is one row of the settings: no migration (the schema stays 40), and an Orrby put back to 1.7.0 ignores it. A restored backup keeps it, unless the restore wizard is told to use the address of its own page ([The address after a restore](backup-restore.md#the-address-after-a-restore)).

### If the address is wrong

A saved address that does not lead to Orrby leaves nobody able to change anything. Clear it on the server (it never touches `ORRBY_BASE_URL`):

```sh
orrby admin reset-address
```

With Docker, the container is named `orrby` in the Compose file of this repository; in general it is `docker exec <container> orrby admin reset-address`:

```sh
docker exec orrby orrby admin reset-address
```

Without Docker, as for the other commands, run it as the account Orrby runs as, with the same `ORRBY_DATA_DIR`. It runs on the server only, through the local socket, with Orrby running, and takes no argument. What it printed (the messages come out in English in the image):

```
Orrby's saved address (https://files.example.com) is cleared: Orrby accepts any address again.
```

with exit code 0, and the sign-in and the changes work again at once, without a restart. When no address was saved, it prints `No address was saved.` and exits with 0 as well. While `ORRBY_BASE_URL` is set, it adds a line, because the variable still wins:

```
No address was saved.
ORRBY_BASE_URL (https://files.example.com) is still set and wins: remove it from the Compose file and restart Orrby.
```

An argument after the command prints `Write: orrby admin reset-address, with nothing after it.` and `Run orrby --help for the commands.`, with exit code 2. Exit code 1 (the server failed, nothing changed) and 3 (Orrby is not running) are read from the code, not tried. The Journal records the change (`setting.update` on `base_url`, by the command).

## ORRBY_TRUSTED_PROXIES

```
ORRBY_TRUSTED_PROXIES=172.16.0.0/12
ORRBY_TRUSTED_PROXIES=10.0.0.5,192.168.1.0/24
```

When Orrby is behind a reverse proxy, the address of the visitor is in the `X-Forwarded-For` header the proxy adds. Orrby believes that header only when the request comes from one of these addresses; otherwise it uses the address that connected, which is the proxy's. The visitor's address matters for the limits on failed logins and on the setup code: with a wrong list, all your users share the limits of the proxy. A value that is not an IP address or a CIDR range stops Orrby: `ORRBY_TRUSTED_PROXIES: "nope" is not an IP address`.

How to find the right value: [Installation, behind a reverse proxy](installation.md#behind-a-reverse-proxy).

## ORRBY_HEAVY_JOBS

```
ORRBY_HEAVY_JOBS=2
```

The jobs that read a whole file and use a lot of processor and memory wait for a free slot: the previews (file types and thumbnails) in 0.2, then the content hashes and the video posters of the components that add them. With the default `1`, one runs at a time and Orrby stays light on a small machine; requests from the web interface never wait for these slots. A value that is not a whole number from 1 to 64 stops Orrby: `ORRBY_HEAVY_JOBS must be a whole number between 1 and 64, got "0"`.

Version 0.1 made up to two previews at once on a machine with more than two cores; `ORRBY_HEAVY_JOBS=2` gives that back.

Since 1.10.0 the [change of storage](files.md#change-storage) uses the same slots. It takes one **for each batch** of objects (256 objects or 1 GiB, whichever comes first) and gives it back between two batches, so the previews go on during a long copy. A file of more than 1 GiB is a batch of its own: with the default `1`, no preview is made while it is copied. On a server with big files, set `ORRBY_HEAVY_JOBS=2` before a change of storage. The few seconds of the switch itself take a slot too, and keep it until the writes start again.

## Storage

Where the files are kept (the local disk, or an S3 bucket) is chosen at the setup and **can be changed afterwards**, in Administration > Storage ([Change storage](files.md#change-storage)). It is not an environment variable: it is kept in the database, in the settings below, which you do not edit by hand.

- `storage_backend`: `local` or `s3`.
- `storage.s3.endpoint`, `storage.s3.region`, `storage.s3.bucket`, `storage.s3.prefix` and `storage.s3.path_style`: the S3 bucket in use.
- `storage.old.kind` and `storage.old.s3.*` (the same five): the storage kept after a change, until you erase it or forget it.

The S3 access keys are not settings: they are kept encrypted in the vault, as the secrets `s3.default.*` (the storage in use), `s3.target.*` (the new storage, from the start of a change until its switch) and `s3.old.*` (the old S3 storage, while it is kept). Only these names are public; no screen, log or answer of Orrby gives the keys. A new S3 storage needs a **folder** in the bucket (the prefix, for example `orrby/`): Orrby lists the folder to check that it is empty and to clean it, which it cannot do for a whole bucket.

While a change of storage runs, the S3 keys cannot be changed and the vault cannot be reset (`409`, `storage_move_running`). The vault cannot be reset either while an old S3 storage is kept: the vault holds its keys.

## 3D files

Last checked: 2026-12-16, read from the code (the 3D preview, #57; the colours of an OBJ, #56) and its tests.

Orrby shows 3D models without an extra component or a second container.

- **Formats**: STL (text and binary), OBJ, 3MF and glTF 2.0 (`.glb`, and `.gltf`). It goes by the extension (`.stl`, `.obj`, `.3mf`, `.gltf`) or, for a GLB, by the content.
- **Thumbnails**: Orrby draws each model itself, in the background, like the thumbnail of a picture, in managed and mounted spaces: one isometric view, the model in the colour of the interface on a light grey ground. A file it cannot read shows an icon, and the server goes on. A model that waits for its turn follows `ORRBY_HEAVY_JOBS`; one that takes more than 30 seconds fails.
- **The viewer**: open the file as you open a PDF. The model is drawn in your browser (WebGL); nothing is sent elsewhere. It shows the size of the model in the units of the file and its number of triangles. With the mouse: left button to turn, right button or Shift and left button to move, wheel to zoom. On a touch screen: one finger to turn, a pinch to zoom, two fingers to move. With the keyboard, when the 3D area has the focus: the arrows turn by 15 degrees, Shift and the arrows move, `+` and `-` zoom, `0` brings the view back. **Reset view**, **Zoom in** and **Zoom out** do the same with the pointer. The viewer's code is loaded only when you open a 3D file.
- **Colours**: STL and 3MF show in one colour, with no material: the colours of a 3MF are not read. A glTF keeps its materials and textures. An OBJ shows the diffuse colour (`Kd`) of each of its materials, read in the viewer from the `.mtl` file its `mtllib` line names; nothing else of the `.mtl` is used (no texture, no `Ka`, no `Ks`). The `.mtl` must be in the **same folder** as the OBJ (a name with a `/`, a `\` or `..` is not followed), at most 1 MiB, and it is read with the rights of the person who looks, like the files next to a glTF, so a link to the OBJ alone shows it without colour. A `.mtl` that is missing, too big or badly formed, a material it does not define, and an OBJ that changes material more than 512 times leave the neutral colour, with no message. The thumbnails stay in the neutral colour.
- **Limits**: the server draws a thumbnail for up to 2,000,000 triangles (1,000,000 on a machine with 2 GiB of memory or less). A 3MF that unpacks to more than 1 GiB, a glTF that needs Draco, meshopt or quantization, or a damaged file gets no thumbnail. The viewer opens a file of up to 200 MiB and 3,000,000 triangles on a computer, and 64 MiB and 1,000,000 on a touch device or a device with 4 GB of memory or less. Beyond that, it offers the download and loads nothing.
- **A `.gltf` with files next to it** (a `.bin`, textures): the viewer reads them in the same folder, or in a sub-folder below it (four levels at most), with the rights of the person who looks: a folder you may not see gives the same answer as a missing file, and the model shows without it with `Some files this model uses were not found or are not shared: it is shown without them.` A `.gltf` that sends to an outside file gets no thumbnail; one that holds its data inside (`data:`) does, and so does a `.glb`, which is one file.
- **Shared links**: a link to a 3D file opens in the same viewer. For a `.gltf`, the neighbours are read only if the link covers them, that is a link to the **folder**: a link to the `.gltf` alone shows the model without them, with the message above. An OBJ reads only its `.mtl` through the same route: one file of its own folder whose name ends in `.mtl` (in any case), 1 MiB at most; any other file or sub-folder answers as a missing file. Reading a neighbour does not count as an opening or a download of the link, and the password, the expiry and the limits of the link apply to it as to the file.
- **After an update** from 1.4.0, 3D files already stored are read once to get their thumbnail ([Upgrade and roll back](upgrade.md#from-140-to-150)).

## ORRBY_HASH_MAX_MBPS

```
ORRBY_HASH_MAX_MBPS=20
```

Orrby keeps the SHA-256 of files to find duplicates (the Storage page). A file uploaded to Orrby's own storage is hashed while it arrives, and costs no extra read. The files of a mounted folder, and the files uploaded before 0.2, are hashed in the background, one at a time in a heavy-job slot (`ORRBY_HEAVY_JOBS`), and only when another file of the same space has exactly the same size (two files of different sizes are never duplicates). This variable caps how fast that background work reads, in megabytes (1,000,000 bytes) a second, so that it does not take the whole disk or, with S3 storage, the whole network link. `0` removes the limit. A file of a mounted folder changed less than 3 seconds before is read 2 minutes later (some file systems, FAT and exFAT among them, keep their times to 2 seconds, and a change in that tick would not show), and a file that changes while it is read waits 1, then 5, then 15 minutes before it is read again; after that it keeps no hash until it changes again. A value that is not a whole number from 0 to 100000 stops Orrby: `ORRBY_HASH_MAX_MBPS must be a whole number between 0 (no limit) and 100000, got "-1"`.

## ORRBY_TOOLS_LISTEN and ORRBY_TOOLS_URL

```sh
ORRBY_TOOLS_LISTEN=orrby-internal:8090
ORRBY_TOOLS_URL=http://orrby-tools:8081
```

Video previews need ffmpeg, which runs in the Tools container ([Installation](installation.md#the-tools-container-video-previews)). That container has no `/data`: Orrby hands it one file at a time, by an address of a second listener, `ORRBY_TOOLS_LISTEN`. `deploy/docker-compose.yml` sets it; you do not need to change it.

- The listener answers only `/internal/tools/blob/<token>`, with `GET` and `HEAD`, and 404 to everything else. The token is 256 random bits, for one file at one version: it stops working when the file changes, when the job ends, and two minutes after it was made at the latest. ffmpeg may use it for several requests of parts of the file (an MP4 often has its index at the end). Requests that went through a reverse proxy are refused. Tokens never appear in the logs.
- The host must name Orrby on the internal network only. In the Compose file, `orrby-internal` is an alias that exists only on the `tools` network, so Orrby listens on its address there and nowhere else; the port is not published. A host left empty or set to every interface (`:8090`, `0.0.0.0:8090`) stops Orrby at startup: `ORRBY_TOOLS_LISTEN must be the name or address of Orrby on the internal network and a port (orrby-internal:8090), not every interface, got ":8090"`.
- The main listener (`ORRBY_PORT`) answers 404 under `/internal/`, directly or through a reverse proxy.
- The main listener also closes, without an answer and without a log line, every connection made to the address the internal listener is bound to (Orrby's address on the `tools` network), so the Tools container, which is the only one there, cannot call the API. For the same reason, never put the subnet of the `tools` network in `ORRBY_TRUSTED_PROXIES`: a proxy range is trusted to say who the visitor is. The address `127.0.0.1` is the exception (the health check of the image uses it).
- The Tools container reads only the address in its own `ORRBY_TOOLS_ALLOW`, which must be the same `host:port` (`orrby-internal:8090` in the Compose file).
- At startup Orrby checks the whole path: it has the Tools container read a 1-second sample video through a token. The log says `tools: the Tools service is ready (the sample video was read through a job token)`, or, when the container is not started, `tools: the Tools service does not answer: video previews wait for it`. A listener that cannot start (a name that does not resolve) is logged and Orrby serves anyway, without video previews.

`ORRBY_TOOLS_URL` is where Orrby calls the Tools container (`http://orrby-tools:8081`, its service name in the Compose file).

The Tools container answers only Orrby. At each start Orrby writes a new random secret (256 bits) to `ORRBY_TOOLS_SECRET_FILE` (default `/tools-secret/secret`, in the `tools-secret` volume of the Compose file, mounted read-only in the Tools container at the same path) and sends it with every job; the Tools container reads the file at each request and answers 401 to a job without it, before running anything. When the container has no secret file, it answers `no_secret`; Orrby then logs `tools: the Tools service refuses Orrby's shared secret: video previews wait for it; both containers must mount the tools-secret volume (docs/upgrade.md)`, and video previews wait ([Upgrade](upgrade.md#tools-container-shared-secret-02)). The Tools container reads the path in its own `ORRBY_TOOLS_SECRET_FILE`, with the same default. Without `ORRBY_TOOLS_LISTEN` (the binary with systemd, with or without `ORRBY_FFMPEG`) Orrby writes no secret, ignores `ORRBY_TOOLS_SECRET_FILE` and needs no `/tools-secret` folder.

## ORRBY_FFMPEG and ORRBY_FFPROBE (without Docker)

```sh
ORRBY_FFMPEG=/usr/bin/ffmpeg
```

Without Docker (the binary with systemd), install ffmpeg from your distribution (`sudo apt install ffmpeg` on Debian or Ubuntu) and set `ORRBY_FFMPEG` to its absolute path; ffprobe is taken from the same folder unless `ORRBY_FFPROBE` says otherwise. Orrby then runs the Tools server inside itself, with the same rules as the container: ffmpeg reads the file only through a job token, on a listener of `127.0.0.1` with a port chosen at startup (the log line `tools: ffmpeg of this machine, run by Orrby` gives it), through a proxy that checks every request, redirects included, and only for video and audio formats. Each ffmpeg or ffprobe runs without a shell (its arguments are a list, not a command line), in its own process group, and:

- has no token in its arguments, which every account of the machine can read (`/proc/<pid>/cmdline`): it is given the URL with `job` in place of the token, and the proxy of its job adds the token;
- has only that proxy in its environment (`http_proxy`), with a secret of its job, which only Orrby's account can read (`/proc/<pid>/environ`). The proxy answers 407 to any request without that secret, so another account that finds its port on `127.0.0.1` reads nothing through it;
- is stopped after 30 seconds, two jobs at most at a time;
- may use 1 GiB of memory (its heap and private mappings, `RLIMIT_DATA`) and 60 seconds of processor time, may not write a file or a core dump, and runs at a lower priority (nice 10). These limits are set before it receives the first byte of the file.

It is less isolated than the container: ffmpeg runs under Orrby's account. Its limits stop it from writing files, not from reading `/data` (or anything else Orrby's account can read) or from opening connections: a crafted file that took control of ffmpeg could do both. Use the Tools container when you can: it has no `/data`, and only the `tools` network, which leads nowhere else (`internal: true`). Setting both `ORRBY_FFMPEG` and `ORRBY_TOOLS_LISTEN` stops Orrby at startup (`set ORRBY_TOOLS_LISTEN (the Tools container) or ORRBY_FFMPEG (ffmpeg on this machine), not both`); so does a relative path (`ORRBY_FFMPEG must be the absolute path of ffmpeg (/usr/bin/ffmpeg), got "ffmpeg"`).

## Variables of the Tools container

The Tools container (`orrby-tools`) reads its own variables; the Compose file sets the one that matters and you do not need to change the others. Orrby itself never reads these.

| Variable | Default | What it does |
| --- | --- | --- |
| `ORRBY_TOOLS_ALLOW` | none | The only `host:port` ffmpeg may read from, comma separated: Orrby's internal listener, `orrby-internal:8090` in the Compose file. Must be the same as Orrby's `ORRBY_TOOLS_LISTEN`. |
| `ORRBY_TOOLS_LISTEN` | `:8081` | The address the Tools server listens on, inside its container (not the variable of the same name that Orrby reads). |
| `ORRBY_TOOLS_SECRET_FILE` | `/tools-secret/secret` | Where it reads Orrby's shared secret, at each request (the `tools-secret` volume, read-only). |
| `ORRBY_TOOLS_TIMEOUT_SECONDS` | `30` | How long one job may run before it is stopped. A whole number. |
| `ORRBY_TOOLS_FFMPEG`, `ORRBY_TOOLS_FFPROBE` | `/usr/bin/ffmpeg`, `/usr/bin/ffprobe` | The programs of the image. |
| `ORRBY_TOOLS_MAX_JOBS` | `1` | Ignored: the container runs one job at a time (a value other than `1` logs a warning). |

## Other variables in the repository

- `ORRBY_TEST_*` are read only by the tests (for example the S3 tests of the CI) and do nothing in a running Orrby.
- `ORRBY_S3_*`, `ORRBY_IMAGE_TAG`, `MINIO_*` belong to the Compose files in `deploy/`: Compose reads them from a `.env` file, and Orrby itself never sees the S3 keys through them (the setup wizard asks for them and keeps them encrypted in its database). `ORRBY_IMAGE_TAG` chooses the image version in `deploy/docker-compose.yml` (default `latest`).
