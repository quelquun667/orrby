# Changelog

What changes in each version of Orrby, in plain words. The details are in
the [documentation](docs/) and in each pull request. Versions follow
[Semantic Versioning](https://semver.org/).

Versions up to 1.0.0 were made before this repository was public: their
sections stay below, but their pull requests and comparisons are not
published.

## [Unreleased]

## [1.15.0] - 2026-12-28

An administrator can now choose the server's time zone, and the file pages load less JavaScript. No migration: the schema stays at 44.

### Added

- **Server time** in **Administration** > **About**: the time zone of the server, no longer stuck to UTC in Docker ([#168](https://github.com/quelquun667/orrby/issues/168)). Orrby takes it from this setting, else `TZ`, else `/etc/localtime`, else UTC. A new installation follows the machine. A server installed before keeps the zone it had (UTC in the Docker image) until an administrator picks another, and a notice offers the browser's zone when it differs. It sets the time of the logs, of the automatic backup, the date in the name of a zip of several downloaded items, the date of the recovery file of the files key and the day shown by `orrby storage status`. The Calendar, the Reminders and CalDAV keep the zone of the browser or of the event. A change needs no restart and keeps the backup's time on the clock (02:00 stays 02:00 in the new zone); a time that a change of clock skips runs later by the length of the jump (02:30 runs at 03:30), and one it repeats runs once, the first time.
- When the machine's zone changes while the server follows it, the next start says so in the log (`WARN`) and in the audit log.

### Changed

- `deploy/docker-compose.yml` and `deploy/docker-compose.s3.yml` mount `/etc/localtime` read-only, so a new Docker install follows the host's zone. To use it on a server already installed, see [Upgrade](docs/upgrade.md#from-1140-to-1150).
- The file pages (My files, Recent, Favorites, the spaces) load 9,475 bytes less JavaScript (gzip) when they open: the upload queue, the zip, the move and the conflict questions are fetched when a gesture needs them, and the page says so when they cannot be fetched ([#166](https://github.com/quelquun667/orrby/issues/166)).

## [1.14.0] - 2026-12-27

A repeating event or reminder written in UTC by a device now repeats at the same UTC time, as the standard says. The schema stays at 44; the Calendar and the Reminders go from 0.3.0 to 0.4.0 (their schema goes from 5 to 6, with one empty table each).

### Changed

- A series whose start has a `Z` (`DTSTART:20270105T233000Z`) repeats on UTC's clock all year: in a zone with summer time its local time moves by an hour, as on the device that wrote it. Its form in the web shows the times of your browser with a note, keeps it in UTC when you change nothing, or only its title, its end (time, day, last day or number of times), or when its monthly, yearly or foreign rule crosses midnight in your zone and you change only its time, date or end, and makes it a series in your zone (`TZID`) when you change its start time, its start date or how it repeats (the form says how many occurrences changed on their own will be lost). The Reminders unroll such a series from `DUE`.
- The first start of 1.14.0 reads again, once, the series already stored (the log says `calendar: UTC series read again` and `reminders: UTC series read again`): the occurrences you deleted or moved in the other season are moved to the right day, and what cannot be told for sure is left and logged. 1.13.2 starts on the database once it is updated to 1.14.0, but keeps the Calendar, the Reminders and CalDAV in error: to go back, put back the copy taken before the update ([Upgrade](docs/upgrade.md#from-1132-to-1140)).

### Fixed

- In a series written in UTC, an occurrence deleted on a device and an occurrence deleted in Orrby now name the same day, and the repeats no longer show one hour off in the other season ([#135](https://github.com/quelquun667/orrby/issues/135)).

## [1.13.2] - 2026-12-27

One change: the home page and most other pages load less JavaScript. No migration: the schema stays at 44.

### Changed

- The home page loads about 15 KiB less JavaScript (gzip) before it is drawn, and most other pages 8 to 14 KiB less: the upload queue and the file actions (move, conflicts, the viewer) are fetched just after the page is drawn, or by the first gesture that needs them. When their code cannot be fetched, the gesture says so and does nothing. The file pages (My files, Recent, Favorites, the spaces) still load them with the page, about 3 KiB more than in 1.13.1 ([#166](https://github.com/quelquun667/orrby/issues/166)).
- The CalDAV page now describes a known defect of series written in UTC by a device or a file ([#135](https://github.com/quelquun667/orrby/issues/135)), to be fixed in 1.14.0.

## [1.13.1] - 2026-12-27

Two small fixes: leaving a page while it saves, and the Tools service on the Components page. No migration: the schema stays at 44.

### Changed

- `GET /api/v1/admin/addons` and `POST /api/v1/admin/addons/apply` answer `toolsAnswered`: whether the Tools service has answered once since Orrby started.

### Fixed

- Administration > Components no longer says "Checking the Tools service" each time it is opened: once the Tools service has answered, it shows that answer while the next check runs.
- Leaving a page while its save runs waits for the save to end: the page is left once everything is saved, and a refusal keeps you on the page with its message. Before, "Save and leave" did nothing and "Leave without saving" lost the answer of the save already sent.

## [1.13.0] - 2026-12-26

A new Components page, and the images on Alpine 3.25. No migration: the schema stays at 44.

### Changed

- **Administration** > **Components** is a catalogue: a search field (name, description and keywords), categories, and the added components apart from the available ones. Each component has its own page, `/admin/components/<name>`, with its settings, who can use it, and **Remove**, and a **Save** bar that says which settings you changed (never the value of a secret). See [Components](docs/addons.md#what-a-component-is).
- `GET /api/v1/admin/addons` gives each component a `requiredBy` field: the added components that need it.
- The Orrby image and the Tools image are built on Alpine 3.25. The Tools image carries ffmpeg 9.1, up from 8.1.4; the largest pictures it converts still fit in its 1 GB of memory.

## [1.12.1] - 2026-12-26

Small fixes found by the real run of 1.12.0. No migration: the schema stays at 44.

### Fixed

- After `orrby secrets reset`, or a reset of the vault from **Administration** > **Storage**, the version history comes back on its own with every version, instead of answering `503 addon_in_error` until Orrby restarts. The version ids still change with the vault: a link to a version copied before the reset no longer opens.
- The connection test of an S3 storage, the speed probe and the check of the encryption delete what they wrote by its version id: a versioned bucket keeps nothing of them. When the key may not delete versions, the test object stays and the server log says so. With versioning suspended, the connection test and the speed probe each leave an empty delete marker. The test objects that 1.12.0 left in a versioned bucket stay after the update: they hold random bytes, no file, and can be deleted by hand (`<folder>.orrby-test/` and `<folder>.orrby-probe-*`).
- `orrby backup check` writes no progress line when its output is not a terminal (a log file, a pipe): one line with what it read out of the total, then the verdict.
- **Change storage** no longer offers **Local storage** while the files are encrypted: it says to turn the encryption off first, since that change is refused.
- A drag on the time bar of the version history, the ring of the home page or the image preview goes on when the browser has already let go of the pointer, instead of stopping.

## [1.12.0] - 2026-12-18

Encryption of the files in an S3 bucket. The schema goes from 43 to 44 (a migration that only adds, and Orrby copies the database first).

### Added

- Encryption of the files in an S3 bucket, with a recovery key: each file is encrypted before it is sent, so the provider can no longer read them; it still sees how many files there are, the size of each, and when they are written and read. The files already in the bucket are encrypted in the background, and Orrby stays usable meanwhile. Off after the update: an administrator turns it on in **Administration** > **Storage**, or at the setup. [Encryption](docs/files.md#encryption).
- `orrby files-key export`, `import` and `decrypt`: write the recovery key, give it back to a server, and read one encrypted object without Orrby. `orrby secrets reset --recovery-key <file>` resets the vault of a server whose files are encrypted.

### Changed

- A server backup made without a passphrase is no longer copied off site while the files are encrypted: it holds them in the clear. `orrby backup check` tells what a restore will do with the encryption.
- A change of storage from an encrypted S3 to the local disk is refused: turn the encryption off first.

## [1.11.1] - 2026-12-16

Fixes for the calendar and reminder sync, Entra ID, the setup code and the forms, and the colours of OBJ files in the 3D preview. No migration: the schema stays at 43.

### Changed

- The 3D preview shows the colours of an OBJ, read from the `.mtl` file named by its `mtllib` line, in the same folder. Without an answer within 5 seconds, the model shows in its neutral colour. Thumbnails stay neutral.
- The route that reads the files next to a 3D model gives an OBJ only a `.mtl` of its own folder, 1 MiB at most. A glTF keeps reading the files it names.
- The leave-without-saving window and the phone navigation drawer are fetched after the first paint: about 2.8 KiB less JavaScript on the first screen.

### Fixed

- A phone or computer syncing over CalDAV could get the new text of an event or reminder with its old ETag when it changed during the sync, and then show a conflict that was not one.
- A repeating event or reminder now skips the day a phone or computer excluded with a date-only exception (`EXDATE` or `RECURRENCE-ID` without a time), also when the series is written in UTC.
- Importing an export of your events or reminders again with Merge no longer rewrites the ones a phone or computer wrote: nothing counts as updated, and synced devices do not download them again.
- Test and the group search of the Entra ID component answer "Microsoft Entra ID does not answer" after about a second instead of 31 when Microsoft cannot be reached, and at once when Microsoft asks to wait more than 5 seconds. Syncs keep their six tries.
- During a restore downloaded from a bucket, a wrong setup code, or none, no longer starts the code's hour again.
- After Back or Forward in the browser, "Leave without saving" and "Save and leave" now go back or forward by that step, instead of adding a page to the history. This covers the forms and the Share window of a calendar or a list.
- "Forget the old storage" says again which file is missing from the current storage when the erase stopped on it, and the Journal keeps the reason of the last refusal. Its window names the old storage and separates the thousands of the file count.

## [1.11.0] - 2026-12-16

Sync the people and groups of Microsoft Entra ID, for an organization without an Active Directory; people sign in through single sign-on. Not tried on a real Entra tenant. This version migrates: the schema goes from 42 to 43, after a copy of the database, and going back to 1.10.0 needs that copy ([Upgrade from 1.10.0](docs/upgrade.md#from-1100-to-1110)).

### New

- A component **Entra ID** that copies the accounts and groups of chosen Entra ID groups through Microsoft Graph, like Directory (AD/LDAP) does for an Active Directory: administrators from a group, accounts disabled when people leave, a first sync held for a look, a warning before the client secret expires ([Connect Microsoft Entra ID](docs/entra.md)). One directory at a time: it cannot be added with Directory (AD/LDAP).
- People of your tenant are linked to their synced account at their first single sign-on, by the object id of the token and never by name or email; each link is in the Journal. A person without a synced account is refused ([SSO and Entra ID](docs/sso.md#sso-and-entra-id)).

### Changed

- When the single sign-on refuses someone because Entra ID sent too many groups, the Journal now points to the Entra ID component, which reads the groups through Graph instead.
- With Entra ID set up, the single sign-on may have no access group: its button shows, and the sync decides who gets in.

## [1.10.0] - 2026-12-14

Change the storage after setup, from the local disk to S3, back to the local
disk, or from one S3 to another, while Orrby keeps running. This version
migrates: the schema goes from 41 to 42, after a copy of the database; going
back to 1.9.0 needs that copy, and is no longer possible once the old storage
is erased ([Upgrade from 1.9.0](docs/upgrade.md#from-190-to-1100)).

### New

- Change the storage after setup, from the local disk to S3, back to the local disk, or to another S3, while Orrby keeps running (Administration > Storage). A new S3 storage needs a folder in the bucket. Writes wait during the switch, usually a few seconds; reads never wait. The old storage is kept until you erase it or forget it ([Change storage](docs/files.md#change-storage)).
- `orrby storage status` tells where a change of storage stands, and `orrby storage cancel` cancels it before the switch.
- Administrators see a band at the top of the pages while a change of storage is open, or when the reminder about the old storage is due. The app asks the server once when it opens, then every minute only while one of them is open. A change started from another browser shows at the next load of the page.

### Changed

- A backup and a change of storage do not run at the same time; the automatic backup waits an hour and tries again.
- A restore can put the files of an S3 backup on the local disk when its bucket does not answer, and it forgets any old storage that was kept.
- This version migrates: schema 41 to 42, with a copy of the database first ([Upgrade](docs/upgrade.md#from-190-to-1100)).

## [1.9.0] - 2026-12-13

Several calendars and lists of reminders for each person, shared with others
to read or to edit, in Orrby and on synced devices. This version migrates: the
schema goes from 40 to 41, and Calendar and Reminders from 0.2.0 to 0.3.0,
after a copy of the database; going back to 1.8.0 needs that copy ([Upgrade
from 1.8.0](docs/upgrade.md#from-180-to-190)).

### New

- **Several calendars and several lists of reminders, shared.** Each person can
  make up to 50 calendars and 50 lists, with a name and a colour, and share
  each with people or groups, to read or to edit. Each person can hide or
  recolour a calendar shared with them. Shared calendars and lists also show
  on phones and computers that sync through CalDAV; a device that may only
  read cannot change them. The calendar and the list everyone already had
  stay, with everything in them, and devices reload nothing. Before deleting
  an account, an administrator is told how many calendars and lists it
  shares, and with how many people.
- **Your data archive has one file per calendar and per list.** "Export all my
  data" now writes `calendar/` and `reminders/`; an archive made by 1.8.0 is
  still read, and an import can bring each calendar back by itself, merging or
  replacing.

### Fixed

- **A restore from the trash in a mounted space that fails no longer leaves
  the disk changed.** When Orrby could not record the restore, the item
  stayed back in its folder on the disk while the trash still listed it: the
  next scan showed it again as a new file, and the trash kept an entry that
  could not be restored. It now goes back to its place in the trash. The
  same goes for the file a **Replace** sent to the trash, put back after an
  upload or a copy that failed. When the disk refuses that too, the log says
  where the item is and where Orrby has it.

## [1.8.0] - 2026-12-12

Copy, cut and paste in the explorer and on the server, a server backup
without a passphrase, and Orrby's address in Administration. No migration:
the schema stays at 40, so going back to 1.7.1 needs only the image
([Upgrade from 1.7.1](docs/upgrade.md#from-171-to-180)).

### New

- **A server backup without a passphrase.** A passphrase is still advised, but **Back up without a passphrase** (and `orrby backup --no-passphrase`) writes a file you can restore without remembering anything. It holds the database and `secret.key` in the clear, so anyone who gets it reads everything: the page, the list of backups and the Journal say so. The restore wizard skips the passphrase step for such a file. In the automatic backup, choosing it erases the saved passphrase; a client of an older version that saves the schedule without the new field goes back to a passphrase. An Orrby older than 1.8.0 cannot read such a file (it calls it damaged): restore it with 1.8.0 or later.
- **Orrby's address in Administration.** Administration > Security now has **Orrby's address**: the address you open Orrby at, which single sign-on, secure cookies and share links need. It used to be set only with `ORRBY_BASE_URL`, which still wins when set. A change takes effect at once, after a confirmation that says who may have to sign in again. If the address is wrong, `orrby admin reset-address` on the server clears it. A restored backup keeps its address, unless the restore wizard is told to use the page's. Share links already sent keep the address they were sent with, and the return address of single sign-on has to be changed at the provider by hand.
- **Copy on the server** (`POST /api/v1/nodes/copy`): files and folders, with
  all they hold, into any folder you may write to, in any space. The copy
  counts in the used space and is refused beyond the quota; a name already
  there asks the same question as a move ("name (2)" without a question in a
  drop-only folder). Up to 100 files and 128 MiB it is made at once; a larger
  copy runs as a task in Activity and can be cancelled. A copy cancelled or
  failed keeps what it copied, and Activity says how much and where. A
  restart stops a copy of several batches (**Retry** copies it all again) and
  starts again one not yet started. The storage copies the bytes itself when
  it can (on S3, without Orrby downloading them); in a mounted space each
  copied folder appears on the disk whole. Links, favorites and rights stay
  with the original.
- **Copy, Cut and Paste in the explorer** ([Files: copy, cut and paste](docs/files.md)):
  Ctrl+C, Ctrl+X, Ctrl+V, the Menu key and Shift+F10, and a right click with
  a menu for an item or for the empty space (New folder, Upload, Paste,
  Select all, Refresh). On a phone, a long press and a **Paste here** bar.
  Ctrl+V also sends files and screenshots copied on the computer
  ("Screenshot 2026-12-11 14-05-33.png"); folders do not paste, and the page
  says so. Cut and Paste between two spaces is refused, with a **Copy here**
  button.
- **A new page fades in.** After a change of page, the page appears in a
  fade of 120 ms instead of jumping into place; nothing waits for it and no
  click is delayed. There is no fade when the system asks for reduced motion.

### Fixed

- **Temporary files left by a crash are cleared.** The `put-*` and `copy-*`
  files of `files/tmp` older than 24 hours are deleted when Orrby starts;
  objects left on a storage that went away during a copy are deleted
  5 minutes later instead of at the next hourly pass.
- **A move or a delete in a mounted space that fails no longer leaves the
  disk changed.** When Orrby could not record a move, a rename or a delete
  after doing it on the disk, the file stayed at its new place (or in the
  space's `.trash`) while Orrby still showed it at the old one: the next
  scan listed it again as a new file, or forgot it with its history. It now
  goes back on the disk, and so does the item a **Replace** sent to the
  trash (in a move, an upload or a copy); if even that fails, the log says
  where the file is.
- **The Activity panel no longer covers Save.** On a page with unsaved
  changes, the panel at the bottom right hid the **Save** button of the bar
  for as long as it showed tasks or uploads, finished ones included. It now
  moves above the bar while the bar shows.

### Changed

- **A full disk now answers `413 disk_full`**, for an upload and for a copy,
  instead of `quota_exceeded`; a visitor of a drop link still reads
  `quota_exceeded`.

## [1.7.1] - 2026-12-11

New account passwords are checked against the most used ones, a move onto
a name already there asks what to do, and folders of small files upload
faster. No migration: the schema stays at 40, so going back to 1.7.0 needs
only the image ([Upgrade from 1.7.0](docs/upgrade.md#from-170-to-171)).

### New

- **Moving onto a name already there** asks, as an upload does: Replace
  (the old item goes to the trash), Keep both ("name (2)") or Skip, with
  Apply to all. Several checked items can be moved at once.
- **Cancel all.** While files are waiting or uploading, the upload panel
  has a **Cancel all** button. It first says how many files are left and
  that the ones already uploaded stay, then stops the rest and ends each
  started upload on the server, so nothing half-written is left. A small
  file already on its way in its first request is left to finish.
- **The time left** for the whole upload shows in the upload panel. It is
  hidden when no byte has arrived for 10 seconds.

### Fixed

- **A sign-in refused behind a reverse proxy now says why.** When the proxy
  does not pass the address you open, the login page and the setup wizard
  say to set `ORRBY_BASE_URL` to it, where to set it, to restart Orrby, and
  where to read on ([Nginx Proxy Manager](docs/installation.md#nginx-proxy-manager)).
  The log says the same, at most once a minute, with the count of the
  refusals it left out. The refusal itself is unchanged (`403` `forbidden`),
  and now carries `"reason": "cross_origin"`.
- **The Copy buttons work on a plain HTTP address.** On `http://<ip>:8080` or `http://orrby.local`, every Copy button (update commands, share links, access tokens, calendar and drive addresses, recovery codes) said it could not copy. They now copy there too.

### Changed

- **Update steps, your choice of installation**: in **Administration** >
  **About**, three buttons, **Docker**, **Podman** and **Binary only**, choose
  which steps are shown, starting on the detected installation. Orrby now
  tells Podman from Docker (`install` is `podman` in `GET /admin/about`), and
  the upgrade guide has a Podman section (not run yet).
- **Account passwords**: a new one can no longer contain the username,
  repeat a few characters, or be one of the most used passwords. Passwords
  already set keep working
  ([The password of an account](docs/accounts.md#the-password-of-an-account)).
- **Folders of many small files upload faster**: a small file goes in one
  request, and 5 files go at once instead of 3 (1,100 files, 300 MB, no
  proxy in front: 31 s down to 16 s).
- Orrby is built with Go 1.27.5.

## [1.7.0] - 2026-12-08

An administrator can now choose who can use each component that people use.
The core's database goes from schema 39 to 40, after a copy of the database
([Upgrade from 1.6.0](docs/upgrade.md#from-160-to-170)). Every component is
on **Everyone** after the update, so nothing changes for anyone until a list
is chosen.

### New

- **Who can use a component.** In Administration > Components, the card
  of each component for people (Notes, Calendar, Reminders, Calendar sync,
  Video previews, Convert, Devices, Version history, Network drive) has a
  block **Who can use it**: **Everyone**, or chosen groups and people (200
  at most; a group counts as one). It shows how many people the list
  reaches, and warns you when you leave yourself out. Directory, Single
  sign-on and Import Windows rights have no list.
- **A person left out sees the component nowhere**: not in the menu, the
  search, a file's links, the API, CalDAV or the network drive. Each answer
  is the one of a component that was never added. Their data is kept, and
  they can still export it from **My account** > **My data**. A change
  counts at the person's next request and is written in the Journal
  (`addon.access`); a person's page in **Users** shows what they can use.
  See [Who can use a component](docs/addons.md#who-can-use-a-component) and
  [what a device sees](docs/caldav.md#when-a-component-is-closed-to-you).

### Fixed

- **Right after signing in, the menu shows the components** (Notes,
  Calendar, Reminders and the others), and My account its export, without
  reloading the page.

## [1.6.0] - 2026-12-07

The Calendar and the Reminders sync with phones and computers over CalDAV,
the setup code expires an hour after its last use, and a restore pauses the
off-site copy in every case. The core's database does not change (schema
39); the Calendar and the Reminders migrate, after a copy of the database
([Upgrade from 1.5.0](docs/upgrade.md#from-150-to-160)).

### Changed

- **The setup code is good for one hour after its last use.** Past that
  (and never during a restore download from a bucket), the setup wizard
  asks for a new one, which Orrby prints in its logs like the first: a log
  shared to ask for help no longer opens setup later. Read the newest code
  with `docker logs orrby 2>&1 | grep setup_code | tail -n 1`.
- **Importing a calendar or reminders file now keeps the alarms and the
  guests**, and everything else a device wrote, and the export gives them
  back. The kept text counts in the 32 MiB of each person's calendar, so a
  very large import can reach that ceiling sooner.
- **A reminder due on a day, with no time, stays a day with no time**,
  as tasks.org writes it, instead of getting 09:00. It is late once its
  day is over.

### Fixed

- **Restoring into a data folder where an earlier restore had left its
  pause mark** (`restored-pause-pending`; the log said "remove the mark of
  the pause after a restore") now pauses the off-site copy at the first
  start too. Before, the copy could go on without its pause.

### New

- **Calendar sync (CalDAV)**: a new addon, off until an administrator adds
  it, syncs the Calendar and the Reminders with phones and computers
  (iPhone, iPad and Mac, Android with DAVx⁵, Thunderbird and other CalDAV
  apps). Each person signs in with their username and a personal API
  token; a read-only token gives a read-only calendar. My account > Sync
  your calendar gives the address and the steps for each device, and
  docs/caldav.md says which clients were tried.
- **More repeat rules** in the Calendar and the Reminders: every few days,
  weeks, months or years; on several days of the week; on the second
  Tuesday or the last Friday of the month; a number of times. Dates now go
  back to 1900, so birthdays from a phone fit. A rule a device made that
  Orrby cannot edit is kept as it is, and only its first date shows.
- **`orrby sync renew`**, for administrators: after putting back a whole
  volume, it makes every device reload its calendars. Orrby does it alone
  at start when it sees that its database went back in time.

## [1.5.0] - 2026-12-06

Your server backups can now leave the server for an S3 bucket, and a new
server can come back from that bucket. 3D files get a thumbnail and a viewer.

### New

- **Off-site copy of the server backups**: Administration > Backup can send
  the archives of the automatic backup to an S3 bucket (any S3-compatible
  service, or a NAS with an S3 server). It is off by default and keeps its
  own number of archives in the bucket. After a failure it tries again every
  hour, and the overview says so. "Copy now" sends at once.
- **Restore from a bucket**: on a new server, the setup wizard lists the
  archives of a bucket and restores one, with no download by hand. A
  download cut by a restart goes on where it stopped once the keys are typed
  again.
- A restored server starts with its off-site copy paused, so that it never
  writes over the archives of the old server, which may still run. It says
  so above the setting until the copy is saved again.
- A failed restore into an S3 bucket now cleans up what it wrote there, as
  one to the local disk already did. What it cannot remove is listed in a
  file next to the data; Orrby never removes it.
- **Preview 3D files**: STL, OBJ, 3MF and glTF 2.0 (`.glb` and `.gltf`) get a
  thumbnail in the file list, drawn by the server, and open in a viewer in
  the browser: turn them with the mouse, the arrows or your fingers, zoom,
  move, and bring the view back. A `.gltf` shows its textures, also on a
  shared link to the folder. A model too big or damaged shows an icon and a
  download button. The 3D files already stored are read once after the
  update to get their thumbnail. A hostile file cannot keep the server busy:
  a thumbnail that runs out of time stops at once, and a glTF with more than
  100 000 primitives in all is too large to preview. See
  [3D files](docs/configuration.md#3d-files).

## [1.4.0] - 2026-12-05

You can now back up the whole server in one file, and bring it back on a new
one.

### New

- **Back up the whole server**: Administration > Backup downloads one file,
  protected with a passphrase, that holds the database, the secret key and
  every stored file. `orrby backup --out <file>` writes the same file from a
  terminal, and `orrby backup check --in <file>` reads it back to check it.
  An automatic backup, off by default, writes one every day or every week to
  a folder (`ORRBY_BACKUP_DIR`, created when Orrby starts) and keeps the
  number you choose. On a new
  server, the setup assistant offers "Restore a backup": send the file, or
  pick any `.orrby` file from that folder (whatever its name), and Orrby
  comes back with its accounts, files, history and settings. An upload of the
  file cut by a restart of Orrby goes on where it stopped when you choose the
  same file again, and "Give up the upload" removes it from the server.

## [1.3.0] - 2026-12-04

You can now take your data out of Orrby and bring it back: your notes, your
calendar and your reminders one by one, or everything you own in one archive.

### New

- **Export and import Notes, Calendar and Reminders**: the Export button of
  each downloads your notes as Markdown files in a zip, and your events or
  reminders as an `.ics` file that other calendar apps open. Import such a
  file, or one from another app, by merging (nothing is doubled) or by
  replacing what you have (your password is asked again). Search finds the
  imported notes a few moments later: they are indexed after the import, so
  that a large one does not hold up the rest of the server. See [Export and
  import your data](docs/export-import.md).
- **Export everything you own**: My account, My data makes one archive with
  the files of your personal space, your notes, your calendar and your
  reminders. A passphrase of at least 12 characters can protect it: Orrby or
  the [age](https://age-encryption.org) tool opens it, and Orrby does not
  keep the passphrase.
- **Bring an archive back**, from My data: merging doubles nothing; replacing
  puts your personal files in the trash first and asks your password again.
  The import runs in the background and ends with a summary of what was
  added, updated, left as it was or skipped. Imported files carry the date of
  the import.
- **Turn exports off**: the administrator's switch "Everyone can export their
  data", in Administration, Users, is on for a server set up "For me and my
  family" and off for one set up "For a team". It does not stop anyone from
  importing, nor from downloading or syncing the files they can open.

### Fixed

- **An update that changes only a component's tables** (Notes, Calendar,
  Reminders...) now copies the database first, to
  `backups/orrby-before-component-update-<date>.db`, so that you can go back.
  If the copy cannot be taken, that component is not updated and
  Administration, Components says why; the others start. See [Roll
  back](docs/upgrade.md#roll-back).

### Upgrade

- The database goes from schema 37 to 38. Orrby copies it first, to
  `backups/orrby-37-to-38-<date>.db`, and Notes, Calendar and Reminders use
  that same copy for their own tables. The Compose file has not changed.
- To go back to 1.2.0, put that copy back as in [Roll
  back](docs/upgrade.md#roll-back): 1.2.0 refuses a database at schema 38 and
  leaves it untouched. What was done with 1.3.0 is lost.

## [1.2.0] - 2026-12-04

Orrby now tells administrators when a new version is out, and shows them how
to update.

### New

- **A new version is out**: once a day, Orrby asks GitHub for the number of
  the latest version. When it is newer than the one running, administrators
  see a banner at the top of Administration and a dot on its menu entry, and
  Administration, About gives the new version, a link to what changed and the
  steps to update, for Docker Compose or for the binary, each command with a
  button that copies it. Orrby sends nothing else and never updates itself. To
  turn the check off, untick **Check every day for a new version** in
  Administration, About, then **Save**. See [What Orrby sends
  out](docs/installation.md#what-orrby-sends-out).

### Upgrade

- The database stays at schema 37: the update takes no copy of it, and the
  Compose file has not changed.
- This is the last update to find on your own: from 1.2.0, Administration
  says when the next one is out.
- Going back to 1.1.0 by its tag works: 1.1.0 ignores the setting of the
  check, and 1.2.0 finds it again as it was left.

## [1.1.0] - 2026-12-03

Orrby can now be installed as an app, asks you to confirm it is you before
erasing a component's data, says when the Tools container is no longer
needed, and fixes small things found after 1.0.

### New

- **Install as an app**: Orrby can be installed on a phone or a computer
  (it needs an https address), and then opens in its own window. Nothing is
  kept for offline use. See
  [Install as an app](docs/installation.md#install-as-an-app).
- **The Tools container can go**: when Video previews and Convert are both
  removed (or were never added) and the Tools container still runs,
  Administration > Components says it is no longer needed. It gives the
  command that stops and removes only that container, the one that deletes
  its image to free the room, and a "Copy the command" button for each.
  Orrby still never starts or stops a container itself. See
  [Stop the Tools container](docs/installation.md#stop-the-tools-container).

### Improved

- **Erasing a component's data** asks you to confirm it is you, as the other
  sensitive actions do: your password (and your code with two-step sign-in),
  or your provider for a single sign-on account. Removing a component with
  its data kept does not ask, nor does `orrby uninstall --erase` on the
  server.

### Fixed

- **A long title no longer runs under the close button of a window**, most
  visibly on a phone.
- **Search with a command that matches** (for example `theme`) no longer says
  "Nothing matches" above that command: it says that no file or folder
  matches.
- **The password page of a protected link** shows its card in the middle of
  the page instead of against the left edge.
- **Single sign-on, Test**: the test takes the client secret you have just
  typed, without saving it, instead of answering "No client secret is
  saved.".
- **To link**: a row whose SID another directory account already carries no
  longer offers **Link**, which could not work, and says why, and what
  frees the SID: deleting the disabled account that holds it. A row whose
  name a directory account holds offers **Rename** and **Ignore** only.
- **Single sign-on, client secret**: a secret made of spaces only is
  refused, by **Test** and by **Save**.
- **Old versions on the Storage page**: with the Version history component
  added, the Storage page now says how much room the old versions of the
  space take, the cap that applies and how far back the history goes.
- **Permissions in a personal space**: asking to change them through the API
  now says "Permissions cannot be changed in a personal space." instead of
  asking for full control.
- **Long data folder**: when `ORRBY_DATA_DIR` is too long for the `orrby`
  command's socket, Orrby's log and the command both say so, with the length
  and what to do (a shorter folder, or a short symbolic link to it).

### Upgrade

- The database stays at schema 37: the update takes no copy of it, and the
  Compose file has not changed.
- Going back to 1.0.0 is setting its tag again: 1.0.0 starts on the
  database 1.1.0 left, with everything in it.
- Erasing a component's data asks you to confirm it is you when you signed
  in or confirmed more than 10 minutes ago, sessions opened with 1.0
  included.

## [1.0.0] - 2026-12-03

The first stable version of Orrby: from now on, an update keeps your data,
your scripts, your setup and the links you have sent, and you can always go
back with the copy it takes first. It also asks you to confirm it is you
before sensitive actions, and fixes many things found while checking it.

### New

- **Linked accounts without a password**: in the settings of the single
  sign-on component, an administrator can decide that the accounts linked to
  it sign in through the provider only. Off by default; the local rescue
  administrator always keeps the password, and the passwords work again if
  single sign-on stops working. See [docs/sso.md](docs/sso.md).
- **Confirm it is you**: creating an API token, changing accounts and roles,
  the directory and single sign-on settings, and resetting the secrets vault
  or the S3 keys ask for your password again (and your code, with two-step
  sign-in) when you signed in more than 10 minutes ago. Accounts without a
  password confirm at their single sign-on provider. A single sign-on
  sign-in where you typed nothing (the provider remembered you) counts as
  no confirmation, nor does turning on two-step sign-in long after typing
  the password.

### Improved

- **What an update keeps**: from 1.0, an update never breaks your database,
  your scripts, your setup or the links you have sent, and going back stays
  possible with the copy of the database it takes before changing it. What is
  kept, and what is not, is in [docs/compatibility.md](docs/compatibility.md).
- **The Components page opens at once**: when the Tools service is not
  running, the page no longer waits several seconds for it to answer. It shows
  what was last known, says "Checking..." on the components that wait for the
  Tools service, and updates by itself when the check ends.

### Fixed

- `orrby admin reset-password` and `orrby secrets reset` work again (they
  answered "not available" since 0.7.0); see [docs/accounts.md](docs/accounts.md).
- **Sessions**: changing your password or two-step sign-in gives your browser
  a new session cookie (a copy of the old one stops working), and that change,
  a sign-out or a disabled or deleted account stops what the old session still
  had running: nothing it started is saved, and a sign-in begun with the old
  password no longer opens a session. Losing the administrator role stops only
  the administration requests in progress. Revoking an API token stops its
  requests too. Over https, the cookies are
  named `__Host-…`. API answers are no longer kept in the browser's cache.
- **Share links**: after a password change, My account lists the links you
  made in the last 30 days, to turn them off. Without the right to share an
  item, you can only turn its links off. A shared zip stops when its link is
  turned off or gets a new password. One visitor can no longer close a link to
  everyone (an IPv6 connection counts as one visitor), nor cancel other
  people's single sign-ons.
- **Rules set during an upload** apply at its end: a file type refused
  meanwhile is refused, and a token that may only read never finishes an
  upload. A restore from the trash or the history leaves such a file as it is.
- **Mounted spaces**: a `.Trash` folder (a Windows share, a USB disk) is no
  longer taken for the trash, and a `.trash` Orrby did not make blocks
  deleting with a message, named by the storage checkup. Symbolic links are
  no longer shown or followed. Deleting for good no longer leaves empty
  folders or stops at one stuck item; a FIFO no longer hangs a download; a
  failed upload removes only its own file; a failed "Replace" puts the old
  file back.
- **Deleting an account** always shows in the Journal, even when it fails,
  and blocks any other change to that account meanwhile. The last local
  administrator stays one, two administrators cannot delete each other at
  once, and an administrator who loses the role mid-way erases nothing.
- **Directory (AD/LDAP)**: a first sign-in no longer makes anyone an
  administrator (the next sync does, with its brake), and a name Orrby refuses
  or a SID already taken goes to **To link** instead of holding every sync.
- A team or mounted space closed at its root but open below now shows in the
  list, with only the folders that lead to yours.
- **Faster**: a search of two letters (0.5 ms instead of 136 ms beside
  100,000 files), folders in spaces with many access rights (more than three
  minutes before), and folders of 1,000 subfolders (under a second).
- **Components and WebDAV**: a component can no longer set a cookie or clear
  the site's data; a page stored in a space no longer runs through the drive;
  a WebDAV upload under about 16 KB per second is cut. `orrby install`, `orrby
list` and Save on Components no longer wait 5 s without the Tools container.

### Upgrade

- The database moves to schema 37 by itself at start-up, after a copy of it
  (see "Upgrade and roll back" in the README).
- You stay signed in, but your first sensitive action after the update (an
  API token, for example) asks for your password once, and your code with
  two-step sign-in. A single sign-on begun just before the update has to be
  started again.
- Mounted spaces keep their trash: Orrby adopts the `.trash` folder it made
  and marks it (`.trash/.orrby-trash-mark`).
- "Linked accounts without a password" is off until an administrator turns it
  on.
- Going back to 0.7.0 means putting back the copy made by the update: what
  was done since is lost.

## [0.7.0] - 2026-11-27

Orrby with your company directory: sign in with Active Directory or LDAP, or
with single sign-on, and bring in the folder permissions of a Windows share.
Each one is a component you add only if you need it.

### New

- **Directory (Active Directory or LDAP)**: Administration > Components >
  Directory (AD/LDAP). People sign in with their usual name and password, and
  the groups you choose are synced every hour by default, nested groups
  included; a group of the directory can make its members administrators.
  The connection is always encrypted (LDAPS or StartTLS, with your own
  certificate authority if needed), and Test says what is wrong in plain
  words. A sync that would disable many accounts at once is held until an
  administrator applies it. Someone removed or disabled in the directory is
  disabled in Orrby, files kept, and listed "Gone from the directory". Orrby
  never writes to the directory. See [docs/directory.md](docs/directory.md).
- **Names that exist on both sides are never merged**: "To link" lets an
  administrator link, rename or ignore each one. Names such as "admin" or
  "root" are never given to an account from the directory or from single
  sign-on, and one local administrator with a password always stays. Two
  server commands help when locked out: `orrby admin reset-password` and
  `orrby secrets reset`.
- **Single sign-on (OpenID Connect)**: Administration > Components > Single
  sign-on (SSO), with Entra ID, Keycloak, Authentik or another provider.
  Nobody gets in until an access group or a list of accepted email domains
  says who may, and the provider never makes anyone an administrator. The
  sign-in page shows "Sign in with" and the provider's name in each person's
  language, and says why when a sign-in cannot start. Refused sign-ins are in
  the Journal with their reason. It needs `ORRBY_BASE_URL`. See
  [docs/sso.md](docs/sso.md).
- **Link your account to single sign-on**: My account > Single sign-on, with
  your password (and your code) and a new sign-in at the provider; its button
  then opens your account, whether Orrby or the directory created it. My
  account shows which identity is linked.
- **Import the permissions of a Windows share**: run the
  `Export-OrrbyRights.ps1` script on the Windows server, send its file in
  Administration > Components > Import Windows rights, read the preview, then
  apply. Orrby never gives more than Windows does: a refusal becomes a cap
  (nothing, or read only), and a folder that a cap cannot express is locked
  for administrators only. Only a full export without errors is applied, and
  the Journal names each folder that changed. The script has not run on a
  real Windows server yet. See [docs/windows-rights.md](docs/windows-rights.md).
- **Follow the directory's password rule**: with the directory component,
  "Follow the directory's rule" in Administration > Security takes the
  domain's minimum length and complexity for local accounts, kept up to date
  at every sync. The rule of links never follows it.

### Changed

- **Password rules** can now ask for at least 1 to 4 kinds of character out
  of four, next to the kinds they already require by name.
- **The Journal** names only the settings of a component that really changed.

### Upgrade

- The database moves to schema 35 by itself at start-up, after a copy of it
  (see "Upgrade and roll back" in the README).
- Nothing changes until you add one of the three new components. Single
  sign-on needs `ORRBY_BASE_URL` set to the public address of Orrby.
- Your accounts stay as they are. An account of the directory, or a person
  signing in with single sign-on, whose name is already taken in Orrby is
  never merged with it: it waits in "To link", and the local account keeps
  signing in with its Orrby password meanwhile.
- Going back to 0.6.0 means putting back the copy made by the update: what
  the directory and single sign-on brought (accounts, groups, linked
  identities) and the new components are then lost.

## [0.6.0] - 2026-11-26

Orrby for a team: groups and team spaces, permissions per folder, quotas per
person, group and department, file type rules, an audit log, an overview of
the server, personal API tokens, and Orrby as a drive.

### New

- **Groups and team spaces**: Administration > Groups gathers people, and
  Administration > Team spaces gives each department its own space (HR,
  accounting...), with who can open it and at what level. A deleted team space
  can be restored for 30 days, as it was, then it is erased for good.
- **Permissions per folder**: "Permissions" in the menu of a file or a folder
  says who can reach it, for people and groups: drop only, read, edit or full
  control. A folder can stop inheriting from its parent, keeping the current
  access or starting empty. What is inside a folder you cannot open stays out
  of your listings, search, recent files and links, and the folder itself can
  be hidden from those who cannot open it. A click on a person shows the level
  they end up with and where it comes from. Nothing changes before you press
  Save.
- **Quotas**: Administration > Quotas and filtering sets the server's default
  quota, when to warn (at 90 % unless you choose otherwise) and what happens
  when a quota is full: refuse new files, or only warn. A group's quota is the
  default of each of its members, a person's own quota comes first, and a team
  space has its own: a file sent there counts in the space's quota, not in the
  sender's. The My quota block of the Home page says where your quota comes
  from, and a team space near its quota, at it or over it says so at the top
  of its file list (with the figures for those who reach the whole space).
- **File type rules**: the same tab refuses kinds of files, by extension or by
  type, on the whole server, for a group or in one team space; a group or a
  team space can allow again exactly what the server refuses. A refused file
  is refused before it is sent, and the reason is said in plain words.
- **Personal API tokens**: My account > API tokens makes a token for a script
  or for the drive, read only or read and write, ending in 30, 90, 180 days or
  1 year (90 by default), shown once. A token never acts as an administrator
  and never changes rights or passwords, and never makes or changes a link (it
  can disable one). Changing your password, or an administrator resetting it
  or disabling your account, revokes every token of the account;
  administrators see and revoke everyone's tokens.
- **Journal**: Administration > Journal tells who did what (sign-ins, rights,
  settings, refused uploads). It is kept 180 days unless you choose otherwise;
  a shorter retention takes effect only after 7 days, and the CSV export opens
  safely in a spreadsheet.
- **Overview**: Administration now opens on an overview of the server: the
  disk and what was added in 30 days, who takes the most room, what to watch
  (quotas near their limit), the uploads refused in 30 days and the team
  spaces.
- **Orrby as a drive (WebDAV)**: mount your spaces in Windows, macOS or Linux
  with your username and an API token. Files follow the same rules as in the
  app (access, quotas, file types, trash), a file being replaced stays until
  the new one has arrived, a copy cut off midway leaves nothing behind, and
  large folders open quickly. See [docs/webdav.md](docs/webdav.md).

### Changed

- **Password rules**: Administration > Security sets how long a password must
  be and which kinds of characters it needs, for accounts and for links.
  Anyone can change their own password from My account, with the current one;
  every other session and every API token of the account then stop working. An
  administrator changes their own password there too, not from the Users page.
  A session that types a wrong current password five times is signed out, so a
  stolen session can never lock its owner out. A password made before the
  rules is still accepted; once it has been used to sign in, a band on every
  page asks for a new one, until it is changed or closed for the session.
- **Replace in a mounted space** now does what it does elsewhere: the old file
  goes to the space's trash and the new one takes its name (it used to make
  "name (2)").
- **Lighter opening**: the app sends about 4 KiB less JavaScript than 0.5.0
  when it opens, with the team features in.

### Fixed

- **Search and hidden folders**: thousands of matching names in a folder you
  cannot open no longer give you an empty page of results; search skips them
  from the start.
- Deleting a group or an account now also forgets its "Create links" setting,
  so a group created later never inherits it.

### Upgrade

- The database moves to schema 33 by itself at start-up, after a copy of it
  (see "Upgrade and roll back" in the README).
- Shared spaces made before 0.6 had no quota of their own: a file sent to one
  had to fit in the quota of the person who sent it, without counting in it
  afterwards. They are now team spaces with no limit of their own until an
  administrator gives them one in Administration > Team spaces.

## [0.5.0] - 2026-11-25

Links to share a file or a folder with anyone, links to receive files from
anyone, a Devices component to send a file to your other devices, and a
faster explorer.

### New

- **Share with a link**: "Share" in the menu of a file or a folder makes a
  link that works without an account, ending in 1 day, 7 days, 30 days, on a
  date or never, with an optional password and an optional limit of
  downloads. A link's password has at least 8 characters, with an upper-case
  letter, a lower-case letter, a digit and a special character, and the
  dialog says which of them is missing. The person who opens it sees the
  file, or the folder with its sub-folders, can preview and download them,
  and never sees your hidden folders; a link that no longer works shows one
  neutral page. A download counts once per visitor and per file for 6 hours,
  whether they preview it, download it or resume it; on a link with a limit,
  the page of a file shows a button before the preview, because the preview
  counts, and when the last allowed download was just taken the page says
  the link no longer works. A link stops at once when it expires, when you
  can no longer change the item, or when an administrator takes away your
  right to create links. Its address never appears in the server's logs, and
  a disabled link forgets it.
- **Drop links**: the same "Share" menu on a folder can make a link that lets
  anyone send files into it, without an account and without seeing what the
  folder holds or what others sent. It ends in 7 days unless you choose
  otherwise, and can have a password, a number of files and a size per file.
  The person who opens it chooses or drops files, can give a name, and
  watches each file go; a file cut off by a bad connection continues where it
  stopped, only through the same link. The files land in the folder
  ("name (2)" when the name is taken) and count in the quota of the space's
  owner. Each link takes a limited number of new files per hour, holds at
  most 10 uploads in progress and half the free disk, and an upload left
  idle an hour gives its room back; a visitor is told the room left in steps
  of 64 MB, never to the byte, and the name a visitor gives never appears in
  the server's logs.
- **The Shared page** lists your links: copy, change or disable them, see why
  one stopped in plain words, how many downloads a share link had, and for a
  drop link how many files arrived and when, with who sent them and a link to
  each in its folder.
- **Who may create links**: an administrator chooses, on the Users page,
  everyone or only the people allowed, as the server's default and for each
  person; an administrator can see and disable every link.
- **Devices** (a component): send a file from one of your devices to another,
  at once. Every browser signed in to your account is a device, with a name
  you can change. Drop a file on a device in the "Devices" button, or choose
  "Send to..." in a file's menu (the list scrolls when you have many
  devices, and an offline one says when it was last seen); the other device
  is told, shows a preview for pictures, and can save the file in a folder,
  download it or decline it. A device that was closed gets its files when it
  comes back, and a file nobody takes is deleted after 24 hours; while it
  waits, it counts in your quota, and the Devices window lists the files you
  sent that still wait, even after a reload. A send that stops for 2 minutes
  is cut off and frees its room at once; a slow connection that keeps
  sending is never cut. On the Home page, a "Devices" block shows the server
  in 3D with your devices around it, online or not, and the one you are on
  marked: drop a file on a device, or press it and choose the file, and the
  send is shown going through the server. It only appears once Devices is
  added, and "Customize" moves and hides it like the other blocks.

### Improved

- Going back to a folder or opening one again is faster: the folder shows in
  about 70 ms instead of about 110 on a slow computer, and every list draws
  its rows a little faster.

### Fixed

- An upload left idle for an hour no longer holds room on the disk: before,
  someone who announced a big upload and sent nothing kept the room of
  everyone for a day. When it continues, it takes its room back first, and
  is refused if the room went to someone else. A file is also checked
  against the quota again when its last byte arrives, so an upload left
  idle can no longer take you past your quota.
- Sign-in: when the server limits sign-ins, the page says "Too many sign-in
  attempts" and how long to wait, instead of claiming that attempts failed.

### Upgrading from 0.4.0

- The Docker Compose file, `deploy/docker-compose.yml`, has not changed since
  0.4.0: set `ORRBY_IMAGE_TAG=0.5.0` (or keep `latest`), then run
  `docker compose pull` and `docker compose up -d`.
- Orrby copies its database before updating it
  (`orrby-28-to-31-<date>.db` in `/data/backups`) and goes from schema 28 to
  31, which adds tables for the links, the files received through them, the
  permission to create links, and the files a component keeps (the files
  Devices holds while they wait). No file or account changes.
- Who may create links after the update: everyone on an installation made
  "For me and my family", only the people an administrator allows on one
  made "For a team". Change it in Administration > Users.
- A copied link starts with `ORRBY_BASE_URL` when it is set, otherwise with
  the address your browser used. Behind a reverse proxy, set
  `ORRBY_BASE_URL` to the public address, so links work outside your network.
- The update adds no component: add Devices from Administration >
  Components, or with `docker exec orrby orrby install devices`. Each open
  page keeps a connection to the server (a WebSocket): Caddy lets it
  through by itself; with nginx, add `proxy_http_version 1.1;`,
  `proxy_set_header Upgrade $http_upgrade;` and
  `proxy_set_header Connection "upgrade";` to the `location` block.
- Going back to 0.4.0 means restoring the copy, and what was done since is
  lost: links stop working, the list of received files and the devices are
  forgotten, and a file waiting for a device is lost. The files received
  through a drop link stay in storage, but 0.4.0 does not list them. A 0.4.0
  refuses the new database instead of damaging it. Every step:
  [Upgrade and roll back](docs/upgrade.md#from-040-to-050).

## [0.4.0] - 2026-11-22

A Calendar, conversions of pictures, videos and sounds, one zip for a whole
selection, and a panel that shows the longer work Orrby does for you.

### New

- **Calendar**: a new component for your own events, by month, by week or as
  a list of what is coming. An event can last all day or several days, repeat
  every day, week, month or year at the same time even when the clocks
  change, until a day you choose or without end, and you can change or
  delete just one of its repeats. Link it to files and folders, from the
  event or from the file ("+ Link"): they show it in their details. Nobody
  else sees your calendar.
- **Download as a zip**: select several files and folders, or a single
  folder, then Download: one zip, made while it is sent. Only what you may
  open is in it; up to 1,000 selected items, at most 50,000 items and 100 GB
  in all, and two zips per account at once. It works behind a reverse proxy
  too, however many items are selected. Names that Windows refuses or that
  could mislead are made plain, and a zip that cannot be finished stops with
  an error rather than a short file.
- **Convert** (a component): turns a picture into a JPG, PNG or WebP (smaller
  if you ask), a video into an MP4 and a sound into an MP3, saved next to
  the original, which is never changed. It needs the Tools container; the
  conversions run in the Activity panel and count in your quota. Choose
  "Convert..." in the menu of a file, or in the bar above a selection of
  files of the same kind; when it is done, Show opens the folder with the
  result marked for a moment. A conversion that cannot run says why in plain
  words. A picture too large for the memory of the Tools container is
  refused with the limit in megapixels; the documentation says how to give
  the container more memory.
- **Activity panel**: the upload panel is now called Activity. Besides your
  uploads, it shows the longer work Orrby does for you in the background
  (conversions), with its progress, Cancel and Retry,
  and Show to open the folder of the result. Finished work leaves the list
  after a week.
  When a component is removed, its work still waiting shows as unavailable,
  and Retry works once the component is added again.

### Improved

- **A lighter image**: the Orrby image takes about 23 MB on disk, where it took
  30 MB. It no longer carries the package manager of the system it is built
  on, nor the libraries that only that and a download over HTTPS from inside
  the container used. Orrby, its health check and `docker exec orrby orrby ...`
  work as before.

### Fixed

- **Ctrl+click and Shift+click select several files again**: with the mouse,
  each click picked only the row you clicked. Now Ctrl (or Cmd) adds a row to
  the selection or takes it off, and Shift picks everything from the selected
  row to the one you click.

### Upgrading from 0.3.0

- Take the new Docker Compose file, `deploy/docker-compose.yml` (it changed
  in one place since 0.3.0, the memory of the Tools container, see below; keep
  your own `docker-compose.override.yml`), then run `docker compose pull` and
  `docker compose up -d`.
- Orrby copies its database before updating it
  (`orrby-27-to-28-<date>.db` in `/data/backups`) and goes from schema 27 to
  28, which adds one table, for the list of the work shown in Activity. No
  file or account changes. A component you already had updates its own tables
  at the first start; the copy of the database covers that too.
- The update adds no component: add Calendar and Convert from
  Administration > Components, or with
  `docker exec orrby orrby install calendar` and
  `docker exec orrby orrby install convert`.
- Convert needs the Tools container, the one that already makes the posters of
  Video previews: start it with `docker compose --profile outils up -d`. Its
  memory is a ceiling that decides how large a picture can be converted: the
  Compose file of 0.4.0 gives it 1 GB instead of 512 MB, so take the new file
  or change `mem_limit` and `memswap_limit` in yours.
  [The documentation](docs/addons.md#memory-of-the-tools-container) says
  what each value allows and how to raise it.
- The Orrby image no longer has `apk` (the package manager), and its `wget`
  does not speak HTTPS any more: only a command you ran by hand inside the
  container with `docker exec` is concerned. The health check and
  `docker exec orrby orrby ...` work as before.
- Going back to 0.3.0 means restoring the copy, and what was done since is
  lost (the work listed in Activity, calendar events). A 0.3.0 refuses the new
  database instead of damaging it. Every step:
  [Upgrade and roll back](docs/upgrade.md#from-030-to-040).

## [0.3.0] - 2026-11-20

Two-step sign-in, a time machine for your folders, and Reminders.

### New

- **Two-step sign-in**: turn it on in your account, then sign in with your
  password and a 6-digit code from an app on your phone; 10 recovery codes
  help if the phone is lost. An administrator can turn it off for someone
  who lost both, from the Users page.
- **Version history and time machine** (a component): see a folder as it was
  on any day of the last 30 days, and bring back a file, an old version of it,
  or the whole folder. Old versions do not count in your space, and
  Administration > Components sets how long they are kept. It starts recording
  the day it is added.
- **Reminders** (a component): things to do, with a date and a time if you want,
  and a repeat every day, week, month or year that keeps the same time when the
  clocks change. Lists for today, what is planned and what is done, a count of
  the late ones in the menu, search with Ctrl+K, and links to your files and
  folders.

### Improved

- **Linked notes in the viewer**: the Information panel of a file you are
  looking at lists the notes linked to it, with "+ Link", like the explorer.
- **Notes grouped by linked folder** appear at once, without reading each
  note's links one by one.
- **Searching Notes and Reminders stays fast** when many people use them: the
  search looks only through your own.
- **Moving between folders is quicker**: going back to a folder, or opening one
  you have seen before, shows it sooner, on a computer and on a phone.

### Fixed

- **"Add to favorites"** no longer overflows the Information panel.
- **A small file never shows "0 %"** on the Storage page: it reads "< 1 %".
- **Notes have a title in the top bar on phones.**
- **Enter confirms a dialog again**: in a few dialogs (adding a folder that
  already exists on the server, resetting the vault), pressing Enter in a field
  closed the dialog instead of confirming it.

### Upgrading from 0.2.0

- Take the new Docker Compose file, `deploy/docker-compose.yml` (keep your own
  `docker-compose.override.yml`), then run `docker compose pull` and
  `docker compose up -d`.
- Orrby copies its database before updating it
  (`orrby-25-to-27-<date>.db` in `/data/backups`) and goes from schema 25 to 27:
  26 adds two-step sign-in, 27 adds the tables of Version history. They only
  add tables and triggers and change no file or account. On a test server with 300 files it took a fraction of a second.
- The update adds no component: add Version history and Reminders from
  Administration > Components if you want them. Nothing is recorded before
  Version history is added, and adding it takes a moment on a very large
  server.
- A component you already had (Notes, Video previews) updates its own tables
  at the first start; the copy of the database covers that too.
- Going back to 0.2.0 means restoring the copy, and what was done since is
  lost (two-step sign-in, old versions, reminders). A 0.2.0 refuses the new
  database instead of damaging it. Every step:
  [Upgrade and roll back](docs/upgrade.md).

## [0.2.0] - 2026-11-18

Components you add when you need them (the first two: Notes and video
previews), quick search, favorites, a Storage page, and a much faster explorer.

### New

- **Components**: add only what you need, from Administration > Components or
  with the `orrby install` command, without restarting Orrby. Removing one
  keeps its data, unless you choose to erase it.
- **Notes** (a component): private notes with notebooks, tags and pins,
  written in Markdown and saved as you type. A note can be linked to a file or
  a folder, and the file's details show its notes.
- **Video previews** (a component): videos get a picture and their length. It
  needs the Tools container, an optional second container that does this work
  apart from Orrby.
- **Quick search** (Ctrl+K): find a file or a folder by name in all your
  spaces as you type, and run the common commands from the keyboard.
- **Favorites and Recent**: put a star on a file or a folder to find it again;
  Recent lists the files changed lately.
- **Storage page**: see what takes the room (by type, the biggest files and
  folders, a map of the folders), find duplicates and old files, and move them
  to the trash.
- **Your own home page**: choose its blocks and their order; it follows you to
  any browser.
- **The viewer plays audio and video**, shows Markdown files formatted, and
  lists what is inside a ZIP or TAR archive.

### Improved

- **The explorer is much faster.** Most actions show before the server
  confirms them, and on a slow computer a folder of 10,000 files opens in
  about half a second, where 0.1.0 took tens of seconds or made the browser
  crash.
- **Uploading a large folder is faster.**
- **The first scan of a folder that already exists on the server** (movies, a
  NAS) is about three times faster.
- **A component that fails never stops Orrby**: the rest keeps working, and
  Administration says what went wrong.

### Security

- Reviewed before the release: the Tools container answers only Orrby, notes
  have a limit per account so nobody can fill the disk, the size of a shared
  folder no longer gives away the folders hidden from you, and searches and
  refused requests can no longer flood the server or its logs.

### Upgrading from 0.1.0

- Take the new Docker Compose file, `deploy/docker-compose.yml` (keep your own
  `docker-compose.override.yml`), then run `docker compose pull` and
  `docker compose up -d`. To have video previews, run
  `docker compose --profile outils up -d` instead.
- Orrby copies its database before updating it. The first start takes a little
  longer while it builds the search index (about 1 second per 100,000 files).
- The update adds no component: add the ones you want afterwards.
- Thumbnails are now made one at a time by default, to keep the server
  responsive; 0.1.0 made two at a time on a machine with more than two cores.
  `ORRBY_HEAVY_JOBS=2` gives that back.
- Going back to 0.1.0 means restoring that copy, and what was done since is
  lost. Every step: [Upgrade and roll back](docs/upgrade.md).

## [0.1.0] - 2026-11-16

The first version: your own cloud for your files, installed with Docker in a
few minutes.

### New

- **Quick install**: one Docker image (or one program) and a setup wizard in
  the browser. A one-time code printed in the server's logs proves that you
  are the one setting it up.
- **Your files where you want them**: on the server's disk or on S3-compatible
  storage, plus folders that already exist on the server (movies, music, a
  NAS), shown as they are, without copying them.
- **Files**: folders, rename, move, download, and a trash that empties itself
  after 30 days.
- **Uploads that resume**: a large upload goes on where it stopped after a cut.
  When a name is already taken, you choose: replace, keep both, or skip.
- **Previews**: thumbnails of images, and a viewer for images, PDF files, text
  and code.
- **Home page**: the room your files take, by kind, and your recent files.
- **Explorer**: list and grid, several files selected at once, keyboard
  shortcuts, and drag and drop to upload or move.
- **Accounts**: an administrator and users, and sessions that can be ended.
- **In French and English**, with light and dark themes, and on a phone.
- **Documentation**: install, settings, backup and restore, upgrade.

### Security

- Passwords are stored in a form that cannot be read back, failed sign-ins
  are slowed down without locking the account's owner out, and stored secrets
  (such as S3 keys) are encrypted.

### Upgrading

- Before each update that changes the database, Orrby copies it, so you can go
  back. An older Orrby refuses a newer database instead of damaging it.

[Unreleased]: https://github.com/quelquun667/orrby/compare/v1.15.0...HEAD
[1.15.0]: https://github.com/quelquun667/orrby/compare/v1.14.0...v1.15.0
[1.14.0]: https://github.com/quelquun667/orrby/compare/v1.13.2...v1.14.0
[1.13.2]: https://github.com/quelquun667/orrby/compare/v1.13.1...v1.13.2
[1.13.1]: https://github.com/quelquun667/orrby/compare/v1.13.0...v1.13.1
[1.13.0]: https://github.com/quelquun667/orrby/compare/v1.12.1...v1.13.0
[1.12.1]: https://github.com/quelquun667/orrby/compare/v1.12.0...v1.12.1
[1.12.0]: https://github.com/quelquun667/orrby/compare/v1.11.1...v1.12.0
[1.11.1]: https://github.com/quelquun667/orrby/compare/v1.11.0...v1.11.1
[1.11.0]: https://github.com/quelquun667/orrby/compare/v1.10.0...v1.11.0
[1.10.0]: https://github.com/quelquun667/orrby/compare/v1.9.0...v1.10.0
[1.9.0]: https://github.com/quelquun667/orrby/compare/v1.8.0...v1.9.0
[1.8.0]: https://github.com/quelquun667/orrby/compare/v1.7.1...v1.8.0
[1.7.1]: https://github.com/quelquun667/orrby/compare/v1.7.0...v1.7.1
[1.7.0]: https://github.com/quelquun667/orrby/compare/v1.6.0...v1.7.0
[1.6.0]: https://github.com/quelquun667/orrby/compare/v1.5.0...v1.6.0
[1.5.0]: https://github.com/quelquun667/orrby/compare/v1.4.0...v1.5.0
[1.4.0]: https://github.com/quelquun667/orrby/compare/v1.3.0...v1.4.0
[1.3.0]: https://github.com/quelquun667/orrby/compare/v1.2.0...v1.3.0
[1.2.0]: https://github.com/quelquun667/orrby/compare/v1.1.0...v1.2.0
[1.1.0]: https://github.com/quelquun667/orrby/compare/v1.0.0...v1.1.0
[1.0.0]: https://github.com/quelquun667/orrby/releases/tag/v1.0.0
