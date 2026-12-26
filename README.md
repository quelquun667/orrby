# Orrby

Lightweight self-hosted cloud: what most people use in Nextcloud, for a fraction of the resources.

https://github.com/user-attachments/assets/65468474-8a11-4220-a125-022d77e51f47

**v1.12.1**: an update still never breaks your data, your setup or the links you have sent ([Compatibility](docs/compatibility.md)); 1.12.1 fixes the version history after a reset of the vault, the test objects an S3 check left in a versioned bucket, `orrby backup check` in a log file, and the **Change storage** card with encrypted files. [What changed](CHANGELOG.md) · [Upgrade from 1.12.0](docs/upgrade.md#from-1120-to-1121)

## What it does

What Orrby does today:

- Upload anything, resumable (an upload cut halfway goes on from where it stopped), a whole folder at once, and preview images, PDFs, text and Markdown in the browser (Markdown is rendered with its tables and task lists, shows no raw HTML, and never loads an image from another site: such an image is a link), play the video and sound that the browser plays (MP4 with H.264, WebM, Ogg, MP3, M4A, FLAC, WAV; anything else is a download), see what a ZIP, TAR or TAR.GZ archive holds without extracting it (the first 10,000 entries), and turn 3D models around in the browser (STL, OBJ, 3MF and glTF/GLB, with a thumbnail in the grid and a viewer that works with the mouse, the keyboard and the fingers; see [3D files](docs/configuration.md#3d-files))
- Download one file, or a selection of files and folders (or one folder) as a single zip made while it is sent, with only what you may open in it
- Store files on local disk or S3, and show existing folders (movies, music, NAS) as they are
- Copy, cut and paste files and folders with Ctrl+C, Ctrl+X and Ctrl+V or a right click (a long press on a phone), also from the computer (files and screenshots): a copy is made on the server, a large one runs in Activity and can be cancelled ([Files: copy, cut and paste](docs/files.md))
- Share a file or a folder with a link that works without an account (an end date, an optional password and an optional limit of downloads), and receive files with a drop link: anyone who has it sends files into one of your folders, without seeing what it holds. The Shared page lists your links, what was downloaded or received, and stops a link at once; an administrator chooses who may create links ([Share links and drop links](docs/links.md))
- For a team ([Teams](docs/teams.md)):
  - groups of people, and team spaces: a space for each department (HR, accounting...), with who can open it and at what level
  - permissions per folder, for people and groups: no access, drop only, read, edit or full control; a folder you cannot open stays hidden
  - quotas: a default for the server, one per group, one per person, and one per team space, with a warning before it is full
  - file type rules: refuse kinds of files on the whole server or in one team space
  - password rules: how long a password must be and which kinds of characters it needs
  - a journal of who did what (sign-ins, rights, settings, refused uploads), kept 180 days, with a CSV export
  - import the folder permissions of a Windows share, never above what Windows gives ([Import the rights of a Windows share](docs/windows-rights.md))
  - an overview for administrators: the disk, who takes the most room, the quotas near their limit, the refused uploads
  - sign in with Active Directory or LDAP: the people of the groups you choose, administrators from a group, accounts disabled when they leave ([Connect Active Directory or LDAP](docs/directory.md))
  - sync the people and groups of Microsoft Entra ID, without an Active Directory ([Connect Microsoft Entra ID](docs/entra.md), not tried on a real tenant)
  - sign in with single sign-on (OpenID Connect: Entra ID, Keycloak, Authentik…), closed until you choose an access group or email domains ([Sign in with single sign-on (SSO)](docs/sso.md))
- Back up the whole server in one encrypted file, with a passphrase (or, if you choose, without one), from **Administration** > **Backup** or with `orrby backup`, by hand or on a schedule you choose (off by default), and restore it on a new server from the setup wizard ([Back up and restore](docs/backup-restore.md))
- Export everything you own in one archive (your personal files, notes, calendar and reminders), protected by a passphrase if you want, and bring it back into this server or another; export and import the file of Notes, Calendar or Reminders ([Export and import your data](docs/export-import.md))
- Personal API tokens, for a script or for the drive: read only or read and write, with an end date, and never an administrator
- Several accounts, each with its own space, a trash, and two-step sign-in (a 6-digit code from an app on the phone, and 10 recovery codes; [Accounts and sign-in](docs/accounts.md))
- Favorites (a star on any file or folder you can read) and Recent (the files changed lately, in all the spaces you reach), each a page of its own, and a home page you arrange: move, hide or add blocks, kept with your account
- Search files and folders by name across every space you can open, case and accents ignored, from the Ctrl+K palette (Cmd+K on a Mac), which shows results as you type from 2 characters, one group each for folders, files and the added components, and runs commands (new folder, upload, go to Home, My files, Trash or Storage, switch theme, show the keyboard shortcuts); it works with the keyboard alone, and is a full-screen sheet on a phone. A folder's own filter stays in its search field, reached with `/`
- A Storage page, reached from the gauge: where the room goes by type and extension, a map of the biggest folders, the biggest files, the duplicates (same size and same SHA-256) and the old files; files can be sent to the trash from the page, and one copy of a duplicate always stays
- An interface that answers at once: a folder you have seen opens from a cache, star, rename, move and trash show on screen before the server answers, and a folder of 10,000 files scrolls without drawing every row
- Components, which an administrator adds only when needed, from Administration > Components or with the `orrby` command, and removes with their data kept or erased. For each component that people use, an administrator chooses who can use it: everyone (the default), or chosen groups and people; whoever is left out sees it nowhere, and keeps their data and their export ([Who can use a component](docs/addons.md#who-can-use-a-component)). Eight ship with 0.6:
  - Notes: Markdown notes private to their author, in notebooks, with tags and pins, sorted by date or title, found by their text, saved as you type, and linked to files and folders without the note naming them. A file or folder shows the notes and other items linked to it, from the explorer
  - Video previews: a poster for every video of managed and mounted spaces, shown in the grid, the details panel and the viewer; ffmpeg runs in a separate Tools container, with no access to your data
  - Version history: the earlier versions of every file, and any folder shown as it was on a past date, ready to be put back; kept 30 days by default, without counting in your quota. It records from the day it is added
  - Reminders: things to do with a date and a time if you want, and a repeat every day, week, month or year that keeps the same time when the clocks change; lists for today, what is planned and what is done, a count of the late ones in the menu, private to their author, and linked to files and folders like notes. It shows nothing outside the browser: no e-mail, no notification
  - Calendar: your own events by month, by week or as a list of what is coming, all day or on several days, repeating every few days, weeks, months or years, on several weekdays or on the second Tuesday or last Friday of the month, at the same time even when the clocks change (one repeat can be changed or deleted alone), linked to files and folders like notes, private to their author. It shows nothing outside the browser, unless you add Calendar sync (below)
  - Convert: a picture to JPG, PNG or WebP (smaller if you ask), a video to MP4, a sound to MP3, from the menu of a file or of a selection; the result is saved next to the original, which never changes, and counts in your quota. It runs in the Tools container, and the work shows in the Activity panel (progress, Cancel, Retry)
  - Devices: every browser signed in to your account is a device; send a file to another one at once, from the "Devices" button, "Send to..." in a file's menu, or the Devices block of the home page, and it is told, previews pictures, and saves the file in a folder, downloads it or declines it. A device that was closed gets its files when it comes back; a file nobody takes is deleted after 24 hours
  - Network drive (WebDAV): your spaces as a drive in Windows, macOS or Linux, with your username and an API token; the same rules as in the app (access, quotas, file types, trash) ([Mount Orrby as a drive](docs/webdav.md))
  - Calendar sync (CalDAV): your events and reminders on your phone and computer (iPhone, iPad, Mac, Android with DAVx⁵, Thunderbird, vdirsyncer), with your username and an API token, in both directions; what a device writes is kept as it wrote it, alarms and guests included ([Sync your calendar and reminders](docs/caldav.md))

Planned for later versions:

- More conversions: HEIC to JPG, merge or split PDFs

## Screenshots

Made with the current build and made-up family files. Click a picture to see it full size.

![Rotating the 3D view of the space on the home page: the box turning around, with a layer for each kind of file](docs/images/demo.gif)

<table>
<tr><td valign="top" width="50%"><a href="docs/images/home-light.png"><img src="docs/images/home-light.png" alt="The home page for the user &quot;alex&quot;: a legend and a 3D box of the space (videos, images, audio, documents, trash), the used and free storage, and a row of recent photos" width="400"></a><br><sub>The home page: how much space each kind of file takes, as a box you can turn, and your recent files.</sub></td><td valign="top" width="50%"><a href="docs/images/files-grid.png"><img src="docs/images/files-grid.png" alt="The explorer in grid view: photo thumbnails of a vacation folder, and a details panel with a large preview of the selected photo" width="400"></a><br><sub>The explorer in grid view, with thumbnails and a details panel.</sub></td></tr>
</table>

<details>
<summary><b>More screenshots</b> (11): customize, viewer, search, video previews, reminders, convert, shared links, storage, phone, setup</summary>
<br>

<table>
<tr><td valign="top" width="50%"><a href="docs/images/home-customize.png"><img src="docs/images/home-customize.png" alt="Customize on the home page: each block dashed with Move up, Move down and Hide on top, the hidden blocks listed under Available blocks, and the Save bar counting 3 changes" width="400"></a><br><sub>Customize puts the blocks of the home page in your order and hides the ones you do not use.</sub></td><td valign="top" width="50%"><a href="docs/images/viewer.png"><img src="docs/images/viewer.png" alt="A landscape photo open in the viewer, with download, edit, delete and info buttons, zoom controls, and arrows to the previous and next photos" width="400"></a><br><sub>Photos open in a full-screen viewer.</sub></td></tr>
<tr><td valign="top" width="50%"><a href="docs/images/palette.png"><img src="docs/images/palette.png" alt="The Ctrl+K palette over the file list, with the word &quot;birthday&quot; typed: one folder (Birthdays), three files (a video, a PDF and a text file) and two notes (Birthday party plan and Birthday cake ideas), each with its path or its first line" width="400"></a><br><sub>The Ctrl+K palette finds files, folders and notes as you type.</sub></td><td valign="top" width="50%"><a href="docs/images/video-previews.png"><img src="docs/images/video-previews.png" alt="The Videos folder in grid view: eleven videos with colorful posters, and the details panel of birthday-2026.mp4 open on the right with a large poster, its size, a duration of 0:07 and the Open, Download and Move to trash buttons" width="400"></a><br><sub>With the Video previews component: a poster from each video, and its duration.</sub></td></tr>
<tr><td valign="top" width="50%"><a href="docs/images/reminders-list.png"><img src="docs/images/reminders-list.png" alt="Reminders in French: the lists with their counts, the reminders grouped by day with an overdue one in red, and an open reminder with its date, its repeat and a linked file" width="400"></a><br><sub>Reminders, with a date and a repeat; the late ones in red.</sub></td><td valign="top" width="50%"><a href="docs/images/convert-activity.png"><img src="docs/images/convert-activity.png" alt="Convert in French: a list of six files with Vacances.webp selected and its details on the right, and the Activity panel showing a video being converted at 6 percent and a picture converted to Vacances.webp" width="400"></a><br><sub>With the Convert component: a picture or a video converted from its menu, with the progress in Activity.</sub></td></tr>
<tr><td valign="top" width="50%"><a href="docs/images/shared-links.png"><img src="docs/images/shared-links.png" alt="The Shared page in French for the user &quot;alex&quot;: six links, two drop links (Depots and Depots-expire, files received 0 and 0 of 2) and four share links (corbeille.bin, expire.bin, the folder Projet with 0 of 2 downloads, and rapport.bin with a password), each with its end date and buttons to see the received files, copy, edit and disable" width="400"></a><br><sub>The Shared page: your share links and drop links.</sub></td><td valign="top" width="50%"><a href="docs/images/storage-map.png"><img src="docs/images/storage-map.png" alt="The Storage page, Biggest folders: a map of the Photos folder with five rectangles (Holiday 2026 Portugal, Holiday 2025 Spain, Holiday 2024 Italy, Birthdays and Garden) sized by their weight in megabytes and percent, and the same five folders as a list below" width="400"></a><br><sub>Storage: the biggest folders as a map you can click into.</sub></td></tr>
<tr><td valign="top" width="50%"><a href="docs/images/storage-page.png"><img src="docs/images/storage-page.png" alt="The Storage page: three groups of duplicate files with a tick box on each copy and a &quot;Keep this one&quot; button, then the old files, with the filter 1 year, 2 years or 5 years" width="400"></a><br><sub>Storage: duplicates to clear, and files nobody changed for a year.</sub></td><td valign="top" width="50%"><a href="docs/images/home-phone-dark.png"><img src="docs/images/home-phone-dark.png" alt="The home page on a phone in dark mode: the used storage, the file categories and the 3D box of the space" width="200"></a><br><sub>On a phone, in dark mode.</sub></td></tr>
<tr><td valign="top" width="50%"><a href="docs/images/setup.png"><img src="docs/images/setup.png" alt="Step 2 of the setup wizard, Who is Orrby for: the choice between for me and my family, and for a team" width="400"></a><br><sub>The setup wizard.</sub></td></tr>
</table>

</details>

## Quick start

Last checked: 2026-11-18, on amd64, with images built from `main` at 1f5220d (setup done 7 seconds after `docker compose up -d`, not counting the image download). For 0.3, the setup, an upload, the update from 0.2.0 and the way back were checked on 2026-11-20 with Docker Compose on images built from `main` at 4f07d64 (image 29.8 MB on disk, a fresh start with no component 28 MiB in `docker stats`, see [Upgrade and roll back](docs/upgrade.md#from-020-to-030)). For 0.4, the update from 0.3.0, Calendar, a zip, a conversion with the Tools container and the way back were checked on 2026-11-21 with Docker Compose on images built from `main` at 7260114 (image 23.9 MB on disk, a fresh start with no component 29 MiB in `docker stats`, 30 MiB with Notes, Reminders, Calendar and Convert, see [Upgrade and roll back](docs/upgrade.md#from-030-to-040)). For 0.5, the update from 0.4.0, a share link and a drop link used without an account, Devices added and the way back were checked on 2026-11-24 with Docker Compose on images built from `main` at 8d0cdeb (image 24.5 MB on disk, a fresh start with no component 29 to 30 MiB in `docker stats`, the same with Notes, Reminders, Calendar, Convert and Devices, see [Upgrade and roll back](docs/upgrade.md#from-040-to-050)). For 0.6, the update from 0.5.0 (a shared space of 0.5.0 that becomes a team space, an old password under a stricter rule, an API token, the drive by WebDAV) and the way back were checked on 2026-11-26 with Docker Compose on images built from `main` at d77f287 (image 25.7 MB on disk, a fresh start with no component 29 MiB in `docker stats`, 31 MiB with Notes and the drive, see [Upgrade and roll back](docs/upgrade.md#from-050-to-060)). For 0.7, the update from 0.6.0 (local accounts whose names are also in the directory, a team space with permissions, a share link, an API token), Directory set for a test Active Directory and synced, single sign-on with a test provider, and the way back were checked on 2026-11-27 with Docker Compose on images built from `main` at f9a82d3 (image 27.2 MB on disk, a fresh start with no component 31 MiB in `docker stats`, 33 to 34 MiB with Directory set and synced, see [Upgrade and roll back](docs/upgrade.md#from-060-to-070)). For 1.0, the update from 0.7.0 (an administrator with two-step sign-in, a team space with permissions, a share link with a password and a drop link, an API token, Notes, the trash of a mounted space, Directory synced and an account linked to single sign-on), the confirmation asked of the sessions opened before it, and the way back were checked on 2026-12-03 with Docker Compose on images built from `main` at f40c179 (image 27.4 MB on disk, a fresh start with no component 32 to 33 MiB in `docker stats`, 34 MiB with Notes, Directory and single sign-on, see [Upgrade and roll back](docs/upgrade.md#from-070-to-100)). For 1.1, the update from 1.0.0 (an administrator with two-step sign-in, a team space with permissions, a share link with a password, an API token, Notes, a file with three versions), the manifest of the app, the confirmation asked before erasing a component's data, and the way back by the tag alone were checked on 2026-12-03 with Docker Compose on images built from `main` at 2abc527 (image 27.5 MB on disk, a fresh start with no component 33 MiB in `docker stats`, see [Upgrade and roll back](docs/upgrade.md#from-100-to-110)). For 1.2, the update from 1.1.0 (an administrator with two-step sign-in, a share link with a password, an API token, Notes), the check for a new version against GitHub and its switch, and the way back by the tag alone were checked on 2026-12-04 with Docker Compose on images built locally (image 27.5 MB on disk, a fresh start with no component 32 MiB in `docker stats`, see [Upgrade and roll back](docs/upgrade.md#from-110-to-120)).

With Docker Compose (amd64 and arm64):

```bash
mkdir orrby && cd orrby
curl -fsSL https://raw.githubusercontent.com/quelquun667/orrby/main/deploy/docker-compose.yml -o docker-compose.yml
docker compose up -d
docker logs orrby 2>&1 | grep setup_code | tail -n 1   # the setup code the wizard asks for
```

The code line is written about a tenth of a second after the container starts: typed by hand the `grep` finds it, but in a script put a `sleep 2` between the two commands.

To show folders the server already has (movies, photos, a NAS share), mount them now, before the wizard: its **Storage** step offers only the folders mounted at that moment. Write the `docker-compose.override.yml` of [Existing folders on the server](docs/installation.md#existing-folders-on-the-server), run `docker compose up -d` again, and read the setup code again with the same command: it changes at each restart.

Then open `http://<server-ip>:8080`, enter the setup code, and follow the wizard. To add the other people and choose who sees the existing folders, see [After the wizard](docs/installation.md#after-the-wizard). Without Docker, behind a reverse proxy, or with systemd: [docs/installation.md](docs/installation.md).

Each release comes with its images (linux/amd64 and linux/arm64) and binaries: see [Releases](https://github.com/quelquun667/orrby/releases).

## Development

Requirements: Go 1.27, Node.js 24, and Docker to build the image.

```bash
make dev     # API on :8080, UI with hot reload on http://localhost:5173
make build   # bin/orrby; run ORRBY_DATA_DIR=./data bin/orrby, open http://localhost:8080
make test    # Go tests (race detector) and frontend tests
make lint    # golangci-lint, Prettier, ESLint, svelte-check
make gen     # sqlc: regenerate the Go code of the SQL queries (run it after changing a .sql query)
```

Last checked: 2026-11-29, on `main` at 9ce2cfe with Go 1.27.4 and Node 24: `make gen` (no file changed), `make lint` (exit 0: golangci-lint 0 issues, Prettier, ESLint, svelte-check 0 errors), `make dev` and `make build` (checked earlier the same day), `make docker` (its `docker build` command read with `make -n`, and run as `docker build -t <name> .`; `make docker` itself would replace the local `ghcr.io/quelquun667/orrby:dev` tag). `make test` runs `go test -race ./...`, the same with `-tags addontest` on the component packages, and `npm test`: read in the `Makefile`, left to the CI.

How the code is organised, and how to write a component (addon): [CONTRIBUTING.md](CONTRIBUTING.md).

Build and run the Docker image locally:

```bash
make docker
ORRBY_IMAGE_TAG=dev docker compose -f deploy/docker-compose.yml up -d
docker logs orrby 2>&1 | grep setup_code | tail -n 1   # the setup code the wizard asks for
```

On a fresh instance, Orrby prints a one-time setup code in its logs (the `setup_code` field), and the setup wizard asks for it first: only someone who can read the server's logs can create the first administrator. The code changes at each restart until setup is done, and is good for one hour after its last use: past that, Orrby prints a new one when the wizard is used. With `ORRBY_BASE_URL` set, the same log line has a `setup_url` link that fills the code in.

## Configuration

Orrby is configured with environment variables: `ORRBY_PORT`, `ORRBY_DATA_DIR`, `ORRBY_MOUNTS_DIR`, `ORRBY_BASE_URL`, `ORRBY_TRUSTED_PROXIES` and `ORRBY_HEAVY_JOBS`; for video previews, `ORRBY_TOOLS_LISTEN` (set by the Compose file) or, without Docker, `ORRBY_FFMPEG`. Each one, with its default and an example, is in [docs/configuration.md](docs/configuration.md). With Docker Compose, put them in a `docker-compose.override.yml` next to `docker-compose.yml` ([how](docs/installation.md#set-options)), then run `docker compose up -d` again. Set `ORRBY_BASE_URL` even for an instance that only your home network reaches: without it Orrby answers to any host name, which lets a web page elsewhere pass for it (DNS rebinding, [details](docs/configuration.md#orrby_base_url)). Once it is set, open Orrby through that address only: by another name or address, the login and every change are refused. You can also save the address in **Administration** > **Security**; the variable wins ([Orrby's address](docs/configuration.md#orrbys-address)).

## Components

Optional features (components) are compiled in but asleep until an admin adds them, from Administration > Components or from the server with the `orrby` command, through the running Orrby:

```bash
docker exec orrby orrby list                                     # every component and its state
docker exec orrby orrby install notes                            # add one
docker exec orrby orrby uninstall notes                          # remove it, keep its data
docker exec orrby orrby uninstall notes --erase --confirm notes  # remove it and erase its data
```

With Orrby stopped, the same commands work through a one-off container: `install` and `uninstall` save the change and the next start applies it (`Orrby is not running: the change is saved and will be applied at the next start.`), and `list` shows the states its database kept and the changes saved:

```bash
docker compose run --rm orrby install notes
docker compose run --rm orrby list
docker compose up -d                                             # applies the saved change
```

Without Docker, run `orrby` as the user Orrby runs as (or root), with the same `ORRBY_DATA_DIR`. Details, who may run it and the exit codes: [docs/addons.md](docs/addons.md#commands).

Who may use the command: the `orrby` command reaches the running Orrby through a socket in the data directory (`<data>/run/orrby.sock`, readable by Orrby's own user only), and Orrby answers its own uid and root. Any account of the server that has that uid, or root, can therefore add and remove components, erase their data included. Such an account can already read and write `data/` itself (the database, `secret.key` and the files), so giving someone Orrby's uid is giving them the data: run nothing else under that uid.

## Back up, restore, upgrade

**Administration** > **Backup** (or `orrby backup --out <file>`) writes the whole server in one file, encrypted with a passphrase (or, if you tick **Back up without a passphrase** or give `--no-passphrase`, not: whoever gets that file reads everything, and an Orrby older than 1.8.0 cannot read it): the database, the key for the stored secrets (`secret.key`) and the files, thumbnails included. It can also run by itself, every day or every week, into a folder you can put on another disk; the setup wizard of a new server restores it (**Restore a backup**). Everything Orrby keeps is in one data folder (`/data`, the `orrby_data` volume with the Compose file of this repository), and archiving that folder with Orrby stopped still works too. Your `docker-compose.override.yml`, your `.env` and the existing folders are not in it: back them up separately. Back up `secret.key` together with `orrby.db`: without it, the stored secrets (such as S3 credentials) cannot be decrypted and every one of them has to be entered again.

- [Files: copy, cut and paste](docs/files.md)
- [Back up and restore](docs/backup-restore.md), and what to do if `secret.key` is lost
- [Encryption of the files](docs/files.md#encryption) in an S3 bucket, with a recovery key
- [Upgrade and roll back](docs/upgrade.md): Orrby copies its database before a migration, and refuses to start on a database from a newer version
- [Compatibility](docs/compatibility.md): from 1.0, every 1.x version updates the database of any older version since 0.1.0 (migrations only add, a copy is taken first), and `/api/v1`, the settings of the components, the `ORRBY_*` variables, the `orrby` commands and the Compose files only add, and a share or drop link keeps its address. Going back means putting back the copy of the database. The log format and the HTML of the web app are not kept.

### If secret.key is lost

`secret.key` is the key of the vault: the S3 keys, the secrets of single sign-on and the directory, and the keys of two-step sign-in. It is saved in every server backup, and `/data` holds it next to the database. Without a copy, those secrets are entered again ([the steps](docs/backup-restore.md#if-secretkey-is-lost)). **If the files of an S3 bucket are encrypted**, the key of the files is in the vault too, and the files are lost with it unless you kept the **recovery key** that Orrby asks you to download before it encrypts anything. With it, `orrby secrets reset --recovery-key <file>` brings the files back (read it from the standard input with `--recovery-key -` and `--yes`, in Docker). Until then the S3 keys are locked with the rest of the vault, so every read and upload of the bucket answers `503 storage_unavailable`; nothing is erased, and a reset without the recovery key is refused. After the reset, enter the S3 keys again in **Administration** > **Storage**. The version history, in error while the vault is locked, comes back on its own after the reset with every version, but under new version ids: a link to a version copied before the reset no longer opens. Last checked: 2026-12-25 for the version history, against `TestVaultResetBringsHistoryBackWithoutRestart` (both ways to reset, local disk) and `TestVaultResetStartsOnlyAHistoryInErrorForTheLockedStore`; 2026-12-18 for the rest, against the code of `orrby secrets reset` and `orrby files-key`, and the lost `secret.key` case on a MinIO bucket in a trial of the built binary; not run on a real provider.

## Where you log in from

Last checked: 2026-11-29, against `internal/api/knownlogin.go`, `internal/api/cookies.go` and the limits of `internal/api/server.go` (`main` at 9ce2cfe); not run again.

After 30 failed logins on one username in 15 minutes, Orrby refuses that username from new places for the rest of the 15 minutes, so that guessing a password from many addresses is slow. So that this cannot lock you out, Orrby remembers the places each user logged in from with the right password, and does not apply that limit to them (the limits per address still apply):

- up to 20 networks: an IPv4 address or an IPv6 /64, stored only as an HMAC-SHA256 under a random key that Orrby creates in the database (setting `known_login_salt`);
- up to 10 devices: a random token in a cookie named `orrby_device_<user id>`, sent only to `/api/v1/auth/`, stored only as its SHA-256. Over https it is named `__Host-orrby_device_<user id>`, and sent to every path, as the prefix requires.

A place is kept 60 days after the last login from it, or after the last time the web app was opened from it (refreshed at most once a day), then deleted. Nothing else uses them. A new password forgets them all, except the device of an administrator who changes their own password. They are in `orrby.db`, so in your backups. The key is in the same database: whoever holds a copy of `orrby.db` can check whether a given address is one of them, but cannot read the addresses off the table. Sessions keep the address they were opened from, as before.

Behind a commercial VPN or a carrier-grade NAT, many strangers share your network: an attacker who goes out through the same address counts as your network, and the per-username limit does not stop them. The device cookie is the real protection: keep logging in from your usual browsers. On such a shared network, the answer to a login also tells something: while an account is under attack, a wrong password answers 401 instead of 429 there, which shows that the account logged in from that network recently.

With two-step sign-in on, a place is remembered only once the code is right too: a password alone never makes a place known. How to turn it on, recovery codes, and what to do after losing the phone: [Accounts and sign-in](docs/accounts.md).

## License

[AGPL-3.0](LICENSE)

The optional Tools image (`ghcr.io/quelquun667/orrby-tools`, ffmpeg for video previews) contains Alpine's ffmpeg, which is built with GPL parts: that image is distributed under the GPL-3.0-or-later, apart from `orrby-tools` itself (AGPL-3.0). Its notices are in the image (`/usr/share/orrby-tools/`), and each release carries the corresponding source as `orrby-tools-<tag>-sources.tar` ([details](docs/installation.md#the-tools-container-video-previews)). The Orrby image and binary do not contain ffmpeg.
