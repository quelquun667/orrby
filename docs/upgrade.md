# Upgrade and roll back

Last checked: 2026-12-27, with Docker Compose and the `deploy/docker-compose.yml` of `main` (identical to the one of 1.13.2): the published image of 1.13.2 (schema 44) updated to an image of 1.14.0 built from the branch of the release (same core schema, the Calendar and the Reminders from schema 5 to 6), on a server on the local disk, put back to 1.13.2 with the image alone (it starts, but keeps the Calendar and the Reminders in error) and then with the copy of the database taken before the update, and updated again. The published image was pulled and the 1.14.0 one was built locally, so there was no `docker compose pull` of 1.14.0. The trial used the project name `rel1140a` (volume `rel1140a_data`, where yours is `orrby_data`), the container name `rel1140a-orrby` and the port 18960 in place of `orrby` and 8080. "Without Docker" was not run on these images. The sections "From X to Y" below keep the date and the trial of their own update: they were not run again.

## From 1.14.0 to 1.15.0

Last checked: 2026-12-28, with Docker Compose and the `deploy/docker-compose.yml` of 1.14.0 (without the `/etc/localtime` line and without `TZ`), on a host whose zone is Europe/Paris: the published image of 1.14.0, set up "For me and my family" with two accounts, two files and the automatic backup every day at 02:00, updated to an image of 1.15.0 built from the branch of the release with the image alone; then the `/etc/localtime` line added; then the current zone kept and Europe/Paris chosen through the API (`PATCH /api/v1/admin/settings`, what **Save** sends), the notice seen in a browser on Paris time; then put back to 1.14.0 with the image alone (with and without the line) and updated again to 1.15.0. The published image was pulled and the 1.15.0 one was built locally, so there was no `docker compose pull` of 1.15.0. The trial used the project name `rel1150a`, the container name `rel1150a-orrby` and the port 18985 in place of `orrby` and 8080. The Tools container and "Without Docker" were not run.

This version lets an administrator choose the server's time zone ([What changed](../CHANGELOG.md), [Configuration](configuration.md#tz)). **There is no migration**: the schema stays at 44, so Orrby takes no copy of the database. The image grows by 88 KB: 33,184 KB on disk, where 1.14.0 takes 33,096 KB (`du -skx /` in a container of each image).

1. Back up first ([Back up and restore](backup-restore.md)) and note that you run 1.14.0.
2. **Update the image first**: set `ORRBY_IMAGE_TAG=1.15.0`, then `docker compose pull` and `docker compose up -d` (with `--profile outils` when you run the Tools container). Keep your Compose file and your `docker-compose.override.yml` for now.
3. Read the log:

   ```sh
   docker logs orrby | grep -E 'database ready|server time zone|listening'
   ```

   You should see `database ready` with `schema_version` 44, then `server time zone` with `"value":"UTC"` and `"noted":true` on a Docker server that had no `TZ` (the zone it ran in is noted, once), then `orrby listening` with `version` 1.15.0, and no `WARN` or `ERROR`. The logs, the automatic backup and everything else stay at the time they had: in the trial the log times still ended in `Z`, the automatic backup stayed at 02:00 UTC, and the database held two new settings, `server_time_zone` (`UTC`) and `server_time_zone_machine` (the machine's zone at that start, `UTC`). When no automatic backup was written within its period, one runs two minutes after each start, as in 1.14.0, and **Backup** shows that time as the next one until it has run.
4. **Add the line to the Compose file** if you want the server on the host's time: in the `volumes:` of `orrby` (and of `orrby-tools`), `- /etc/localtime:/etc/localtime:ro` ([Configuration](configuration.md#tz); your host has no `/etc/localtime`, or it is a NAS: skip this step and go to the next). Then `docker compose up -d` again. Nothing moves yet: the server keeps the zone noted at step 3, even though the machine now says another one. In the trial the log said `server time zone` with `"value":"UTC"` and `"noted":false`, with no warning, the times stayed in UTC and the backup at 02:00 UTC, while the machine's zone read from the host's file was `CET (UTC+01:00)`. Only the first line, `database ready`, is written before Orrby reads its setting: it has the machine's time (`+01:00` in the trial).
5. Open **Administration** > **About**. When the server's time is not your browser's, a notice says so ("The server is on UTC time, your browser on Paris time.") with a button for the browser's zone and another to keep the current time; the notice goes away once an administrator has chosen a zone or kept the current one, and not before. In **Server time**, pick **Like the machine** or a zone, then **Save**. The confirmation window tells when the next automatic backup will be: it keeps its time (02:00) in the new zone. No restart. In the trial, with a browser on Paris time, **About** showed "The server is on UTC time, your browser on Paris time." with both buttons, and **Backup** the same notice above the automatic backup, with the button for the browser's zone only. Keeping UTC made the notice go away for good and wrote `setting.update` on `server_time_zone_chosen` in the journal (`GET /api/v1/admin/audit`). Choosing Europe/Paris wrote `setting.update` on `server_time_zone` (from `UTC` to `Europe/Paris`) and the log line `server time zone changed` with `"from":"UTC","to":"Europe/Paris"`; from that line on, the log times ended in `+01:00`, and the next automatic backup moved to 02:00 Paris time (01:00 UTC). The name of a backup written in the folder keeps its UTC time (`orrby-backup-20261228T044141Z.orrby`).

If you add the line **before** the first start of 1.15.0 (the Compose file and the image changed together), the server notes the host's zone instead of UTC and follows it at once: the logs and the automatic backup move to the host's time at that first start. Do it in two steps (above) to choose the moment.

What does not change: the Calendar, the Reminders and CalDAV keep the zone of the browser or of the event, your accounts, links, tokens and the API do not change.

To go back to 1.14.0, **the image alone is enough**: set `ORRBY_IMAGE_TAG=1.14.0`, then `docker compose up -d`. In the trial 1.14.0 started on the same database (`schema_version` 44, no `WARN` or `ERROR`; the settings of 1.15.0 bothered nothing). It does not read the setting, so its logs and its automatic backup return to the zone of its machine: with the `/etc/localtime` line still in the Compose file, the host's (log times in `+01:00`, the backup at 02:00 host time); without it, UTC (the backup at 02:00 UTC); `TZ`, when set, wins over both. The schema did not change, so there is no copy to put back. The setting stays in the database, unused, and 1.15.0 reads it again when you update again: back on 1.15.0, even without the line, the log said `server time zone` with `"value":"Europe/Paris"` and the logs and the backup were on Paris time again.

## From 1.13.2 to 1.14.0

Last checked: 2026-12-27, on the images: the published `ghcr.io/quelquun667/orrby:1.13.2` and an image built from the branch of the release for 1.14.0 (Alpine 3.25.1, BusyBox 1.38.0), with Docker Compose (amd64), changing only the image. On a 1.13.2 server set up for oneself and family on the local disk, with an administrator, Alex, the Calendar, the Reminders and CalDAV, and 3 files for Alex. The Calendar held a daily series written in UTC by a device (`DTSTART:20270104T233000Z`, 200 times, with a device `EXDATE:20270630T233000Z`), a weekly one, a monthly one (the first Friday), a series with `TZID=Europe/Paris` and a single event, and, written from the web in a browser on Paris time, an occurrence of the daily series deleted (3 July) and another moved (10 July); the Reminders held a daily series in UTC, a weekly one with `TZID` and a weekly one due in the summer. `up -d` took 0.6 s and `/healthz` answered 198 ms later.

This version reads again the repeating series that a device wrote in UTC ([What changed](../CHANGELOG.md), [CalDAV](caldav.md#time-zones)). **The schema of the core stays at 44**, and **the Calendar and the Reminders migrate** from 0.3.0 to 0.4.0 (their schema goes from 5 to 6: one empty table each, then the series are read again). So **Orrby copies the database first**, and an older version no longer reads the Calendar and the Reminders: going back needs that copy (see the end of this section).

1. Back up first ([Back up and restore](backup-restore.md)) and note that you run 1.13.2.
2. The Compose file has not changed (`deploy/docker-compose.yml` is identical in `v1.13.2` and the release): keep yours and your `docker-compose.override.yml`.
3. Set `ORRBY_IMAGE_TAG=1.14.0`, then `docker compose pull` and `docker compose up -d` (with `--profile outils` when you run the Tools container: its image did not change, 1.14.0 only re-tags it).
4. Read the log:

   ```sh
   docker logs orrby | grep -E 'copying|copied|database ready|UTC series|addon started|listening'
   ```

   You should see, in this order: `database ready` with `schema_version` 44; `database copied before the addons migrate` with `"backup":"/data/backups/orrby-before-component-update-<date>.db"` and `"addons":["reminders","calendar"]` (925,696 bytes in the trial); `reminders: UTC series read again` with `reminders` (the series read) and `left` (the ones left as they were); `calendar: UTC series read again` with `events`, `moved` (the exceptions moved to the right day) and `left`; `addon started` for the Reminders and the Calendar with `version` 0.4.0 (CalDAV stays 0.1.0); `the update of the addons finished: the copy taken before it is kept`; then `orrby listening` with `version` 1.14.0. In the trial: `reminders=2 left=0` and `events=3 moved=2 left=0`, no `copying` line (the core did not migrate), and no `WARN` or `ERROR`.
5. **How long it takes.** The pass runs at start, before Orrby answers, `/healthz` included. In the trial the whole start, from `database ready` to `orrby listening`, took 164 ms, so `/healthz` was never seen silent: a pass over a few series is about 10 ms. A database with many series takes longer (see [CalDAV](caldav.md#time-zones)). Memory at rest was 22.8 to 24.3 MiB a minute after the start. A second start of the same image took 0.4 s, `/healthz` answered 198 ms later, and the log had no `read again` line and no new copy: the pass runs once.
6. **What changes in your data**, in the trial, compared with the values taken on 1.13.2 before the update: of the 8 objects (5 events, 3 reminders), only the daily series of the Calendar changed in CalDAV (its ETag went from `.9` to `.10`): its `EXDATE` written from the web and its `RECURRENCE-ID` went from `T223000Z` to `T233000Z` (the right moment of the series), with a new `DTSTAMP` and `LAST-MODIFIED`. The 7 other objects kept the same text and the same ETag; the reminders kept their text and had only their due dates recalculated (the daily series due 2027-01-04 at 23:30 UTC; the weekly one due in the summer 2027-07-06 at 22:30 UTC). The 3 files kept the same SHA-256.
7. **What you can see.** In 1.13.2 the daily series, written at 23:30 UTC, showed at 00:30 in Paris all year, and the day the device had deleted (1 July) was shown. In 1.14.0 the series is at 01:30 all summer (23:30 UTC), 1 July is gone as the device meant, the occurrence deleted from the web (3 July) is still gone, and the one moved (10 July) is at its place at 08:00 (06:00 UTC).
8. **Tried in a browser on the real binary** (Chromium in French on Paris time, as Alex), on the daily series in UTC: **Save** without changing anything left the text as it was (its ETag counter went up by one, `.10` to `.11`); changing **only the title** kept the `Z`; changing **only the end day** (one day later) kept the `Z` and every occurrence; changing **the start time** made it a series with `TZID=Europe/Paris` (with its `VTIMEZONE`), and the occurrences deleted or moved on their own went, no confirmation box came up, but the form announces it under the fields before you save (tried on a weekly series with one occurrence changed on its own: "The change made on 1 date will be lost", in French). On the monthly series (the first Friday): changing the start time from 00:30 to 00:45 (no midnight crossed) kept it in UTC (`DTSTART:20270101T234500Z`) and its rule `FREQ=MONTHLY;BYDAY=1FR` did not change. On a reminder in UTC: its detail showed the same note, and changing its time made it a series in your zone (`TZID=Europe/Paris`), its `EXDATE` gone.
9. **The API** and the paths behind a reverse proxy do not change. Nothing else changes for your accounts, links or tokens.

To go back to 1.13.2, **the image alone is not enough**, and **the copy is needed**. Checked on 2026-12-27:

- **With the image alone** (`ORRBY_IMAGE_TAG=1.13.2`, then `docker compose up -d`): 1.13.2 starts (`/healthz` 276 ms after `up -d`, `database ready` with `schema_version` 44 because the core did not change), but it keeps the two components in error: `addon in error: Orrby goes on without it` with `schema version 6 is newer than this build's 5` for the Reminders and the Calendar (`"step":"migrations"`), and for CalDAV `none of calendar, reminders is running`. Their API answers `503` with `addon_in_error`, CalDAV answers `503`, and the Calendar and Reminders pages of the web show the page of a server that does not answer. Administration, Components says why. The files and the rest of Orrby worked (3 of 3 SHA-256). Nothing was lost: put 1.14.0 back, or put the copy back as below.
- **With the copy**, as in [Roll back](#roll-back) below (project `rel1140a`, volume `rel1140a_data`; yours: `orrby_data`). The copy is the one of the log, `orrby-before-component-update-<date>.db`, since the core did not migrate:

  ```sh
  docker compose --profile outils stop
  docker run --rm -v orrby_data:/data alpine:3.25 ls -l /data/backups
  COPY=orrby-before-component-update-20261227T161034Z.db
  docker run --rm -e COPY=$COPY -v orrby_data:/data alpine:3.25 sh -c '
    mkdir -p /data/before-rollback &&
    cp /data/orrby.db* /data/before-rollback/ &&
    cp /data/backups/$COPY /data/orrby.db &&
    rm -f /data/orrby.db-wal /data/orrby.db-shm &&
    chown 1000:1000 /data/orrby.db &&
    chmod 600 /data/orrby.db'
  export ORRBY_IMAGE_TAG=1.13.2
  docker compose up -d
  ```

  1.13.2 then started with `database ready` (`schema_version` 44), the two usual warnings of a copy put back (`orphan sweep held` and `calendar sync: the database is older than the storage (a copy put back): a new sync generation, devices load their calendars again`, see [Roll back](#roll-back)), `addon started` for the Reminders and the Calendar with `version` 0.3.0, and answered `/healthz` 157 ms after `up -d`. The values were those of before the update: the text of the 8 objects, the occurrences from June to August 2027 (65, 50 and 6), the 3 reminders and the 3 files (SHA-256) were identical; only the first part of every ETag changed (the new sync generation), so the devices load their calendars again.
- **Updating again** took the same path: the pass read the same series again (`reminders=2 left=0`, `events=3 moved=2 left=0`), took a new copy (`orrby-before-component-update-<new date>.db`, 925,696 bytes), logged `orphan sweep held` (the marker of the storage, see [Roll back](#roll-back)) and gave the same values as the first update, the occurrences included; only the `DTSTAMP` and `LAST-MODIFIED` of the daily series carried the new date.

What was done in the Calendar and the Reminders since the update is lost with the copy.


## From 1.13.1 to 1.13.2

Last checked: 2026-12-27, on the images: the published `ghcr.io/quelquun667/orrby:1.13.1` and an image built from `main` for 1.13.2 (Alpine 3.25.1, BusyBox 1.38.0), with Docker Compose (amd64), changing only the image. On a 1.13.1 server set up for oneself and family on the local disk, with an administrator, Alex, the Notes, the Version history and the Video previews (without the Tools container), a group with Alex in it and **Who can use it** of the Notes set to that group; for Alex 10 files, one of them a text with 2 versions, a share link of a folder and a note: `up -d` took 0.7 s and `/healthz` answered 153 ms later, with no copy of the database and no warning in the log; the API gave the same values as before for every file (same SHA-256), the 2 versions of the text (same ids, same SHA-256), the link and its public page, the note, the components with their lists of who can use them, and the accounts, field by field, with no new field. Image: 33,016 KB on disk (`du -skx /` in the container; 1.13.1: 33,012), under the limit of the project (34,000 KB). Memory a minute after the update: 23 MiB (`docker stats`, 22.8 to 24.9 over 10 seconds).

This version only changes the web part: the first screen loads less JavaScript ([What changed](../CHANGELOG.md)). **There is no migration**: the schema stays at 44.

1. Back up first ([Back up and restore](backup-restore.md)) and note that you run 1.13.1.
2. The Compose file has not changed (`deploy/docker-compose.yml` is identical in `v1.13.1` and `main`): keep yours and your `docker-compose.override.yml`.
3. Set `ORRBY_IMAGE_TAG=1.13.2`, then `docker compose pull` and `docker compose up -d` (with `--profile outils` when you run the Tools container: its image did not change, 1.13.2 only re-tags it).
4. Read the log. **There is no migration**: the schema stays at 44, so Orrby takes no copy of the database (no `copying` line, nothing new in `/data/backups`):

   ```sh
   docker logs orrby | grep -E 'copying|copied|database ready|listening'
   ```

   You should see `database ready` with `schema_version` 44, then `orrby listening` with `version` 1.13.2. The components keep their versions (`addon started`; in the trial Notes 0.1.0, Version history 0.1.0 and Video previews 0.1.0). The trial logged no warning.
5. **What you can see.** Nothing, except when a part of the page cannot be fetched: the upload queue and the file actions (move, name conflicts, the viewer) are now fetched when a gesture needs them, or right after the first paint, instead of with the first screen. On the home page, the JavaScript requested before the first paint went from 304,592 to 265,087 bytes in the trial (bytes on the wire, Chromium, caches off); the Files page still loads them with the page. If these parts cannot be fetched (the network dropped, or Orrby was updated while the page was open), the gesture shows "This action could not start: part of the page did not load. Check your connection and try again." and does nothing; the second time, the banner "A new version of Orrby is online" with **Reload** appears.
6. **Tried in a browser on the real binary** (Chromium, as Alex): **Send** (2 files of 4 MB through the file picker: the panel showed them, the list on screen went from 7 to 9 entries without reloading the page, and the server held the same SHA-256), **New folder**, **Rename** (F2), dragging a row onto a folder, **Move to trash** then **Undo**, the Delete key, then a double click on **Create** after a reload (one folder) and Delete pressed twice (one item in the trash). On the home page, the **Send** button pressed twice quickly opened two pickers and created one file.
7. **The API** and the paths behind a reverse proxy do not change.
8. Nothing else changes for your data, accounts, links or tokens.

To go back to 1.13.1: the schema is the same, so **the image alone** is enough: set `ORRBY_IMAGE_TAG=1.13.1`, then `docker compose up -d`; there is no copy to put back. Checked on 2026-12-27: 1.13.1 answered `/healthz` 145 ms after `up -d`, logged `database ready` with `schema_version` 44 and no warning, took no copy, and gave the same values as before for every file (10 of 10 SHA-256), the 2 versions of the text (same ids), the link and the note. A page of 1.13.2 left open while the image went back to 1.13.1 (the files that load at rest had not been fetched yet, which the browser normally does within a second of the first paint): the first **Send** showed the message above and created nothing, the second showed it again and the banner was there; after **Reload** the page worked with the same data. Updating to 1.13.2 again took no copy either and gave the same values.

## From 1.13.0 to 1.13.1

Last checked: 2026-12-26, on the images: the published `ghcr.io/quelquun667/orrby:1.13.0` and an image built from `main` for 1.13.1 (Alpine 3.25.1, BusyBox 1.38.0), with Docker Compose (amd64), changing only the image. On a 1.13.0 server set up for oneself and family on the local disk, with an administrator, Alex, the Notes, the Version history and the Video previews (without the Tools container), a group with Alex in it and **Who can use it** of the Notes set to that group; for Alex 10 files, one of them a text with 2 versions, a share link of a folder and a note: `up -d` took 0.4 s and `/healthz` answered 159 ms later, with no copy of the database and no warning in the log; the API gave the same values as before for every file (same SHA-256), the 2 versions of the text (same ids, same SHA-256), the link and its public page, the note, the components with their lists of who can use them, and the accounts, field by field, with one new field: `toolsAnswered`. Image: 33,012 KB on disk (`du -skx /` in the container; 1.13.0: 33,008), under the limit of the project (34,000 KB). Memory a minute after the update: 22 MiB (`docker stats`; 55 MiB in the seconds just after, while the checks read every file through the API).

This version waits for a running save before leaving a page, and keeps the last answer of the Tools service on the **Components** page ([What changed](../CHANGELOG.md)). **There is no migration**: the schema stays at 44.

1. Back up first ([Back up and restore](backup-restore.md)) and note that you run 1.13.0.
2. The Compose file has not changed (`deploy/docker-compose.yml` is identical in `v1.13.0` and `main`): keep yours and your `docker-compose.override.yml`.
3. Set `ORRBY_IMAGE_TAG=1.13.1`, then `docker compose pull` and `docker compose up -d` (with `--profile outils` when you run the Tools container: it comes with its own 1.13.1 image; 1.13.1 does not change what is in it, and the trial ran it with the 1.13.0 image).
4. Read the log. **There is no migration**: the schema stays at 44, so Orrby takes no copy of the database (no `copying` line, nothing new in `/data/backups`):

   ```sh
   docker logs orrby | grep -E 'copying|copied|database ready|listening'
   ```

   You should see `database ready` with `schema_version` 44, then `orrby listening` with `version` 1.13.1. The components keep their versions (`addon started`; in the trial Notes 0.1.0, Version history 0.1.0 and Video previews 0.1.0). The trial logged no warning.
5. **Leaving a page while its save runs.** A save that is still running when you click a link, or press Back, no longer loses its answer: a window **Saving** ("You will leave the page as soon as it is done.") with **Stay** opens, and the page is left on its own once everything is saved; a refusal keeps you on the page with its message. Tried in a browser on the real binary: **Who can use it** of the Notes changed from the group to **Everyone**, the answer of the `PUT /api/v1/admin/addons/notes/access` held back 3 seconds, **Save**, then the **Components** link of the breadcrumb: the window opened, the page **Components** opened by itself 2 seconds later, the window closed, and `GET /api/v1/admin/addons` showed the Notes open to everyone.
6. **The Components page keeps the last answer of the Tools service.** While a new check runs, the page shows what the Tools service last answered, and says "Checking the Tools service" only until the first answer after Orrby starts. The trial, without the Tools container, read `GET /api/v1/admin/addons` every 0.5 s for 40 s right after the start, and again 30 s later: `toolsAnswered` was `true` in all 160 reads, `toolsChecking` went `true` for about half a second every 10 seconds, and the Video previews card read "Waiting for Tools" with the command that starts the Tools container, never "Checking". With `docker compose --profile outils up -d` (the Tools image of 1.13.0), `toolsAvailable` became `true` on the first read of the next check, 10 seconds later.
7. **The API** only gains the `toolsAnswered` field, in `GET /api/v1/admin/addons` and in the answer of `POST /api/v1/admin/addons/apply`: `true` once the Tools service has answered since Orrby started. **Behind a reverse proxy**: nothing to change; no path and no method is new.
8. Nothing else changes for your data, accounts, links or tokens.

To go back to 1.13.0: the schema is the same, so **the image alone** is enough: set `ORRBY_IMAGE_TAG=1.13.0`, then `docker compose up -d` (and `docker compose pull` for the Tools image); there is no copy to put back. Checked on 2026-12-26: 1.13.0 answered `/healthz` 258 ms after `up -d`, logged `database ready` with `schema_version` 44 and no warning, took no copy, and gave the same values as before for every file, the 2 versions of the text (same ids), the link and the note, field by field, except the `toolsAnswered` field it does not know. What was done under 1.13.1 stayed: the Notes were still open to everyone. With the Tools container running, the Video previews were `added` and no longer waiting. Updating to 1.13.1 again took no copy either and gave the same values.

## From 1.12.1 to 1.13.0

Last checked: 2026-12-26, on the images: the published `ghcr.io/quelquun667/orrby:1.12.1` and an image built from `main` for 1.13.0 (Alpine 3.25.1, BusyBox 1.38.0), with Docker Compose (amd64), changing only the image. On a 1.12.1 server set up for oneself and family on the local disk, with an administrator, Alex, the Notes, the Version history and the Video previews (without the Tools container), a group with Alex in it and **Who can use it** of the Notes set to that group; for Alex 10 files, one of them a text with 2 versions, a share link of a folder and a note: `up -d` took 0.3 s and `/healthz` answered 151 ms later, with no copy of the database and no warning in the log; the API gave the same values as before for every file (same SHA-256), the 2 versions of the text (same ids, same SHA-256), the link and its public page, the note, the components with their lists of who can use them, and the accounts, field by field, with one new field: `requiredBy` on each component (empty for all 13 in this trial). Image: 33,008 KB on disk (`du -skx /` in the container; 1.12.1: 32,976), under the limit of the project (34,000 KB). Memory a minute after the update: 23 MiB (`docker stats`; 59 MiB in the seconds just after, while the checks read every file through the API).

This version redoes the **Components** page and moves the images to Alpine 3.25 ([What changed](../CHANGELOG.md)). **There is no migration**: the schema stays at 44.

1. Back up first ([Back up and restore](backup-restore.md)) and note that you run 1.12.1.
2. The Compose file has not changed (`deploy/docker-compose.yml` is identical in `v1.12.1` and `main`): keep yours and your `docker-compose.override.yml`.
3. Set `ORRBY_IMAGE_TAG=1.13.0`, then `docker compose pull` and `docker compose up -d` (with `--profile outils` when you run the Tools container: it comes with its own 1.13.0 image).
4. Read the log. **There is no migration**: the schema stays at 44, so Orrby takes no copy of the database (no `copying` line, nothing new in `/data/backups`):

   ```sh
   docker logs orrby | grep -E 'copying|copied|database ready|listening'
   ```

   You should see `database ready` with `schema_version` 44, then `orrby listening` with `version` 1.13.0. The components keep their versions (`addon started`; in the trial Notes 0.1.0, Version history 0.1.0 and Video previews 0.1.0). The trial logged no warning.
5. **The Components page is a catalogue.** **Administration** > **Components** lists the added components apart from the available ones, with a search field and categories, and each component has its own page, `/admin/components/<name>`, with its settings, **Who can use it**, **Remove** and a **Save** bar. How it works: [Components](addons.md#the-catalogue) and [A component's page](addons.md#a-components-page). On the real binary of the trial, `/admin/components`, `/admin/components/notes`, `/admin/components/notes?q=x` and an unknown name such as `/admin/components/nothing` all answer `200` with the page of the application. A save from a page was tried as the page does it, through the API: **Who can use it** of the Notes changed from the group to **Everyone**, then Video previews removed with its data kept; the log shows the `PUT /api/v1/admin/addons/notes/access` and then `addon change applied` for the removal, in that order, and `GET /api/v1/admin/addons` shows both. The lists of who can use each component and the data of the components were kept by the update itself.
6. **The images are built on Alpine 3.25.** The Orrby image weighs 33,008 KB on disk (1.12.1: 32,976) and the Tools image carries ffmpeg 9.1, up from 8.1.4. With the Tools container started from the 1.13.0 image (`docker compose --profile outils up -d`) and the Video previews added again, a small MP4 sent by Alex had its thumbnail 2 seconds later.
7. **The API** only gains the `requiredBy` field of each component in `GET /api/v1/admin/addons`: the added components that need it (removing it puts them in error), `[]` when none. **Behind a reverse proxy**: nothing to change; the new addresses are pages of the application, no API path is new.
8. Nothing else changes for your data, accounts, links or tokens.

To go back to 1.12.1: the schema is the same, so **the image alone** is enough: set `ORRBY_IMAGE_TAG=1.12.1`, then `docker compose up -d` (and `docker compose pull` for the Tools image); there is no copy to put back. Checked on 2026-12-26: 1.12.1 answered `/healthz` 154 ms after `up -d`, logged `database ready` with `schema_version` 44 and no warning, took no copy, and gave the same values as before for every file, including a video sent under 1.13.0, the 2 versions of the text (same ids), the link and the note, field by field, except the `requiredBy` field it does not know. What was done under 1.13.0 stayed: the Notes were still open to everyone, the Video previews were still added, and the Tools container of 1.13.0 kept serving thumbnails (a video sent under 1.12.1 had one 10 seconds later). Updating to 1.13.0 again took no copy either and gave the same values.

## From 1.12.0 to 1.12.1

Last checked: 2026-12-25, on the images: the published `ghcr.io/quelquun667/orrby:1.12.0` and an image built from `main` for 1.12.1, with Docker Compose (amd64), changing only the image. On a 1.12.0 server set up for oneself and family on the local disk, with an administrator, Alex, the Notes and the Version history; for Alex 15 files (1.4 MiB), one of them a text with 3 versions, a share link of a folder and a note: `up -d` took 0.5 s and `/healthz` answered 161 ms later, with no copy of the database and no warning in the log; the API gave the same values as before for every file (same SHA-256), the 3 versions of the text (same ids, same SHA-256), the link and its public page, the note, the components and the accounts, field by field, with no new field. The return to 1.12.0 below was run too. Image: 32,972 KB on disk (`du -skx /` in the container; 1.12.0: 32,852), under the limit of the project, raised from 33,000 to 34,000 KB for this release. Memory at rest a minute after the update, once every file had been read through the API: 58 MiB (`docker stats`), the same as 1.12.0 under the same steps (59 MiB).

This version fixes small points found by a real run of 1.12.0 ([What changed](../CHANGELOG.md)). **There is no migration**: the schema stays at 44.

1. Back up first ([Back up and restore](backup-restore.md)) and note that you run 1.12.0.
2. The Compose file has not changed (`deploy/` is identical in `v1.12.0` and `main`): keep yours and your `docker-compose.override.yml`.
3. Set `ORRBY_IMAGE_TAG=1.12.1`, then `docker compose pull` and `docker compose up -d` (with `--profile outils` when you run the Tools container).
4. Read the log. **There is no migration**: the schema stays at 44, so Orrby takes no copy of the database (no `copying` line, nothing new in `/data/backups`):

   ```sh
   docker logs orrby | grep -E 'copying|copied|database ready|listening'
   ```

   You should see `database ready` with `schema_version` 44, then `orrby listening` with `version` 1.12.1. The components keep their versions (`addon started`; in the trial Notes 0.1.0 and Version history 0.1.0). The trial logged no warning.
5. **The version history comes back after a reset of the vault, without a restart.** With `secret.key` missing, the history answers `503` `addon_in_error`; after `orrby secrets reset` (or the reset from **Administration** > **Storage**) it answers again on its own, with every version, under new version ids. Tried in the container: `secret.key` moved out of `/data` with Orrby stopped, then started: the list of versions of the text answered `503` `addon_in_error`, the log said `secret.key is missing but orrby.db holds 2 secrets`; `docker exec rel1121a-orrby orrby secrets reset --yes` answered `Every secret was erased and a new key made` in 0.1 s, with the container still the same process (same start time); the list answered `200` right after, with the same 3 SHA-256 and 3 new ids (the log says `vault reset: the version history starts again`). On a second server in 1.12.0, the same steps left the history at `503` `addon_in_error` after the reset, until Orrby was restarted. A link to a version copied before the reset no longer opens, in both versions.
6. **`orrby backup check` writes no progress line when its output is not a terminal.** Tried in the container, `docker exec ... orrby backup check --in /data/orrby-backup.orrby | cat`: no `Step:` line, one line `Files: 21 of 21 (2272536 of 2272536 bytes)` before `The backup is complete and readable.` At a terminal, it still shows its progress. `orrby backup` itself, the command that writes the file, still writes its `Step:` and `Files:` lines into a pipe.
7. **The Change storage card and the test objects of S3.** **Change storage** no longer offers **Local storage** while the files are encrypted, and the connection test, the speed probe and the check of the encryption delete what they wrote by its version id, so a versioned bucket keeps nothing of them. Both come from a trial of the built binaries (1.12.0 updated to 1.12.1 on a MinIO bucket with the files encrypted; the screens read in a browser), not from the images, which were tried on the local disk only. The test objects that 1.12.0 left in a versioned bucket stay after the update: they hold random bytes, no file, and can be deleted by hand (`<folder>.orrby-test/` and `<folder>.orrby-probe-*`).
8. **Behind a reverse proxy**: nothing to change. No path and no method is new.
9. Nothing else changes for your data, accounts, links or tokens.

To go back to 1.12.0: the schema is the same, so **the image alone** is enough: set `ORRBY_IMAGE_TAG=1.12.0`, then `docker compose up -d`; there is no copy to put back. Checked on 2026-12-25: 1.12.0 answered `/healthz` 226 ms after `up -d`, logged `database ready` with `schema_version` 44 and no warning, took no copy, and gave the same values as before for every file, the 3 versions of the text (same ids), the link and the note, field by field; a file uploaded under 1.12.1 was still there, with the same content. Nothing done under 1.12.1 is lost, but 1.12.0 has its small defects back (the history stays in error after a reset of the vault until a restart). Updating again to 1.12.1 took no copy either and gave the same values.

## From 1.11.1 to 1.12.0

Last checked: 2026-12-18, on the images: the published `ghcr.io/quelquun667/orrby:1.11.1` and an image built from `main` for 1.12.0, with Docker Compose (amd64), changing only the image, on two 1.11.1 servers set up for oneself and family.

On the local disk, with an administrator, Alex, the Notes, and for Alex 15 files (6.3 MiB, one of them 4 MiB), a share link of a folder, a note and an API token: `up -d` took 0.3 s and `/healthz` answered 186 ms later; the log went from the copy of the database to `orrby listening` in 143 ms, with no warning. The API gave the same values as before for every file (same SHA-256), the link and its public page, the note, the components and the accounts, field by field, with no new field, and the token still worked. On the local disk, `GET /api/v1/admin/storage` gives `encryption` as `null`, and **Administration** > **Storage** has no encryption section. Image: 32,852 KB on disk (`du -skx /` in the container; 1.11.1: 32,320): only the binary grew, by 532 KiB. Memory at rest a minute after the update: 22 MiB (`docker stats`).

On an S3 bucket (MinIO, without versioning), with an administrator, Alex, and for Alex 10 files (5.2 MiB, one of them 4 MiB, and a text holding a marker string) and a share link of a folder: the same log, with `storage ready` at `kind` `s3`, and the same values for every file and the link. The encryption read `off`, and every object of the bucket, read raw, was in the clear, the marker in one of them. The encryption was then turned on through the API, as the screen does it (check, recovery key, start): it read `on` 1 s later, with 10 objects and 5,460,018 bytes done and no problem; every object that holds a file then started with `age-encryption.org/v1`, the marker was in none, and the API and the share link gave the same SHA-256 as before. Turned off, it read `off` 1 s later, every object was in the clear again, and the SHA-256 were the same. Both ways back below were run too.

This version can encrypt the files of an S3 bucket ([Encryption](files.md#encryption)). **This update migrates**, and only adds: the schema goes from 43 to 44 (the state of the encryption, its progress and the list of the files it has handled; no existing row is rewritten). Orrby takes a copy of the database first, as for any migration. **Nothing is encrypted after the update**: the encryption is off, the files stay as they are, and an administrator turns it on, or not, in **Administration** > **Storage**. **There is nothing to do.**

1. Back up first ([Back up and restore](backup-restore.md)) and note that you run 1.11.1.
2. The Compose file does not change: set `ORRBY_IMAGE_TAG=1.12.0`, then `docker compose pull` and `docker compose up -d`.
3. Read the log: `docker logs orrby | grep -E 'copying|copied|database ready|listening'`. You should see the copy `orrby-43-to-44-<date>.db`, then `database ready` with `schema_version` 44, then `orrby listening` with `version` 1.12.0. In the trial: `copying the database before migrating` (`from_schema` 43, `to_schema` 44), `database copied before migrating` with `orrby-43-to-44-<date>.db`, `database ready` with `schema_version` 44, `storage ready` with `kind` `local` (or `s3`), the components started at the same versions as before (Notes 0.1.0), then `orrby listening` with `version` 1.12.0.
4. With S3 storage, the encryption is off after the update (in the trial its state read `off` and every object of the bucket was still in the clear): nothing is encrypted until an administrator turns it on in **Administration** > **Storage**. On the local disk that page has no encryption section.

**Going back to 1.11.1 needs the copy** of the database (`orrby-43-to-44-<date>.db`), as for any migration. Started on the database at schema 44, 1.11.1 stops with:

```
database schema 44 comes from a newer version of Orrby (this one knows up to 43)
```

**To go back to 1.11.1 you need the copy.** The image alone refuses the database at schema 44 and changes nothing: in the trial, on the local disk, `up -d` with the 1.11.1 image gave `Restarting (1)` in `docker compose ps` (7 restarts in 12 seconds), with `database schema 44 comes from a newer version of Orrby (this one knows up to 43): run that newer version, or restore a copy from /data/backups: see "Upgrade and roll back" in the README`, and the database kept the same SHA-256. Stop it with `docker compose stop orrby`.

**If you turned the encryption on after the update, turn it off first**: **Administration** > **Storage**, **Turn off**, and wait until the page says the files are stored in the clear again (the state `off`). **Then** put the copy back: a 1.11.1 does not know the key, and it would find the files of the bucket encrypted and unreadable. If the encryption was never turned on, there is nothing more to do.

Then follow [Roll back](#roll-back) as written, with the copy `orrby-43-to-44-<date>.db` dated just before the update: it puts the copy back, so **everything done since the update is lost**.

- On the local disk, checked on 2026-12-18: the copy put in place in 0.25 s, 1.11.1 answered `/healthz` 159 ms after `up -d`, with `database ready` at schema 43 and `orrby listening` with `version` 1.11.1, and gave the same values as before the update for every file (same SHA-256), the share link and its public page, the note and the token. A file uploaded under 1.12.0 was gone (`404`). The log said `orphan sweep held` and `calendar sync: the database is older than the storage (a copy put back): a new sync generation, devices load their calendars again`, both expected (see [Roll back](#roll-back)). Updating to 1.12.0 again took a new copy (a second `orrby-43-to-44-<date>.db`), migrated again (schema 44) and gave the same values; the log said `orphan sweep held` once more, as expected: the marker still names the database set aside in `/data/before-rollback/`.
- On S3, checked on 2026-12-18 on the bucket above, after the encryption was turned on and then off under 1.12.0: the copy put in place in 0.6 s, 1.11.1 answered `/healthz` 93 ms after `up -d`, with `database ready` at schema 43 and `storage ready` at `kind` `s3`, and gave the same SHA-256 as before the update for every file, through the API and through the share link; every object of the bucket was in the clear. The log said the same two expected lines.

The way back with the encryption still on was not tried. If the copy was put back before the encryption was turned off, the files in the bucket are still encrypted and Orrby cannot read them: the recovery key reads them one object at a time ([Encryption](files.md#the-recovery-key)), which is why it must be kept. A backup made before the update, restored on a 1.11.1, is the other way back ([Back up and restore](backup-restore.md#encrypted-files-and-backups)).

## From 1.11.0 to 1.11.1

Last checked: 2026-12-16, on the images: the published `ghcr.io/quelquun667/orrby:1.11.0` and an image built from `main` for 1.11.1, with Docker Compose (amd64), changing only the image. On a 1.11.0 server set up for oneself and family on the local disk, with an administrator, Alex, the Notes, the Calendar, the Reminders and Calendar sync; for Alex 15 files, among them a folder `3d` with `cube.obj` (two materials, `mtllib cube.mtl`), `cube.mtl` (red and blue) and `secret.txt`, a share link of that folder, a note, and over CalDAV (with an API token) a daily series with a date-only exception (`EXDATE;VALUE=DATE`) and three reminders: `up -d` took 0.3 s and `/healthz` answered 143 ms later, with no copy of the database and no warning in the log; the API gave the same values as before for every file (same SHA-256), the link and its public page, the note, the 9 occurrences of the series over 10 days, the reminders and the components, field by field, with no new field, and the four CalDAV ETags stayed the same. The return to 1.11.0 below was run too. Image: 32,320 KB on disk (`du -skx /` in the container; 1.11.0: 32,300). Memory at rest a minute after the update: 23 MiB (`docker stats`).

This version fixes the Calendar, the Reminders and Calendar sync, Entra ID, the setup code and the forms, and the 3D preview shows the colours of an OBJ ([What changed](../CHANGELOG.md)). **There is no migration**: the schema stays at 43.

1. Back up first ([Back up and restore](backup-restore.md)) and note that you run 1.11.0.
2. The Compose file has not changed (`deploy/` is identical in `v1.11.0` and `main`): keep yours and your `docker-compose.override.yml`.
3. Set `ORRBY_IMAGE_TAG=1.11.1`, then `docker compose pull` and `docker compose up -d` (with `--profile outils` when you run the Tools container).
4. Read the log. **There is no migration**: the schema stays at 43, so Orrby takes no copy of the database (no `copying` line, nothing new in `/data/backups`):

   ```sh
   docker logs orrby | grep -E 'copying|copied|database ready|listening'
   ```

   You should see `database ready` with `schema_version` 43, then `orrby listening` with `version` 1.11.1. The components keep their versions (`addon started`; in the trial Notes 0.1.0, Reminders 0.3.0, Calendar 0.3.0 and Calendar sync 0.1.0). The trial logged no warning.
5. **The 3D preview shows the colours of an OBJ**, from the `.mtl` file its `mtllib` line names, in the same folder. The viewer reads it through the route of the files next to a 3D model (`GET /api/v1/nodes/<id>/related?path=`, and the same under a share link once the link has opened the model's `/content`). For an OBJ, that route now gives only a `.mtl` of its own folder, of 1 MiB at most; a glTF keeps reading the files it names. In the trial, for `cube.obj`: signed in, `cube.mtl` answered `200` and `secret.txt` `404`; through the share link of the folder, after the `/content` of the OBJ, the same. Opening the OBJ counted one download on the link, reading its `.mtl` none. On 1.11.0, an OBJ got nothing from that route (`404` for both files), and the preview showed it in its neutral colour.
6. **Importing an export again with Merge** no longer rewrites what a phone or computer wrote. In the trial, the export of Alex's reminders, imported again with Merge, answered `{"added":0,"updated":0,"unchanged":3,...}`, and the events `{"added":0,"updated":0,"unchanged":1,...}`; the four CalDAV ETags stayed the same, so the devices have nothing to download again. The same on the 1.11.0 server answered `"updated":3` and `"updated":1`, and all four ETags and texts changed.
7. **Behind a reverse proxy**: nothing to change. No path and no method is new.
8. Nothing else changes for your data, accounts, links or tokens.

To go back to 1.11.0: the schema is the same, so **the image alone** is enough: set `ORRBY_IMAGE_TAG=1.11.0`, then `docker compose up -d`; there is no copy to put back. Checked on 2026-12-16: 1.11.0 answered `/healthz` 159 ms after `up -d`, logged `database ready` with `schema_version` 43 and no warning, took no copy, and gave the same values as before for every file, the link, the note, the occurrences, the reminders and the CalDAV ETags, field by field; a file uploaded under 1.11.1 was still there, with the same content. Nothing done under 1.11.1 is lost, but 1.11.0 shows OBJ files in their neutral colour again, and its Merge rewrites what it imports. Updating again to 1.11.1 took no copy either and gave the same values.

## From 1.10.0 to 1.11.0

Last checked: 2026-12-15, with the binaries of 1.10.0 and 1.11.0 and a stand-in for Microsoft, on a database of 1.10.0 that held local accounts and an SSO account; not with Docker Compose, and not on a real Entra tenant.

Then on 2026-12-16, on the images: the published `ghcr.io/quelquun667/orrby:1.10.0` and an image built from `main` for 1.11.0, with Docker Compose (amd64), changing only the image. On two 1.10.0 servers set up for a team on the local disk, with an administrator, Alex and Sam, a local group with Alex, the Notes, the Calendar and the Version history; for Alex 20 files (three images; the second server had 10), a file replaced twice (three versions), a file in the trash, a folder with a share link, a note and an event; and a server backup made under 1.10.0 with a passphrase: `up -d` took 0.45 s and `/healthz` answered 174 ms later; the log went from the copy of the database to `orrby listening` in 139 ms, with no warning. The API gave the same values as before for every file (same SHA-256), the three versions, the trash, the share link and its public page, the note, the event, the accounts, the group and the components, field by field, with no new field; the backup made under 1.10.0 was still listed; Alex and Sam signed in with their passwords; and **Components** offered Entra ID, not added. Image: 32,300 KB on disk (`du -skx /` in the container; 1.10.0: 32,052): only the binary grew, by 244 KiB. Memory at rest a minute after the update: 24 MiB (`docker stats`).

Entra ID was then added on the images, with no Entra tenant: the Compose file of the trial pointed the names of Microsoft's servers (the eight of the four clouds) at `127.0.0.1` with `extra_hosts`, so every request stopped inside the container. With Directory (AD/LDAP) added, adding Entra ID was refused (`addon_one_directory`, nothing changed); removing Directory and adding Entra ID in the same plan worked. Entra ID needs the SSO component: added through the API without it, Entra ID stayed in error (`sso is not running`), and adding the SSO afterwards did not start it by itself; adding Entra ID again then started it without a restart, as for any component in error ([A component in error](addons.md#a-component-in-error)), and added together with the SSO, it started at once. With a made-up tenant, application, group and client secret, **Test** stopped at step 1 after 31 s: Microsoft Entra ID did not answer (`entra_unreachable`); the group search said that the search did not work; and each sync, the first one started by itself once the secret was saved and then **Sync now**, failed the same way (`lastError` `entra_unreachable`, `failures` 1, then 2), with no account changed: Alex and Sam still signed in with their passwords. With the secret set to expire ten days later, the banner of the secret showed at the top of the Administration pages for the administrator, and nowhere for Alex. `docker stats` read 59 MiB once on the first server, with Entra ID added and failing, after screenshots, against 21 MiB on the second server without Entra ID. Measured again without Docker on six servers started together, Entra ID made no difference at rest: every server, the one without a component included, peaked at about 100 MB right after its setup (the passwords are hashed with 19 MiB each) and was back to 42 to 46 MB within five minutes, 15.8 to 17.0 MB of it anonymous memory with or without Entra ID.

You can now sync the people and groups of Microsoft Entra ID ([Connect Microsoft Entra ID](entra.md)). **This update migrates**, and only adds: the schema goes from 42 to 43 (a column that says which kind of directory made an account or a group, and a few for the guests of Entra ID; no existing row is rewritten, and every account and group of today reads LDAP). Orrby takes a copy of the database first, as for any migration. **If you use Directory (AD/LDAP) or the SSO, nothing changes for you and there is nothing to do.** Entra ID is a component: it does nothing until an administrator adds it.

1. Back up first ([Back up and restore](backup-restore.md)) and note that you run 1.10.0.
2. The Compose file does not change: set `ORRBY_IMAGE_TAG=1.11.0`, then `docker compose pull` and `docker compose up -d`.
3. Read the log: `docker logs orrby | grep -E 'copying|copied|database ready|listening'`. You should see the copy `orrby-42-to-43-<date>.db`, then `database ready` with `schema_version` 43. In the trial: `copying the database before migrating` (`from_schema` 42, `to_schema` 43), `database copied before migrating` with `orrby-42-to-43-<date>.db`, `database ready` with `schema_version` 43, `storage ready` with `kind` `local`, the components started at the same versions as before (Notes 0.1.0, Calendar 0.3.0, Version history 0.1.0), then `orrby listening` with `version` 1.11.0.

**Going back to 1.10.0 needs the copy** of the database (`orrby-42-to-43-<date>.db`), as for any migration. Started on the database at schema 43, 1.10.0 stops with:

```
database schema 43 comes from a newer version of Orrby (this one knows up to 42)
```

Follow [Roll back](#roll-back): it puts the copy back, so **everything done since the update is lost**. If you added Entra ID, that includes the component and its settings, the accounts and groups it created, and their links to the SSO. The people of Entra ID can no longer sign in until you update again, add Entra ID with its settings and client secret once more, and sync.

**To go back to 1.10.0 you need the copy.** The image alone refuses the database at schema 43 and changes nothing: in the trial, `ORRBY_IMAGE_TAG=1.10.0 docker compose up -d` gave exit code 1 and `Restarting (1)` in `docker compose ps` (9 restarts in about 30 seconds), with `database schema 43 comes from a newer version of Orrby (this one knows up to 42): run that newer version, or restore a copy from /data/backups: see "Upgrade and roll back" in the README`, and the database kept the same SHA-256. Stop it, then follow [Roll back](#roll-back) as written, with the copy `orrby-42-to-43-<date>.db` dated just before the update. Checked on 2026-12-16 on the second server, after Entra ID and the SSO had been added and set under 1.11.0 and a file uploaded: the copy put in place in 0.24 s, 1.10.0 answered `/healthz` 118 ms after `up -d`, with `database ready` at schema 42, and gave the same values as before the update for every file (same SHA-256), the versions, the trash, the share link, the note, the event, the accounts and the group, field by field. The backup made under 1.10.0 was still listed. The log said `orphan sweep held` and `calendar sync: the database is older than the storage (a copy put back): a new sync generation, devices load their calendars again`, both expected (see [Roll back](#roll-back)). **What was done since the update is lost**: the file uploaded under 1.11.0 was gone (`404`), and neither Entra ID nor the SSO was on **Components** any more, settings included. Updating to 1.11.0 again took a new copy (a second `orrby-42-to-43-<date>.db`), migrated again (`database ready` at schema 43), and gave the same values as 1.10.0 just before; Entra ID was offered on **Components**, not added, and had no settings. The log said `orphan sweep held` once more, as expected: the marker still names the database set aside in `/data/before-rollback/`. With no Entra tenant, the accounts and links of Entra ID were not checked on the images; with the binaries and the stand-in for Microsoft, they were gone after the roll back, as said above.

## From 1.9.0 to 1.10.0

Last checked: 2026-12-13, without Docker, with the published binary of 1.9.0 (linux amd64) replaced by a binary built from the branch of this version, on the same data folder: the copy of the database before the migration was made (`orrby-41-to-42-<date>.db`, schema 41 to 42) and every file read the same, on the local disk; the files were then moved to an S3 storage (MinIO). Before the old storage was erased, 1.9.0 was put back with that copy: it read every file of before the update from the local disk, held its sweep and erased nothing, on the disk or in the bucket; then 1.10.0 was started again on its own database, and every file read the same.

Then on 2026-12-14, on the images: the published `ghcr.io/quelquun667/orrby:1.9.0` and an image built from `main` for 1.10.0, with Docker Compose (amd64), changing only the image. On two 1.9.0 servers set up for oneself and family on the local disk, with an administrator, Alex, the Notes, the Calendar and the Version history; for Alex 30 files (five images, three files of 40 MB; the second server had the same without the three large files, 27 files), a file replaced twice (three versions), a file in the trash, a folder with a share link, a note and an event; and a server backup made under 1.9.0 with a passphrase: `up -d` took 0.4 s and `/healthz` answered 133 ms later; the log went from the copy of the database to `orrby listening` in 90 ms, with no warning. The API gave the same values as before for every file (same SHA-256), the three versions, the trash, the share link and its public page, the note and the event, field by field, with no new field; the backup made under 1.9.0 was still listed, with the same size, as protected by a passphrase; and `GET /api/v1/admin/storage` answered `move: null` and `old: null`. The change of storage was then run in the container (step 5). Image: 32,052 KB on disk (`du -skx /` in the container; 1.9.0: 31,512): only the binary grew, by 544 KiB. Memory at rest a minute after the update: 21 to 23 MiB (`docker stats`).

You can now change the storage after the installation ([Change storage](files.md#change-storage)). **This update migrates**, and only adds: the schema goes from 41 to 42 (the tables of the storage move, no existing table is rewritten). Orrby takes a copy of the database first, as for any migration (`database copied before migrating` in the log, in `/data/backups`). The components do not change.

1. Back up first ([Back up and restore](backup-restore.md)) and note that you run 1.9.0.
2. The Compose file does not change: set `ORRBY_IMAGE_TAG=1.10.0`, then `docker compose pull` and `docker compose up -d`.
3. Read the log: `docker logs orrby | grep -E 'copying|copied|database ready|listening'`. You should see the copy `orrby-41-to-42-<date>.db`, then `database ready` with `schema_version` 42. In the trial: `copying the database before migrating` (`from_schema` 41, `to_schema` 42), `database copied before migrating` with `orrby-41-to-42-<date>.db`, `database ready` with `schema_version` 42, `storage ready` with `kind` `local`, the components started at the same versions as before (Notes 0.1.0, Calendar 0.3.0, Version history 0.1.0), then `orrby listening` with `version` 1.10.0.
4. Nothing else to do. The storage stays as it was, and nothing moves until an administrator starts a change.
5. **The change of storage**, checked on the images on the first server, from the local disk to a bucket of an S3 service (MinIO) that listened on the gateway of the Compose network, with the folder `orrby/`. The test of the connection passed every check and counted 38 objects (129 MB: the files, the old versions, the file in the trash and five thumbnails). The copy was paused after its first objects; `docker exec rel1100a-orrby orrby storage status` printed `Storage move: paused (by an administrator)`, `From: local disk`, `To: S3 (rel1100-a)`, `Files: 7 / 38`, `Data: 1 / 129 MB`. After **Resume**, `docker compose restart` during the copy (8 objects of 38): Orrby answered `/healthz` 0.1 s after the restart, still `copying` at 8 of 38, and switched 1.6 s later. Every file read the same after the switch, and after a second restart. **Erase the old storage…** ended in `old_deleted` in 0.3 s: `/data/files` in the volume then held no file, only its empty folders `objects`, `thumbs` and `tmp` (the copied files, the marker and the file `orrby-move-fence-1` Orrby writes at the switch were erased; nothing else was there). Every file read the same from S3. Then back from S3 to the local disk of the container: switched in 1.5 s, every file read the same, from `/data/files/objects/<two characters>/<id>` and `/data/files/thumbs/<two characters>/<id>` as at setup, owned by uid 1000 (files `0600`, folders `0750`). **Forget the old storage…** ended in `old_forgotten`, and the bucket kept its 40 objects: the 38 copies, the marker `orrby/00000000-0000-0000-0000-000000000000` and `orrby/orrby-move-fence-2`. Every file still read the same.

**Going back to 1.9.0 needs the copy**, as for any migration: follow [Roll back](#roll-back) with `orrby-41-to-42-<date>.db`. Two cases are specific to the storage:

- **After a change of storage.** The copy remembers the **old** storage: going back puts Orrby on the old storage again, and **everything done since the update is lost**, including the files that exist only on the new storage. If you erased the old storage, the older version finds no file at all: do not erase it before you are sure you will not go back. While the old storage is kept, the marker `00000000-0000-0000-0000-000000000000` on it keeps its token: nothing is erased there, as in the roll back below.
- **During a copy.** Before going back to 1.9.0 while a change of storage copies (before its switch), cancel it first: **Cancel** in Administration > Storage, or `orrby storage cancel --yes`. Otherwise the copies already made stay on the new storage, which 1.9.0 does not know, and a later change to that storage is refused (`target_not_empty`).

**To go back to 1.9.0 you need the copy.** The image alone refuses the database at schema 42 and changes nothing: in the trial, `ORRBY_IMAGE_TAG=1.9.0 docker compose up -d` gave exit code 1 and `Restarting (1)` in `docker compose ps` (9 restarts in 32 seconds), with `database schema 42 comes from a newer version of Orrby (this one knows up to 41): run that newer version, or restore a copy from /data/backups: see "Upgrade and roll back" in the README`, and the database kept the same SHA-256. Stop it, then follow [Roll back](#roll-back) as written, with the copy `orrby-41-to-42-<date>.db` dated just before the update. Checked on 2026-12-14 on the second server, which never changed its storage: the copy put in place in 0.23 s, 1.9.0 answered `/healthz` 131 ms after `up -d`, with `database ready` at schema 41, and gave the same values as before the update for every file (same SHA-256), the versions, the trash, the share link, the note and the event, field by field. The backup made under 1.9.0 was still listed. The log said `orphan sweep held` and `calendar sync: the database is older than the storage (a copy put back): a new sync generation, devices load their calendars again`, both expected (see [Roll back](#roll-back)). **What was done since the update is lost**: a file uploaded under 1.10.0 was gone (`404`); its content stays in the storage, which the marker protects, until you remove the marker as [Roll back](#roll-back) says. Updating to 1.10.0 again took a new copy (a second `orrby-41-to-42-<date>.db`), migrated again (`database ready` at schema 42), and gave the same values as 1.9.0 just before; the log said `orphan sweep held` once more, as expected: the marker still names the database set aside in `/data/before-rollback/`.

## From 1.8.0 to 1.9.0

Last checked: 2026-12-13, on the images: the published `ghcr.io/quelquun667/orrby:1.8.0` and an image built from `main` for 1.9.0, with Docker Compose (amd64), changing only the image. On a 1.8.0 server set up for oneself and family, with an administrator, Alex, Calendar, Reminders and Calendar sync; for Alex a weekly series with one occurrence moved and one cancelled (sent over CalDAV), two single events, three reminders of which one done, an event linked to a file, a folder of three files with a share link; and a server backup made under 1.8.0 with a passphrase: `up -d` took 0.4 s and `/healthz` answered 139 ms later; the log went from the copy of the database to `orrby listening` in 127 ms, with no warning. The API gave the same values as before for every event and its exceptions, every reminder, the link of the event, every file (same SHA-256), the share link and its public page, field by field; the only new fields are `calendarId` and `level` on events, `listId` and `level` on reminders. Over CalDAV, the ETags, the sync tokens and the bodies of `events/` and `reminders/` stayed the same, and the sync token of before, given to `REPORT sync-collection`, answered `207` with no change and the same token. The backup made under 1.8.0 was still listed, with the same size, as protected by a passphrase. Image: 31,512 KB on disk (`du -skx /` in the container; 1.8.0: 31,028). Memory at rest a minute after the update: 15 to 17 MiB (`docker stats`; 62 MiB just after the Calendar pages of step 5 were opened).

Several calendars and lists of reminders, shared between people ([Sharing a calendar or a list](teams.md#sharing-a-calendar-or-a-list)). **This update migrates**: the schema goes from 40 to 41 (the table of shares), and the Calendar and Reminders components migrate too: they go from 0.2.0 to 0.3.0, with new tables for calendars and lists. Orrby takes a copy of the database first, as for any migration (`database copied before migrating` in the log, in `/data/backups`).

1. Back up first ([Back up and restore](backup-restore.md)) and note that you run 1.8.0.
2. The Compose file does not change: set `ORRBY_IMAGE_TAG=1.9.0`, then `docker compose pull` and `docker compose up -d`.
3. Read the log: `docker logs orrby | grep -E 'copying|copied|database ready|addon started|listening'`. You should see the copy, then `database ready` with `schema_version` 41. In the trial: `copying the database before migrating` (`from_schema` 40, `to_schema` 41), `database copied before migrating` with `orrby-40-to-41-<date>.db`, `database ready` with `schema_version` 41, `database copied before the addons migrate` naming the same file (the components use the core's copy), `addon started` for Reminders and Calendar at 0.3.0 (Calendar sync stays at 0.1.0), then `the update of the addons finished: the copy taken before it is kept` and `orrby listening` with `version` 1.9.0.
4. **What your people find:** each account's calendar and list of reminders become its first calendar and first list, with all their events and reminders, their links to files and their sync state. Nothing is shared until someone shares it. Phones and computers keep syncing the same addresses, with the same sync state and ETags: a device that synced before the update reloads nothing. One thing a device does see: a calendar or list that was never given a colour on the device now comes with its colour in Orrby (teal unless someone changed it), where 1.8.0 sent none, so its colour may change on the device. In the trial, Alex's calendar and list became the first ones, with an empty name (shown as "Calendar" and "Reminders" in the pages) and teal; `events/` and `reminders/` came with `calendar-color` `#0E7490FF`, which 1.8.0 did not send.
5. **Sharing**, checked after the update: a second calendar made by Alex, with one event, shared with the administrator to read. The administrator saw it in the Calendar page under **Shared with me** ("<name>, alex"), and over CalDAV as `e-<id>/` named "<name> (alex)", with the `read` privilege only; a `PUT` there answered `403` with `need-privileges` (`bind`) and `caldav_read_only`, and wrote nothing.
6. **The archive "Export all my data"** is now of format 2 (one file per calendar and list). An archive of 1.8.0 can still be imported; an archive of 1.9.0 cannot be imported by 1.8.0 (it answers that the format is unknown). Not run on the images.

**To go back to 1.8.0 you need the copy.** The image alone refuses the database at schema 41 and changes nothing: in the trial, `ORRBY_IMAGE_TAG=1.8.0 docker compose up -d` gave exit code 1 and `Restarting (1)` in `docker compose ps` (7 restarts in 12 seconds), with `database schema 41 comes from a newer version of Orrby (this one knows up to 40): run that newer version, or restore a copy from /data/backups: see "Upgrade and roll back" in the README`, and the database kept the same SHA-256. Stop it, then follow [Roll back](#roll-back) as written, with the copy `orrby-40-to-41-<date>.db` dated just before the update: the components took no copy of their own, their log line names that same file. Checked on 2026-12-13: the copy put in place in 0.24 s, 1.8.0 answered `/healthz` 90 ms after `up -d`, with `database ready` at schema 40 and Calendar and Reminders at 0.2.0, and gave the same values as before the update for every event, exception, reminder, link, file and the share link, field by field. The backup made under 1.8.0 was still listed. The log said `orphan sweep held` and `calendar sync: the database is older than the storage (a copy put back): a new sync generation, devices load their calendars again`, both expected (see [Roll back](#roll-back)): the ETags and sync tokens of `events/` and `reminders/` changed their first part, the bodies stayed the same, and the sync token of before answered `403`, so a device loads its calendars again, once. **What was done since the update is lost**, sharing included: the calendar made under 1.9.0, its event and its share were gone, and the administrator's CalDAV home listed only `events/` and `reminders/` again, so a device that synced a shared calendar or a second one (`e-<id>/`, `t-<id>/`) no longer finds it; export from the device first what was made there. Updating to 1.9.0 again took a new copy (a second `orrby-40-to-41-<date>.db`), migrated again (`database ready` at schema 41, the components at 0.3.0), and gave the same values as 1.8.0 just before: the same ETags and sync tokens, and the sync token of 1.8.0 accepted with no change.

## From 1.7.1 to 1.8.0

Last checked: 2026-12-12, on the images: the published `ghcr.io/quelquun667/orrby:1.7.1` and an image built from `main` for 1.8.0, with Docker Compose (amd64), changing only the image. On a 1.7.1 server set up for oneself and family, with an administrator, Alex, the Notes with a note of Alex's, a folder of three files, a share link and a server backup made under 1.7.1 with a passphrase: `up -d` took 0.4 s and `/healthz` answered 33 ms later; the API gave the same values as before for every item, the content of each file (same SHA-256), the link, its public page and the note, field by field, with no new field, and the backup made under 1.7.1 was still listed, with the same size, as protected by a passphrase. The return to 1.7.1 below was run too. Image: 31,028 KB on disk (`du -skx /` in the container; 1.7.1: 30,652). Memory at rest after the update and the copies below: 28 MiB (`docker stats`).

1. Back up first ([Back up and restore](backup-restore.md)) and note that you run 1.7.1. Keep a passphrase for this backup: 1.7.1 cannot read a backup made without one.
2. The Compose file has not changed since 1.4.0 (`deploy/` is identical in `v1.7.1` and `main`): keep yours and your `docker-compose.override.yml`.
3. Set `ORRBY_IMAGE_TAG=1.8.0`, then `docker compose pull` and `docker compose up -d` (with `--profile outils` when you run the Tools container).
4. Read the log. **There is no migration**: the schema stays at 40, so Orrby takes no copy of the database (no `copying` line, nothing new in `/data/backups`):

   ```sh
   docker logs orrby | grep -E 'copying|copied|database ready|listening'
   ```

   You should see `database ready` with `schema_version` 40, then `orrby listening` with `version` 1.8.0. The components keep their versions (`addon started`; Notes 0.1.0 in the trial). The trial logged no warning.
5. **Orrby's address** ([Orrby's address](configuration.md#orrbys-address)): with `ORRBY_BASE_URL` set, nothing changes, it still wins. Without it, you may now save the address in **Administration** > **Security**. In the trial, `http://localhost:18800` saved from a page open at `http://127.0.0.1:18800` first asked "Save Orrby’s address?", with "This page is not open at that address: it will no longer be able to save anything." and **Save anyway**; then a sign-in from the other address got `403` `cross_origin`, and a share link created after it read `http://localhost:18800/s/…`, even for a request that reached Orrby at the other address. The links sent before still opened at their old address.
6. **Backups**: **Back up without a passphrase** is new ([Without a passphrase](backup-restore.md#without-a-passphrase)). In the trial, the automatic backup set to no passphrase and **Run now** wrote a file that the list marks **No passphrase**, with "Backups made without a passphrase stay readable by anyone who gets them, …" under the list; the Journal has `backup.schedule` with the passphrase removed and `backup.folder` with `"protection":"none"`.
7. **Behind a reverse proxy**: nothing to change. The two new routes, `POST /api/v1/nodes/copy` and `PUT /api/v1/admin/base-url`, are under `/api/v1/` like the others.
8. Nothing else changes for your data, accounts, links or tokens. Checked on 1.8.0: a folder of three files copied by `POST /api/v1/nodes/copy` (`201`, 15 ms; new ids, same SHA-256); a folder of 1,200 files copied as a task (`202`, then `done` after 10.9 s, 1,200 files). In the browser: **Ctrl+C** on a file and **Ctrl+V** in another folder pasted it; a right click on a file showed **Copy** and **Cut** after **Move to…**, and a right click on the empty space of another folder showed **Paste**, which pasted it; the 1,200 files pasted with **Ctrl+V** said "Copying. Follow it in Activity.", and Activity showed the copy running, then done.

To go back to 1.7.1: the schema is the same, so **the image alone** is enough: set `ORRBY_IMAGE_TAG=1.7.1`, then `docker compose up -d`; there is no copy to put back. Checked on 2026-12-12, with a copy of 1,200 files started just before: 1.7.1 answered `/healthz` 34 ms after `up -d`, logged no warning, and gave the same values as before the update for every item, file content, link and note; the copies made under 1.8.0 were all there with their files. What 1.7.1 does with what 1.8.0 added:

- **A copy cut by the stop** is put back in the queue (`tasks: tasks cut by the last stop queued again`) and stays there: 1.7.1 does not know copies, so Activity shows it waiting at 0 % for as long as 1.7.1 runs, without an error and without holding up other tasks. Finished copies stay finished. Back on 1.8.0, the waiting copy started by itself and finished whole (1,200 files, under the name "Archives 2025 (2)", nothing left of the cut run).
- **Orrby's address** saved under 1.8.0 is ignored: sign-ins work from any address again, and every share link, old or new, is shown with the address of the request (or `ORRBY_BASE_URL`). The address stays saved, and 1.8.0 uses it again.
- **A backup without a passphrase** is listed, but 1.7.1 cannot read it: its restore wizard answers `400` `backup_invalid` ("This file is not a complete Orrby server backup.") and installs nothing, and `orrby backup check --in` says "This is not an Orrby server backup, or one this version cannot read". The file is sound: 1.8.0 reads it again. The backup made with a passphrase stays readable by 1.7.1 ("The backup is complete and readable."). With the automatic backup set to no passphrase, 1.7.1 says no passphrase is set and **Run now** asks for one ("Set a passphrase first."); a scheduled run under 1.7.1 was not tried.

Updating again to 1.8.0 took no copy either and gave the same values; the address, the marks of the backups and the choice of no passphrase were back.

## From 1.7.0 to 1.7.1

Last checked: 2026-12-11, on the images: the published `ghcr.io/quelquun667/orrby:1.7.0` and an image built from `main` for 1.7.1, with Docker Compose (amd64), changing only the image. On a 1.7.0 server set up for oneself and family, with an administrator, Alex with the password `password1234` (which 1.7.0 accepted), the Notes with a note of Alex's, a folder of three files and a share link: `up -d` took 0.8 s and `/healthz` answered 33 ms later; the API gave the same values as before for every item, the content of each file (same SHA-256), the link, its public page and the note, field by field, with no new field. The return to 1.7.0 below was run too. Image: 30,652 KB on disk (`du -skx /` in the container; 1.7.0: 30,116). Memory at rest after the update: 35 to 54 MiB (`docker stats`); 1.7.0 on the same data: 57 MiB.

1. Back up first ([Back up and restore](backup-restore.md)) and note that you run 1.7.0.
2. The Compose file has not changed since 1.4.0 (`deploy/` is identical in `v1.7.0` and `main`): keep yours and your `docker-compose.override.yml`.
3. Set `ORRBY_IMAGE_TAG=1.7.1`, then `docker compose pull` and `docker compose up -d` (with `--profile outils` when you run the Tools container).
4. Read the log. **There is no migration**: the schema stays at 40, so Orrby takes no copy of the database (no `copying` line, nothing new in `/data/backups`):

   ```sh
   docker logs orrby | grep -E 'copying|copied|database ready|listening'
   ```

   You should see `database ready` with `schema_version` 40, then `orrby listening` with `version` 1.7.1. The components keep their versions (`addon started`; Notes 0.1.0 in the trial). The trial logged no warning.
5. **Passwords already set keep working**: Alex still signed in with `password1234`, and Orrby asks no one to change a password. A new password is checked ([The password of an account](accounts.md#the-password-of-an-account)): a new account with `password1234` was refused with `422` and `{"error":{"code":"validation","message":"Some fields are invalid.","fields":{"password":"common"}}}`, which the page shows as "This password is one of the most used. Choose another one."; one that holds the username got `"password":"has_username"`.
6. **Administration** > **About** shows the update steps for **Docker**, **Podman** or **Binary only**, starting on the installation found: `GET /api/v1/admin/about` gave `"install":"docker"`, and the page had **Docker** chosen, marked as detected. The steps show only once a newer version is out.
7. **Behind a reverse proxy**: nothing to change. No path and no method is new; a file of up to 2 MiB now goes in the request that starts its upload, well under the 50 MiB pieces a larger file is sent in.
8. Nothing else changes for your data, accounts, links or tokens. Checked in the browser on 1.7.1: moving `plage.txt` into a folder that already had one asked **Replace**, **Keep both** or **Skip**, and **Keep both** made `plage (2).txt`; a folder of 200 files of 4 KB (uploads slowed to 30 KiB/s) showed "About 28 s left" after 8 s and arrived whole; a second one, stopped by **Cancel all** after 40 files, asked first ("Cancel the 160 files that are left?", "The 40 files already uploaded stay in Orrby."), kept the 47 files done by the time it was answered, and left no unfinished upload on the server (`/data/uploads` held only its `restore` folder).

To go back to 1.7.0: the schema is the same, so **the image alone** is enough: set `ORRBY_IMAGE_TAG=1.7.0`, then `docker compose up -d`; there is no copy to put back. Checked on 2026-12-11: 1.7.0 answered `/healthz` 38 ms after `up -d`, logged no warning, and gave the same values as before the update for every item, file content, link and note, field by field; Alex and an account created under 1.7.1 both signed in. Nothing done under 1.7.1 is lost, but 1.7.0 does not check new passwords against the most used ones: it accepted `password1234` for a new account. Updating again to 1.7.1 took no copy either and gave the same values.

## From 1.6.0 to 1.7.0

Last checked: 2026-12-08, on the images: the published `ghcr.io/quelquun667/orrby:1.6.0` and an image built from `main` for 1.7.0, with Docker Compose (amd64), changing only the image. On a 1.6.0 server set up for a team, with an administrator in no group, Alex in a group Accounting and Sam in a group Sales, the Notes, the Calendar, the Reminders and Calendar sync added, and for Sam a note, two events (a weekly one and one over a whole day), two reminders (one with a time, one with no date), an API token and vdirsyncer 0.21.0 syncing both: `up -d` took 0.3 s and `/healthz` answered 0.15 s later; the API gave Sam the same values as before for every event, occurrence, reminder and note, field by field, and the next `vdirsyncer sync` copied nothing. The return to 1.6.0 below was run too. Image: 30,116 KB on disk (`du -skx /` in the container; 1.6.0: 30,004). Memory at rest after the update: about 71 MiB (`docker stats`), as 1.6.0 on the same data (72 MiB).

1. Back up first ([Back up and restore](backup-restore.md)) and note that you run 1.6.0.
2. The Compose file has not changed since 1.4.0 (`deploy/` is identical in `v1.6.0` and `main`): keep yours and your `docker-compose.override.yml`.
3. Set `ORRBY_IMAGE_TAG=1.7.0`, then `docker compose pull` and `docker compose up -d` (with `--profile outils` when you run the Tools container).
4. Read the log. The schema goes from 39 to 40, so **Orrby copies the database first** (`orrby-39-to-40-<date>.db` in `/data/backups`, UTC), then migrates. Wait for `database ready` with `schema_version` 40:

   ```sh
   docker logs orrby | grep -E 'copying|copied|database ready|listening'
   ```

   You should see `copying the database before migrating` (`from_schema` 39, `to_schema` 40), `database copied before migrating` with the path of the copy, `database ready` with `schema_version` 40, then `orrby listening` with `version` 1.7.0. The components do not migrate: they start at the versions of 1.6.0 (`addon started`, Notes 0.1.0, Calendar and Reminders 0.2.0, Calendar sync 0.1.0).
5. **Every component is on Everyone** after the update, and nothing changes for anyone until an administrator chooses a list ([Who can use a component](addons.md#who-can-use-a-component)). Checked on 2026-12-08: `GET /api/v1/admin/addons` gave each of the nine components for people `"audience":"people"` and `"access":{"everyone":true,"users":[],"groups":[],"people":3}`, and Sam's token and vdirsyncer went on as before. The Calendar was then limited to the group Accounting with the `PUT` of [With the API](addons.md#with-the-api): Sam got `404` `addon_not_found` on the Calendar, by session and by token, and kept the Notes and the Reminders; Alex kept the Calendar; the Journal had two lines `addon.access` (the mode, then the group); Sam's `vdirsyncer sync` stopped on the Calendar with `error: Unknown error occurred for orrby_events/events: Not Found` (exit code 1), and Sam's 4 local files kept the same SHA-256, as [When a component is closed to you](caldav.md#when-a-component-is-closed-to-you) says. An administrator who leaves themselves out of a list loses the component from their own menu too; the list stays theirs to change in Administration.
6. **Behind a reverse proxy**: nothing to change. No path and no method is new.
7. Nothing else changes for your data, accounts, links or tokens. The API adds routes (`/api/v1/admin/addons/<id>/access`, its `preview`, and `/api/v1/admin/users/<id>/addons`) and two fields to `GET /api/v1/admin/addons` (`audience` and `access`). `GET /api/v1/auth/me` lists only the components a person may use, which is all of them while every list is **Everyone**.

To go back to 1.6.0: it refuses a database at schema 40 and changes nothing (exit code 1), **so you need the copy**. The message is `database schema 40 comes from a newer version of Orrby (this one knows up to 39): run that newer version, or restore a copy from /data/backups: see "Upgrade and roll back" in the README`, and `docker compose ps` shows `Restarting (1)`. Follow [Roll back](#roll-back) with the copy `orrby-39-to-40-<date>.db`, which is the one dated just before the update. Checked on 2026-12-08: with that copy, 1.6.0 answered `/healthz` in 0.4 s, logged `orphan sweep held` and `calendar sync: the database is older than the storage (a copy put back): a new sync generation, devices load their calendars again` (both expected, see Roll back), and gave Sam the same events, reminders and note as before the update, field by field; Sam's `vdirsyncer sync` then copied nothing, and lost and doubled nothing (2 events and 2 reminders on each side). What was done since the update is lost with it, **the lists of who can use each component included**: 1.6.0 has no lists, so every component is open again to everyone, and they **stay on Everyone** once you update to 1.7.0 again. In the trial, the Calendar limited to Accounting before the return was open to everyone after it; the update again took a new copy (`orrby-39-to-40-<date>.db`, after `not reusing an earlier copy`, as the server had started since the first one) and Sam's next two `vdirsyncer sync` copied nothing. Choose the lists again after such a return.

## From 1.5.0 to 1.6.0

Last checked: 2026-12-07, on the images: the published `ghcr.io/quelquun667/orrby:1.5.0` and an image built from `main` for 1.6.0, with Docker Compose (amd64), changing only the image. On a 1.5.0 server with two accounts, the Calendar, the Reminders and the Notes, four events (a weekly one with an occurrence moved and one deleted, one over whole days, a single one, one in the New York zone), three reminders (a weekly one, one with a time, one with no date), a note, three files and an automatic backup set: `up -d` took 0.3 s and `/healthz` answered 0.15 s later; both accounts, the files (same SHA-256), the note and the automatic backup were all there, and the API gave the same values as before for every event, occurrence and reminder, field by field (dates, times, zones, moments, repeats, exceptions). The return to 1.5.0 below was run too. Image: 30,008 KB on disk (`du -skx /` in the container; 1.5.0: 29,340). Memory at rest after the update: about 51 MiB (`docker stats`); right after a whole sync with vdirsyncer, 22 to 45 MiB.

1. Back up first ([Back up and restore](backup-restore.md)) and note that you run 1.5.0.
2. The Compose file has not changed since 1.4.0 (`deploy/` is identical in `v1.5.0` and `main`): keep yours and your `docker-compose.override.yml`.
3. Set `ORRBY_IMAGE_TAG=1.6.0`, then `docker compose pull` and `docker compose up -d` (with `--profile outils` when you run the Tools container).
4. Read the log. **The core's schema stays at 39**, so there is no `orrby-39-to-...` copy. When the Calendar or the Reminders are added, they migrate (schema 3 to 4 each), and **Orrby copies the database first**, once for both (`orrby-before-component-update-<date>.db` in `/data/backups`, UTC):

   ```sh
   docker logs orrby | grep -E 'copied|addon started|update of the addons|listening'
   ```

   You should see `database copied before the addons migrate` with the path of the copy and `"addons":["reminders","calendar"]`, `addon started` with `version` 0.2.0 for both, `the update of the addons finished: the copy taken before it is kept`, then `orrby listening` with `version` 1.6.0. Without these components there is no copy, and nothing migrates.
5. **Calendar sync (CalDAV) is off** after the update. An administrator adds it in **Administration** > **Components** (Orrby copies the database first: `orrby-before-addons-<date>.db`), then each person creates an API token in **My account** and follows the block **Sync your calendar** ([Sync your calendar and reminders](caldav.md)). Checked on 2026-12-07: with a token, vdirsyncer 0.21.0 got the four events (the weekly one with its `EXDATE` and its moved occurrence, the whole days as `VALUE=DATE`, the New York zone) and the three reminders; a change on each side went through, and the second `sync` did nothing.
6. **Behind a reverse proxy**: nothing to change with the examples of [Installation](installation.md#behind-a-reverse-proxy), which send every path, `/.well-known/caldav` included, and every method to Orrby. Checked on 2026-12-07 with `nginx:alpine` and `caddy:2-alpine`, their examples copied with only the host and the port changed, in plain http: through each, `/.well-known/caldav` answered `301` to `/api/v1/addons/caldav/`, a `PROPFIND` and a `REPORT` answered `207`, a `PUT` of 1 MiB answered `201` and came back byte for byte, and vdirsyncer made a whole round through Caddy. If your proxy answers `/.well-known/` itself, keep `/.well-known/caldav` for Orrby.
7. **The setup code** of a server not set up yet is good for one hour after its last use; the wizard shows the command that reads the newest one (`docker logs orrby 2>&1 | grep setup_code | tail -n 1`). A new server was set up that way on 2026-12-07, in the browser. Nothing changes for a server already set up.
8. Nothing else changes for your data, accounts, links or tokens. The API only adds routes and fields (Calendar sync under `/api/v1/addons/caldav/`; the events and reminders gain `rule`, `ruleForeign`, `zone`, `floating`, `kept`, `truncated` and `untitled`).

To go back to 1.5.0: the core's schema is still 39, so 1.5.0 **starts** on the database, but keeps the Calendar and the Reminders in error (`addon in error: Orrby goes on without it` with `schema version 4 is newer than this build's 3`; their pages answer `503`), and leaves Calendar sync added and asleep (`an added addon is not in this build`). Follow [Roll back](#roll-back) with the copy `orrby-before-component-update-<date>.db` dated just before the update. Checked on 2026-12-07: with that copy, 1.5.0 answered `/healthz` in 0.4 s, logged `orphan sweep held` (expected, see Roll back), and gave the same events and reminders as before the update, field by field. What was done since the update is lost with it, **Calendar sync and the API tokens created since included**, and so are the events and reminders created on a device since: at its next sync, the device deletes those Orrby no longer has. To keep them, export them from the device before you roll back (with vdirsyncer, copy its local folder). Back on 1.6.0, the log has `calendar sync: the database is older than the storage (a copy put back): a new sync generation, devices load their calendars again` (level `WARN`) and a new copy is taken. Add Calendar sync again and give the devices a token that exists (a token created after the update answers `401`). In the trial, vdirsyncer then had the four events and the three reminders again, with no duplicate; a title changed on its side after the update stayed changed on its side only, because vdirsyncer reloads an element only when its text differs from the one it last read: change it again on the device.

## From 1.4.0 to 1.5.0

Last checked: 2026-12-06, on the images: the published `ghcr.io/quelquun667/orrby:1.4.0` and an image built from `main` for 1.5.0, with Docker Compose (amd64), changing only the image. On a 1.4.0 server with two accounts, an automatic backup set, an STL, an OBJ, a 3MF, a GLB and a `.txt`: `up -d` took 0.3 s and `/healthz` answered 0.14 s later; the copy, the schema 39, both accounts, the files (same SHA-256) and the automatic backup were all there. The four 3D files had their thumbnail 0.3 to 0.7 s after the start; the `.txt` none. The return to 1.4.0 below was run too. Image: 29,332 KB on disk (`du -skx /` in the container; 1.4.0: 28,824). Memory at rest, new container: about 35 MiB, as 1.4.0; right after the thumbnails of 3D files the container showed about 67 MiB, back to 17 MiB two hours later.

1. Back up first ([Back up and restore](backup-restore.md)) and note that you run 1.4.0.
2. The Compose file has not changed since 1.4.0 (`deploy/` is identical in `main` and in the pull requests of this version): keep yours and your `docker-compose.override.yml`.
3. Set `ORRBY_IMAGE_TAG=1.5.0`, then `docker compose pull` and `docker compose up -d` (with `--profile outils` when you run the Tools container).
4. Read the log. The schema goes from 38 to 39, so **Orrby copies the database first** (`orrby-38-to-39-<date>.db` in `/data/backups`, UTC), then migrates. Wait for `database ready` with `schema_version` 39:

   ```sh
   docker logs orrby | grep -E 'copying|copied|database ready|listening'
   ```

   You should see `copying the database before migrating` (`from_schema` 38, `to_schema` 39), `database copied before migrating` with the path of the copy, `database ready` with `schema_version` 39, then `orrby listening` with `version` 1.5.0.
5. **Thumbnails of 3D files.** The migration only adds: two triggers, and a line in the queue of previews for every STL, OBJ, 3MF, glTF and GLB file already in your spaces (by name: `.stl`, `.obj`, `.3mf`, `.gltf`, `.glb`). It changes no file and no row of `nodes`. After the start, Orrby reads each of these files **once, in the background**, to give it its type and its thumbnail ([3D files](configuration.md#3d-files)): one read per file, and on S3 one download of each. They wait for a free slot like every preview (`ORRBY_HEAVY_JOBS`), so a large collection fills in over a while. Nothing is wrong while a 3D file shows its icon; a file that cannot be drawn keeps it.
6. **The off-site copy is off** after the update, and nothing is sent anywhere until an administrator turns it on ([Off-site copy](backup-restore.md#off-site-copy)). The setup wizard has a third way to restore, from a bucket. Checked on 2026-12-06 with the 1.5.0 image: the copy turned on in Administration > Backup sent the two archives already in the folder, then "Run now" sent the new one and removed the oldest from the bucket (2 kept); a new server restored the newest from the bucket through the wizard, with the same files (same SHA-256), accounts and 3D thumbnails, and its off-site copy paused.
7. Nothing else changes for your data, accounts, links or tokens. The API only adds routes and fields (the off-site copy under `/api/v1/admin/backup/offsite`, the neighbours of a `.gltf` under `.../related`).

To go back to 1.4.0: it refuses a database at schema 39 and changes nothing (exit code 1), **so you need the copy**. The message is `database schema 39 comes from a newer version of Orrby (this one knows up to 38): run that newer version, or restore a copy from /data/backups: see "Upgrade and roll back" in the README`. Follow [Roll back](#roll-back) with the copy `orrby-38-to-39-<date>.db`, which is the one dated just before the update. Without that copy (removed by hand), 1.4.0 cannot open the database: restore a backup of the volume or of the server taken with 1.4.0 or before ([Back up and restore](backup-restore.md)). What was done with 1.5 (the copies sent, the settings of the off-site copy) is lost with it; the archives already in the bucket stay there.

## From 1.3.0 to 1.4.0

Last checked: 2026-12-05, on amd64, with Docker Compose: the 1.3.0 image (built from the tag `v1.3.0`) and the 1.4.0 image (built from `main` at 413e6c8), with the Compose file of `main`, which is identical to the one of 1.3.0. The backup and the restore were run again the same day with an image built from `main` at 73972fc, after the fixes of the restore; the update itself, the return to 1.3.0, the memory and the image size were not run again. The images were built locally and tagged, so there was no pull. One override file named the image and the container, and put the container on the host network (`network_mode: host`, `ORRBY_PORT=18630`, `ORRBY_BASE_URL=http://127.0.0.1:18630`, `ORRBY_TOOLS_LISTEN` empty, so no Tools container); the project name was `rel140a` (so its volume was `rel140a_data`, where yours is `orrby_data`).

1. Back up first ([Back up and restore](backup-restore.md)) and note that you run 1.3.0.
2. The Compose file has not changed since 1.3.0: keep yours and your `docker-compose.override.yml`.
3. Set `ORRBY_IMAGE_TAG=1.4.0`, then `docker compose pull` and `docker compose up -d` (with `--profile outils` when you run the Tools container). In the trial (local images, no pull): `ORRBY_IMAGE_TAG=1.4.0 docker compose -p rel140a up -d` recreated the container in 0.56 s, and `/healthz` answered 200 at 0.72 s.
4. Read the log. The schema stays at 38, so Orrby takes no copy of the database: `database ready` with `schema_version` 38, then `orrby listening` with `version` 1.4.0:

   ```sh
   docker logs orrby | grep -E 'database ready|listening'
   ```

5. The automatic backup of the server is off after the update. Its folder is `/data/server-backups` in the data volume unless you set `ORRBY_BACKUP_DIR`; Orrby creates it when it starts (in the trial at 73972fc it was there, mode `0700`, from the first start), so `orrby backup --out` can write into it at once. Nothing else changes for your data, accounts, links or tokens.

Measured in the Docker trial:

- 1.3.0, `up -d` in 0.41 s, set up with the code from `docker logs` as "For me and my family", with a managed storage: the administrator "alex" with two-step sign-in, and "sam"; two files uploaded by tus (a 30 MiB file of random bytes, SHA-256 `78e49b0fd8fb1f39...`, and a text file); a share link of the 30 MiB file with a password; an API token of "alex"; Notes, Calendar and Reminders added, with two notes in a notebook, two events (one repeating every week) and two reminders. The browser sessions of "alex" and "sam" were kept for after the update.
- Updating to 1.4.0: `database ready` at schema 38 (`boot_count` 2), the three components started, `orrby listening` 106 ms after `database ready`; `/data/backups` held only the copy taken when the components were added with 1.3.0. No warning in the log.
- Found again: both files with the same SHA-256, read with the session of "alex" kept from 1.3.0; the share link (page 200, the password accepted, a download without a session with the same SHA-256); the token (200 on `/api/v1/spaces`); the notebook and its two notes, both events (the weekly one still weekly) and both reminders; two-step sign-in of "alex" (his sign-in asked for the code); the three components running. The sessions of 1.3.0 still answered 200.
- New in 1.4.0, the backup of the whole server, three ways, each a file of 32,302,966 bytes (the database of 835,584 bytes, the secret key and both files):
  - `POST /api/v1/admin/backup` with a passphrase, by "alex" signed in a few minutes before (a sign-in counts as the recent confirmation for 10 minutes): 200 in 0.72 s, `orrby-backup-<date>.orrby`, a file that starts with `age-encryption.org/v1`. A passphrase of 5 characters was refused, `400 passphrase_too_short` (at least 12).
  - `docker exec -e ORRBY_BACKUP_PASSPHRASE=... orrby orrby backup --out /data/server-backups/<name>.orrby`: done in 1.5 s. In the trial at 73972fc, on a new server just set up and with no automatic backup ever made, `--out /data/server-backups/manual-1.orrby` exited 0 in 1.3 s; Administration > Backup listed `manual-1.orrby` and downloaded it.
  - The automatic backup, turned on with `PUT /api/v1/admin/backup/schedule` (every day at 03:00, keep 2), then **Back up now** (`POST /api/v1/admin/backup/run`) three times: each took 0.7 to 0.8 s; after the third, the folder held the two newest (`backup: removed an old backup` in the log). A file of another name in the folder (the one of `orrby backup --out`) was never removed.
  - `docker exec -e ORRBY_BACKUP_PASSPHRASE=... orrby orrby backup check --in <file>` on each of the four: exit code 0 in 0.8 to 0.9 s, `Orrby 1.4.0, schema 38 ... 2 accounts, 2 spaces, storage local`, `2 objects, 31457308 bytes`, `The backup is complete and readable.` With a wrong passphrase: exit code 1, `The passphrase does not open this backup`.
- A backup restored on new servers (new projects, new volumes, 1.4.0 at 73972fc), in Chromium in French, on a desktop and a phone screen:
  - From the folder: `manual-1.orrby`, copied into `/data/server-backups` of the new server, was offered with its date and size. After the passphrase, the summary and **Restore**, the assistant showed "Restore finished" 2.9 s after the click, then "Orrby answers again" with the focus on **Go to the sign-in**; it stayed there until the click. "alex" then signed in with his two-step code.
  - Uploaded from the browser, with the upload slowed down: `docker stop` of the container at half of the upload (Orrby waited 15 s for the request in flight and kept 24,150,016 of 32,302,966 bytes), then `docker start`. The assistant asked for the new setup code, kept the other answers, and said that an upload was interrupted (23 MB of 30.8 MB). The same file chosen again continued from byte 24,150,016 (one `HEAD`, then one `PATCH` of the rest): one upload from start to end. **Give up the upload**, tried at 21 % in another upload, removed it from the server (`/data/uploads/restore` empty).
  - Both came back with the accounts, both files with the same SHA-256, the link, the token, the notes, events and reminders, the components, and two-step sign-in of "alex"; even the browser sessions of the backed-up server answered 200. The log said `restore finished: Orrby restarts to open the restored server`, then `restore put in place`, `database ready` and `restored server opened`, about 2 s from the click to `orrby listening`. On the local storage there was no `orphan sweep held`, nor after a restart of the restored server.
  - With S3 storage (a MinIO server): a server that stored in a bucket, backed up with `orrby backup --out`, then restored on a new server to the same bucket, by the assistant ("S3, bucket rel140" in the summary): the same checks passed, and the bucket kept the same objects. With a prefix in the bucket (`orrby/`), which the orphan sweep lists, the first server had marked the bucket when it started; a new server restored from its backup to the same bucket and prefix (through `POST /api/v1/setup/restore`, the same checks passed) then logged `orphan sweep held` ("the storage was last swept by another database ... or another Orrby on the same storage"). That is expected while both servers use the bucket: once the first one is retired, remove the marker as [Roll back](#roll-back) says. A bucket without a prefix is not swept, and nothing was logged.
- Memory (`docker stats`, 3 samples 10 s apart, from 20 s after a start with no request), a fresh start with no component: 1.4.0 32.8 to 33.1 MiB, measured twice, before and after 1.3.0. In the same run 1.3.0 measured 56.0 to 56.3 MiB, against 33.6 to 34.8 MiB in the trial of 1.3.0 below: a single start does not explain that difference, so it is not a change of 1.4.0.
- Image, at 413e6c8: 28.8 MB on disk (`du -skx /` in the container, as the CI: 28,800 kB, under the limit of 30,000 kB); the 1.3.0 image measured 28,348 kB the same way (+452 kB).

To go back to 1.3.0: the schema is the same, so 1.3.0 opens the database of 1.4.0. In the trial, after the backups above and with the automatic backup on, `docker compose stop` then `ORRBY_IMAGE_TAG=1.3.0 docker compose up -d` gave `database ready` at schema 38 and `orrby listening` 1.3.0 with no warning, and everything listed above as it was before the update. 1.3.0 does not make the backups of the server. Updating to 1.4.0 again found the schedule as it was saved (keep 2, the passphrase kept), and everything else.

## From 1.2.0 to 1.3.0

Last checked: 2026-12-04, on amd64, with Docker Compose: the 1.2.0 image (built from the tag `v1.2.0`) and the 1.3.0 image (built from `main` at 0c7f0cc; the part about Notes below was tried again on a build of the release branch at 8af9474, which also indexes the notes of an import after it), with the Compose file of `main`, which is identical to the one of 1.2.0. The images were built locally and tagged, so there was no pull. One override file named the image and the container, and put the container on the host network (`network_mode: host`, `ORRBY_PORT=18630`, `ORRBY_BASE_URL=http://127.0.0.1:18630`, `ORRBY_TOOLS_LISTEN` empty, so no Tools container); the project name was `rel130` (so its volume was `rel130_data`, where yours is `orrby_data`).

1. Back up first ([Back up and restore](backup-restore.md)) and note that you run 1.2.0.
2. The Compose file has not changed since 1.2.0: keep yours and your `docker-compose.override.yml`.
3. Set `ORRBY_IMAGE_TAG=1.3.0`, then `docker compose pull` and `docker compose up -d` (with `--profile outils` when you run the Tools container). In the trial (local images, no pull): `ORRBY_IMAGE_TAG=1.3.0 docker compose -p rel130 up -d` recreated the container in 0.22 s, and `/healthz` answered 200 at 0.38 s.
4. Read the log. Orrby copies the database first (`orrby-37-to-38-<date>.db` in `/data/backups`), then migrates from schema 37 to 38. Notes, Calendar and Reminders migrate their own tables too, with the same copy: they take none of their own. Wait for `database ready` with `schema_version` 38:

   ```sh
   docker logs orrby | grep -E 'copying|copied|database ready|addons finished|listening'
   ```

   ```
   "msg":"copying the database before migrating","size_bytes":802816,"dir":"/data/backups","from_schema":37,"to_schema":38
   "msg":"database copied before migrating","backup":"/data/backups/orrby-37-to-38-20261204T152305Z.db","from_schema":37,"to_schema":38
   "msg":"database ready","path":"/data/orrby.db","schema_version":38,"boot_count":2
   "msg":"database copied before the addons migrate","backup":"/data/backups/orrby-37-to-38-20261204T152305Z.db","addons":["notes","reminders","calendar"]
   "msg":"the update of the addons finished: the copy taken before it is kept","backup":"/data/backups/orrby-37-to-38-20261204T152305Z.db"
   "msg":"orrby listening","version":"1.3.0","addr":":18630"
   ```

5. The update does not set the new switch that turns exports off: until an administrator saves it, the setup's choice decides. In the trial, set up "For me and my family", exports were on; a server set up "For a team" has them off (not run here). The switch is **Everyone can export their data** in Administration, Users. See [Export and import your data](export-import.md).
6. Nothing else changes for your data, accounts, links or tokens.

Measured in the Docker trial:

- 1.2.0, `up -d` in 0.56 s, set up with the code from `docker logs` as "For me and my family", with a managed storage: the administrator "alex" with two-step sign-in, and "sam"; two files uploaded by tus (a 5 MiB file of random bytes, SHA-256 `78cd6b9b40c2bc77...`, and a text file); a share link of the 5 MiB file with a password; an API token of "alex"; Notes, Calendar and Reminders added, with two notes in a notebook, two events (one repeating every week) and two reminders. The browser sessions of "alex" and "sam" were kept for after the update.
- Updating to 1.3.0: the copy (a database of 802,816 bytes) took 18 ms, `database ready` at schema 38 came 6 ms after it, `orrby listening` 74 ms later. `/data/backups` then held the copy `orrby-37-to-38-...` and the one taken when the components were added, nothing else.
- Found again: both files with the same SHA-256, read with the session of "alex" kept from 1.2.0; the share link (page 200, the password accepted, a download without a session with the same SHA-256); the token (200 on `/api/v1/spaces`); the notebook and its two notes, both events (the weekly one still weekly) and both reminders; two-step sign-in of "alex" (his sign-in asked for the code); the three components running. The sessions of 1.2.0 still answered 200.
- New in 1.3.0: `GET /api/v1/admin/settings` gave `"personalExport": true` (the update writes no value: the setup's choice decides). With the session of "alex" kept from 1.2.0, the export of Notes gave a zip of the two notes in a folder `Home`, those of Calendar and Reminders an `.ics` file with two events (`RRULE:FREQ=WEEKLY` kept) and two to-dos. `GET /api/v1/account/export` gave a zip of 5.2 MB with `files/` (both files, same SHA-256), `notes/`, `calendar.ics`, `reminders.ics`, `orrby-export.json` and `README.txt`; with a passphrase, `POST /api/v1/account/export` gave `orrby-alex-<date>.zip.age` in 0.69 s (a passphrase of 9 characters was refused, `400 passphrase_too_short`). That file, uploaded by "sam" into his space and imported with `POST /api/v1/account/import` (`"mode": "merge"`), ended in 1.6 s with a summary of 2 files, 2 notes, 2 events and 2 reminders added (a wrong passphrase was refused first, `422 passphrase_wrong`). Importing the same file again added nothing: 2 of each unchanged, and "sam" still had 2 of each.
- Notes and their search, tried again on the build of the release branch (a new project, the same steps, the update to 1.3.0 in 0.44 s with the same log lines as above; the Notes migration to version 5 writes no line of its own, and `/data/backups` held the same two copies): 30 notes in two notebooks, one with the word "zéphyr", found by search before the update and right after it, with no wait (the search index was neither lost nor rebuilt). A note created, changed and deleted: the search followed each time. Then an import of 2,000 notes of 12 KiB (13 MB of zip) with **Replace**: the server answered in 0.9 to 2.1 s with the summary (2,000 added), the last note was found by search 3.8 to 21 s later and all 2,000 notes 36 s later at the most (the search was asked every 0.25 s meanwhile, which slows the indexing), and `/healthz` and the creation of a folder kept answering during that time (the slowest creation of a folder: 1.7 s). Stopping the server (`docker compose stop`) during the indexing, once before any note of the import was found and once with 1,020 of the 2,000 found, then `up -d` again: the search found all 2,000 notes 10 s and 2.9 s after the start, each group of 100 notes exactly 100 times, nothing twice, and the check of the search index (`integrity-check` with `rank` 1, on a copy of the database) passed with no note left waiting. So after a large import of notes, expect their search to be complete after up to a minute, and after a restart it carries on by itself.
- Memory (`docker stats`, 3 samples 10 s apart, from 20 s after a start with no request), a fresh start with no component, each version measured twice, once first and once right after the other: 1.3.0 34.4 to 34.8 MiB first, 33.6 to 33.8 MiB second; 1.2.0 33.7 to 34.1 MiB first, 34.0 to 34.2 MiB second. The two versions are within about 1 MiB of each other, which a single start does not tell apart.
- Image: 28.3 MB on disk (`du -skx /` in the container, as the CI: 28,324 kB, under the limit of 30,000 kB); the 1.2.0 image measured 27,548 kB the same way, and the build of the release branch 28,348 kB.

To go back to 1.2.0: 1.2.0 refuses a database at schema 38 and changes nothing, exit code 1, with the message `database schema 38 comes from a newer version of Orrby (this one knows up to 37): run that newer version, or restore a copy from /data/backups: see "Upgrade and roll back" in the README`; Docker started it again and again (7 restarts in 8 seconds), so stop it first. In the trial, following [Roll back](#roll-back) with the copy `orrby-37-to-38-<date>.db` (`docker compose stop`, the `docker run ... alpine:3.24 sh -c` of step 2, then `ORRBY_IMAGE_TAG=1.2.0 docker compose up -d`, `/healthz` 200 after 0.24 s) gave `database ready` at schema 37 with 1.2.0, the three components started, and everything listed above as it was before the update: the sessions, the files and their SHA-256, the link, the token, the notes, events and reminders, two-step sign-in. Lost: what was done with 1.3 (the import into the account of "sam": started again on that copy, 1.3.0 showed his space, notes, events and reminders empty). The log said `orphan sweep held`, as described in [Roll back](#roll-back). The same return, tried on the build of the release branch after the import of 2,000 notes: 1.2.0 started with the 32 notes it had before, the word "zéphyr" was found, and a note created, changed and deleted was followed by the search (the 2,000 imported notes were gone with the rest of what was done with 1.3). Updating to 1.3.0 again on that copy worked the same way: a new copy `orrby-37-to-38-...`, `database ready` at schema 38, the components on the same copy, everything found again.

## From 1.1.0 to 1.2.0

Last checked: 2026-12-04, on amd64, with Docker Compose: the 1.1.0 image (built from the tag `v1.1.0`) and the 1.2.0 image (built from the branch of the change at 6bb5680: the same code as `main` at 329a98c, except a last fix to the check, about the pause after a request whose answer could not be saved and a request cut by the switch, and to the About page after a failed read, none of which the trial reaches), with the Compose file of `main` at 329a98c, which is identical to the one of 1.1.0. The images were built locally and tagged, so there was no pull. One override file named the image and the container, and put the container on the host network (`network_mode: host`, `ORRBY_PORT=18620`, `ORRBY_BASE_URL=http://127.0.0.1:18620`, `ORRBY_TOOLS_LISTEN` empty, so no Tools container); the project name was `rel120` (so its volume was `rel120_data`, where yours is `orrby_data`). The container could reach GitHub.

This is the last update you have to find on your own: from 1.2.0, Administration tells you when a new version is out, with the steps to update (see [Upgrade](#upgrade)).

1. Back up first ([Back up and restore](backup-restore.md)) and note that you run 1.1.0.
2. The Compose file has not changed since 1.1.0: keep yours and your `docker-compose.override.yml`.
3. Set `ORRBY_IMAGE_TAG=1.2.0`, then `docker compose pull` and `docker compose up -d` (with `--profile outils` when you run the Tools container). In the trial (local images, no pull): `ORRBY_IMAGE_TAG=1.2.0 docker compose -p rel120 up -d` recreated the container in 0.38 s, and `/healthz` answered 200 at 0.48 s.
4. Read the log. The schema stays at 37, so Orrby takes no copy of the database: `database ready` with `schema_version` 37, then `orrby listening` with `version` 1.2.0:

   ```sh
   docker logs orrby | grep -E 'database ready|listening'
   ```

5. About a minute after the start, Orrby asks GitHub for the latest version, and writes it in its log (the trial ran before 1.2.0 was published, so the latest was 1.1.0):

   ```sh
   docker logs orrby | grep 'update check'
   ```

   ```
   "msg":"update check","latest":"1.1.0"
   ```

   Administration, About, **Updates** then says that Orrby is up to date. To turn the check off: [What Orrby sends out](installation.md#what-orrby-sends-out).
6. Nothing else changes for your data, accounts, links or tokens.

Measured in the Docker trial:

- 1.1.0, `up -d` in 0.18 s, set up with the code from `docker logs`, with a managed storage: the administrator "alex" with two-step sign-in, and "emma"; two files uploaded by tus (a 5 MiB file of random bytes, SHA-256 `b8848c59104a569b...`, and a text file); a share link of the 5 MiB file with a password; an API token of "alex"; Notes added, with one note. The browser sessions of "alex" and "emma" were kept for after the update.
- Updating to 1.2.0: `database ready` at schema 37, and `/data/backups` held only the copy taken when Notes was added. `orrby listening` came 58 ms after `database ready`.
- Found again: both files with the same SHA-256, read with the session of "alex" kept from 1.1.0; the share link (page 200, the password accepted, a download without a session with the same SHA-256); the token (200 on `/api/v1/spaces`); the note; two-step sign-in of "alex" (his sign-in asked for the code). The sessions of 1.1.0 still answered 200.
- New in 1.2.0: right after the start, `GET /api/v1/admin/about` gave `updates` with `"enabled": true`, `"state": "pending"`, `"current": "1.2.0"`, `"install": "docker"` (set by the image) and `"arch": "amd64"`. The log line `update check` with `"latest": "1.1.0"` came 78 s after `up -d`; `updates` then gave `"state": "up_to_date"`, `"latest": "1.1.0"` and the time of the check, and `GET /api/v1/auth/me` of "alex" had no `update` field (the field comes only when the latest release is newer than the one running). "emma", who is not an administrator, had no `update` field either, and `GET /api/v1/admin/about` answered her `403 forbidden`.
- The switch: `PATCH /api/v1/admin/settings` with `{"updateCheck": false}`, with the session of "alex" kept from 1.1.0, answered 200 (no confirmation asked); `updates` gave `"enabled": false` and `"state": "off"`, and the audit log had the line `setting.update` for `update_check` (`"old": null`, `"new": "false"`) by "alex".
- Memory (`docker stats`, 3 samples 10 s apart, from 20 s after a start with no request), a fresh start with no component: 1.2.0 31.6 to 31.8 MiB; 1.1.0 32.6 MiB the same way. Each was measured twice, once first and once right after the other; started second, both read higher (1.2.0 34.5 to 34.9 MiB, 1.1.0 51.6 to 52.4 MiB), so a single start says little within a few MiB.
- Image: 27.5 MB on disk (`du -skx /` in the container, as the CI: 27,540 kB, under the limit of 30,000 kB); the 1.1.0 image measured 27,508 kB the same way.

To go back to 1.1.0: the schema is the same, so there is no copy to put back. In the trial, with the check turned off, `ORRBY_IMAGE_TAG=1.1.0 docker compose -p rel120 up -d` recreated the container in 0.29 s, `/healthz` answered 200 at 0.39 s, and 1.1.0 gave `database ready` at schema 37 with no restart and no warning; everything listed above was there (the sessions, the files and their SHA-256, the link, the token, the note, two-step sign-in). 1.1.0 leaves alone the two settings 1.2.0 writes (`update_check` and `update_check_state`): its `GET /api/v1/admin/settings` and `GET /api/v1/admin/about` answered 200 without them. Updating to 1.2.0 again worked the same way (`/healthz` 200 at 0.35 s), and the check was still off; turned on again, Orrby asked GitHub at once (`"state": "up_to_date"` 0.41 s after the `PATCH`).

## From 1.0.0 to 1.1.0

Last checked: 2026-12-03, on amd64, with Docker Compose: the 1.0.0 image (built from the tag `v1.0.0`) and the 1.1.0 image (built from `main` at 2abc527; the update, the way back and the erase were first run on an image of the same code before the last change to the Tools notice, which only touches `toolsChecking` and two sentences of that notice, then the checks of what is kept and of what is new were run again on the image of `main`), with the Compose file of `main`, which is identical to the one of 1.0.0. The images were built locally and tagged, so there was no pull. One override file named the image and the container, and put the container on the host network (`network_mode: host`, `ORRBY_PORT=18610`, `ORRBY_BASE_URL=http://127.0.0.1:18610`, `ORRBY_TOOLS_LISTEN` empty, so no Tools container); the project name was `rel110` (so its volume was `rel110_data`, where yours is `orrby_data`).

1. Back up first ([Back up and restore](backup-restore.md)) and note that you run 1.0.0.
2. The Compose file has not changed since 1.0.0: keep yours and your `docker-compose.override.yml`.
3. Set `ORRBY_IMAGE_TAG=1.1.0`, then `docker compose pull` and `docker compose up -d` (with `--profile outils` when you run the Tools container). In the trial (local images, no pull): `ORRBY_IMAGE_TAG=1.1.0 docker compose -p rel110 up -d` recreated the container in 0.31 s, and `/healthz` answered 200 at 0.41 s.
4. Read the log. The schema stays at 37, so Orrby takes no copy of the database: `database ready` with `schema_version` 37, then `orrby listening` with `version` 1.1.0:

   ```sh
   docker logs orrby | grep -E 'database ready|listening'
   ```

5. You stay signed in. Erasing a component's data now asks you to [confirm it is you](accounts.md#confirm-it-is-you) when your last sign-in or confirmation is more than 10 minutes old, as the other sensitive actions already did; a session opened with 1.0 is no exception. Removing a component with its data kept never asks.
6. Nothing else changes for your data, accounts, links or tokens. To install Orrby as an app, it needs an https address ([Install as an app](installation.md#install-as-an-app)).

Measured in the Docker trial:

- 1.0.0, `up -d` in 0.28 s, set up with the code from `docker logs`, with a managed storage: the administrator "alex" with two-step sign-in, and "emma" and "lucas"; three files uploaded by tus (a 5 MiB file of random bytes, SHA-256 `765cdccf6d276c59...`, a text file at the root, and a CSV in a folder "Projects"); a team space "HR" with `write` for "emma" and `read` for "lucas", where "emma" uploaded a CSV by tus; a share link of the 5 MiB file with a password; an API token of "alex"; Notes and Version history added, with one note; the text file replaced twice by tus ("Replace"), so three versions of it. The browser sessions of "alex" and "emma" were kept for after the update.
- Updating to 1.1.0: `database ready` at schema 37, and `/data/backups` held only the copy taken when the components were added. `orrby listening` came 47 ms after `database ready`.
- Found again: the four files with the same SHA-256 (the CSV of "HR" read by "emma", the text file at its third version); "HR" with the same access ("lucas" listed it and was refused an upload, `403 forbidden`); the share link (page 200, the password accepted, a download without a session with the same SHA-256); the token (200 on `/api/v1/spaces`); the note; two-step sign-in of "alex" (his sign-in asked for the code); the three versions of the text file, each one downloaded with the SHA-256 of one of the three uploads. The sessions of 1.0.0 still answered 200.
- New in 1.1.0: `/manifest.webmanifest` answered 200 with `application/manifest+json` and an `ETag`, and `304` when asked again with it; its three icons (192 and 512 pixels, and a maskable 512) answered 200 as `image/png`, then `304` the same way. `GET /api/v1/addons/history/usage`, which the Storage page reads, gave the room of the old versions of each space (71 bytes and 2 old versions in the space of "alex"). `GET /api/v1/admin/addons` gave `"toolsUnneeded": false`: the trial ran no Tools container (`ORRBY_TOOLS_LISTEN` empty, ffmpeg inside Orrby, and the image has none), and the notice is only for a Tools container that answers.
- Erasing Notes with the session of "alex" kept from 1.0.0, 12 minutes after his last confirmation: `POST /api/v1/admin/addons/apply` answered `403 confirm_required` (`"method": "password"`, `"needsCode": true`) and changed nothing (the note still read, Notes still added, no new copy in `/data/backups`). After `POST /api/v1/auth/confirm` with the password and the code, the same request answered 200: the log said `database copied` (`orrby-before-addons-<date>.db`) then `addon data erased`, Notes was listed as never added, and the note answered `404 addon_not_found`.
- Memory (`docker stats`, 3 samples 10 s apart, from 20 s after a start with no request): a fresh start with no component, 1.1.0 33.0 to 33.3 MiB; 1.0.0, the same way, 32.4 to 32.9 MiB.
- Image: 27.5 MB on disk (`du -skx /` in the container, as the CI: 27,508 kB, under the limit of 30,000 kB); the 1.0.0 image measured 27,444 kB the same way.

To go back to 1.0.0: the schema is the same, so there is no copy to put back. In the trial, `ORRBY_IMAGE_TAG=1.0.0 docker compose -p rel110 up -d` recreated the container in 0.44 s, `/healthz` answered 200 at 0.59 s, and 1.0.0 gave `database ready` at schema 37 with no restart; everything listed above was there (the sessions, the files and their SHA-256, "HR" and its access, the link, the token, the note, two-step sign-in, the three versions). Updating to 1.1.0 again then worked the same way (`/healthz` 200 at 0.50 s). An erase confirmed in 1.1.0 is not undone by going back: put back the copy it took, as in [Roll back](#roll-back).

## From 0.7.0 to 1.0.0

Last checked: 2026-12-03, on amd64, with Docker Compose: the 0.7.0 image (built from the tag `v0.7.0`) and the 1.0.0 image (built from `main` at f40c179), with the Compose file of `main`, which is identical to the one of 0.7.0. The images were built locally and tagged, so there was no pull. One override file named the image and the container, put the container on the host network (`network_mode: host`, `ORRBY_PORT=18480`, `ORRBY_BASE_URL=http://127.0.0.1:18480`, `ORRBY_TOOLS_LISTEN` empty: the test directory and the test provider listened only on 127.0.0.1 of the host), and mounted a folder of the host on `/mnt/shared`; the project name was `rel100` (so its volume was `rel100_data`, where yours is `orrby_data`).

1. Back up first ([Back up and restore](backup-restore.md)) and note that you run 0.7.0.
2. The Compose file has not changed since 0.7.0: keep yours and your `docker-compose.override.yml`.
3. Set `ORRBY_IMAGE_TAG=1.0.0`, then `docker compose pull` and `docker compose up -d` (with `--profile outils` when you run the Tools container). In the trial (local images, no pull): `ORRBY_IMAGE_TAG=1.0.0 docker compose -p rel100 up -d` recreated the container in 0.43 s, and `/healthz` answered 200 at 0.54 s.
4. Read the log. Orrby copies the database first (`orrby-35-to-37-<date>.db` in `/data/backups`), then migrates from schema 35 to 37. Wait for `database ready` with `schema_version` 37:

   ```sh
   docker logs orrby | grep -E 'copying|copied|database ready|listening'
   ```

5. You stay signed in, but a session opened before 1.0 counts as not confirmed: its first sensitive action (creating an API token, changing accounts or roles, the settings of the directory or of single sign-on, resetting the secrets vault or the S3 keys) asks for the password once, and the code with two-step sign-in. API tokens, passwords, two-step sign-in, links, groups and permissions stay as they are.
6. Mounted spaces keep their trash: at its first start, 1.0 adopts the `.trash` folder at the root of each mounted space it may write to, and writes its mark in it (a read-only space gets none: Orrby writes nothing on its disk) (`.trash/.orrby-trash-mark`). From then on, a `.trash` without that mark is not taken for Orrby's.
7. "Linked accounts without a password" (single sign-on) is off after the update: the accounts linked to single sign-on keep their password.

Measured in the Docker trial:

- 0.7.0, `up -d` in 0.40 s, set up with the code from `docker logs`, with a managed storage and the mounted folder: the administrator "alex" with two-step sign-in, and "emma" and "lucas"; three files uploaded by tus (a 5 MiB file of random bytes, SHA-256 `75b65d7e4d4c1888...`, a text file at the root, and a CSV in a folder "Projects"); a team space "HR" with `write` for "emma" and `read` for "lucas", where "emma" uploaded a CSV by tus; a share link of the 5 MiB file with a password, and a drop link on "Projects" where a visitor sent a file; an API token of "alex"; Notes added, with one note; two files of the mounted space put in the trash from Orrby; Directory set for the test Active Directory (Samba 4) and synced (3 accounts and 3 groups created, "alex", "emma" and "lucas" in To link); single sign-on set for the test provider (Dex 2.46.1), and "chloe", an account of the directory, linked to it from My account. The browser sessions of "alex" and "emma" were kept for after the update.
- Updating to 1.0.0: the copy (a 684,032 bytes database, a copy of 679,936 bytes) took 31 ms, `database ready` at schema 37 came 10 ms after it, `orrby listening` 59 ms later. The mark appeared in the `.trash` of the mounted space at that start.
- Found again: the four files with the same SHA-256 (the CSV of "HR" read by "emma"); "HR" with the same access ("lucas" listed it and was refused an upload, `403 forbidden`); the share link (page 200, the password accepted, a download without a session with the same SHA-256) and the drop link (page 200, a visitor's upload accepted); the token (200 on `/api/v1/spaces`); the note; two-step sign-in of "alex" (his sign-in asked for the code); "chloe" signing in with her directory password and with the Dex button; a sync of the directory (0.03 s). Both files of the mounted space were listed in the trash: one was restored to its place, put in the trash again (with the mark still there) and deleted for good; later the trash was emptied (each step answered 200 or 204, and the files left the disk).
- The sessions of 0.7.0 still answered 200. Creating an API token with them answered `403 confirm_required` (`"method": "password"`, `"needsCode": true` for "alex", `false` for "emma"); after `POST /api/v1/auth/confirm` with the password (and the code for "alex"), the same request answered 201. The setting "Linked accounts without a password" was off, and "chloe" signed in with her password.
- Memory (`docker stats`, 3 samples 10 s apart, from 20 s after a start with no request): a fresh start with no component 32.3 to 33.2 MiB; fresh with Notes 32.3 to 33.1 MiB; the trial server (Notes, Directory set and synced, single sign-on) 33.7 to 34.0 MiB.
- Image: 27.4 MB on disk (`du -skx /` in the container, as the CI: 27,444 kB, under the limit of 30,000 kB); the 0.7.0 image measured 27,180 kB the same way.

To go back to 0.7.0: 0.7.0 refuses a database at schema 37 and changes nothing, exit code 1, with the message `database schema 37 comes from a newer version of Orrby (this one knows up to 35): run that newer version, or restore a copy from /data/backups: see "Upgrade and roll back" in the README`; Docker started it again and again (9 restarts in about 35 seconds), so stop it first. In the trial, following [Roll back](#roll-back) with the copy `orrby-35-to-37-<date>.db` (`docker compose stop`, 0.06 s; the `docker run ... alpine:3.24 sh -c` of step 2, 0.24 s; then `ORRBY_IMAGE_TAG=0.7.0 docker compose up -d`, `/healthz` 200 after 0.24 s) gave `database ready` at schema 35 with 0.7.0 and everything as it was before the update: the sessions, the files and their SHA-256, "HR" and its access, both links, the token, the note, two-step sign-in, "chloe" with her password and with Dex, the sync, and both files in the trash of the mounted space. Lost: what was done with 1.0 (the two tokens made after the confirmation, the visitor's second file), and the file deleted for good from the mounted trash with 1.0, which 0.7.0 still lists while the disk no longer has it. The log said `orphan sweep held`, as described in [Roll back](#roll-back). The mark stays in `.trash`: 0.7.0 ignores it (it is listed nowhere), and when 1.0 was started again on the copy, it adopted the `.trash` once more and wrote a new mark. The details of the new columns are in [Schemas 36 and 37](#schemas-36-and-37-trash-mark-and-confirmed-sessions).

## From 0.6.0 to 0.7.0

Last checked: 2026-11-27, on amd64, with Docker Compose: the 0.6.0 image (built from the tag `v0.6.0`) and the 0.7.0 image (built from `main` at f9a82d3), with the Compose file of `main`, which is identical to the one of 0.6.0. The images were built locally and tagged, so there was no pull; the trial used an override file to name the container and publish port 18480, and the project name `rel070` (so its volume was `rel070_data`, where yours is `orrby_data`). The test directory and the test provider of single sign-on listened only on 127.0.0.1 of the host, so for them a second override put the container on the host network (`network_mode: host`, `ORRBY_PORT=18470`, `ORRBY_BASE_URL=http://127.0.0.1:18470`, `ORRBY_TOOLS_LISTEN` empty); your Orrby reaches your domain controller and your provider over the network, without this.

1. Back up first ([Back up and restore](backup-restore.md)) and note that you run 0.6.0.
2. The Compose file has not changed since 0.6.0: keep yours and your `docker-compose.override.yml`.
3. Set `ORRBY_IMAGE_TAG=0.7.0`, then `docker compose pull` and `docker compose up -d` (with `--profile outils` when you run the Tools container). In the trial (local images, no pull): `ORRBY_IMAGE_TAG=<0.7.0 image> docker compose -p rel070 up -d` recreated the container in 1.27 s, and `/healthz` answered 200 at 1.40 s.
4. Read the log. Orrby copies the database first (`orrby-33-to-35-<date>.db` in `/data/backups`), then migrates from schema 33 to 35. Wait for `database ready` with `schema_version` 35:

   ```sh
   docker logs orrby | grep -E 'copying|copied|database ready|listening'
   ```

5. Accounts: nothing changes for them. Passwords, sessions, two-step sign-in, API tokens, groups and permissions stay as they are, and nobody signs in through a directory or single sign-on before an administrator adds and sets the component.
6. No component is added by the update. To sign in with Active Directory or LDAP, add Directory (AD/LDAP): Administration > Components, or `docker exec orrby orrby install ldap` ([Directory](directory.md)). Single sign-on is the component Single sign-on (SSO), `orrby install sso`, and needs `ORRBY_BASE_URL` ([Single sign-on](sso.md)). Adding or removing a component copies the database first (`orrby-before-addons-<date>.db` in `/data/backups`).
7. A local account is never merged with an account of the directory or an identity of single sign-on that has the same name: the name waits in Administration > Users > To link, where an administrator links it, renames the local account or ignores it. Until then the local account signs in with its Orrby password only. An identity of single sign-on is linked by the person, from My account > Single sign-on.

Measured in the Docker trial:

- 0.6.0, `up -d` in 0.81 s, set up with the code from `docker logs`: the administrator "alex" and two people, "emma" and "lucas" (three names that are also in the test directory); a folder "Projects" and three files uploaded by tus (a 5 MiB file of random bytes, SHA-256 `7eb016a1542def79...`, and a CSV in the folder, a text file at the root); a team space "HR" with `write` (edit) for "emma" and `read` for "lucas", where "emma" uploaded the CSV by tus; a share link of the 5 MiB file (without options); an API token of "alex" (read and write, 90 days); the account rule changed to ask for a digit (`PATCH /api/v1/admin/password-rules`).
- Updating to 0.7.0: the copy (a 548,864 bytes database, a copy of 544,768 bytes) took 20 ms, `database ready` at schema 35 came 30 ms after it, `orrby listening` 47 ms later. The four files read back with the same SHA-256 (the CSV of "HR" read by "emma"). "HR" was listed in Administration > Team spaces with the same access; "lucas" listed it and was refused an upload (`403 forbidden`). The share link's page answered 200, and a download without a session gave the same SHA-256. The token answered 200 on `/api/v1/spaces`. The account rule still asked for a digit (0.7.0 adds `minKinds`, 0 by default). "alex", "emma" and "lucas" signed in (200), and `orrby list` showed every component "not added".
- Directory: `docker exec ... orrby install ldap` returned in 0.21 s (`ldap added.`). Set for the test Active Directory (Samba 4, LDAPS with its own certificate authority, a service account, the groups `Orrby`, `RH` and `Compta`, the administrators group `OrrbyAdmins`), Test found 8 people. The first sync took 0.04 s: 3 accounts created ("chloe", "hugo", and "sarah" through a nested group) and the 3 groups; a disabled account and an account in none of the groups were not created. "alex", "emma" and "lucas" were not merged: they were listed in To link (source `ldap`, with the local account), stayed `local`, and signed in with their Orrby password; the directory password of "alex" was refused (401). "chloe" signed in with her directory password (200).
- Single sign-on: `orrby install sso` returned in 0.08 s. Set for the test provider (Dex 2.46.1, issuer `https://127.0.0.1:5556/dex`, its certificate authority, the access group `Orrby`, the scopes `openid email profile groups`), Test said the trial succeeded. Without the `groups` scope, Dex sent no groups and every sign-in was refused (`sso sign-in refused` with `reason` `access_group` in the log), although Test said the same. With it, "alex" (local), "chloe" and "sarah" (from the directory) were each refused with `reason` `to_link` and listed in To link (source `oidc`); no account was made or merged. "chloe" then signed in with her password, linked her identity from My account > Single sign-on (her password, then Dex), and signed in with the Dex button; her line left To link.
- Memory (`docker stats`, 3 samples 10 s apart, from 20 s after a start): a fresh start with no component 30.5 to 30.7 MiB; Directory set and synced, after a restart with no request, 32.4 to 32.6 MiB; the same just after a sync (run with a session opened before the restart), 33.8 to 33.9 MiB; Directory and single sign-on after a sync, 33.5 to 33.7 MiB. A sign-in with a password raises it for a while (argon2): 46 to 55 MiB after six of them.
- Image: 27.2 MB on disk (`du -skx /` in the container, as the CI: 27,180 kB, under the limit of 30,000 kB); the 0.6.0 image measured 25.6 MB the same way.

To go back to 0.6.0: 0.6.0 refuses a database at schema 35 and changes nothing, exit code 1, with the message `database schema 35 comes from a newer version of Orrby (this one knows up to 33): run that newer version, or restore a copy from /data/backups: see "Upgrade and roll back" in the README`; with `restart: unless-stopped`, Docker starts it again and again (the trial counted 6 restarts in 5 seconds), so stop it first. In the trial, following [Roll back](#roll-back) with the copy `orrby-33-to-35-<date>.db` (`docker compose stop`, 0.06 s; the `docker run ... alpine:3.24 sh -c` of step 2 with the volume of the project, 0.24 s; then `ORRBY_IMAGE_TAG=0.6.0 docker compose up -d`, `/healthz` 200 after 0.34 s) gave `database ready` at schema 33 with 0.6.0, the four files with the same SHA-256, "HR" with its access ("lucas" still refused an upload), the share link and its download, the token, the account rule, and "alex", "emma" and "lucas" signing in. Everything done since the update is lost: the accounts and groups made by the directory and their personal spaces ("chloe" got 401), the To link list, the linked identities of single sign-on, and the components added with their settings and secrets (`/api/v1/addons/ldap/status` answered `404 addon_not_found`). `/data/backups` also held three `orrby-before-addons-<date>.db`, one for each component added: they are at schema 35, so they cannot take you back to 0.6.0. The log said `orphan sweep held`, as described in [Roll back](#roll-back). The details of the new tables are in [Schemas 34 and 35](#schemas-34-and-35-directory-and-single-sign-on).

## From 0.5.0 to 0.6.0

Last checked: 2026-11-26, on amd64, with Docker Compose: the 0.5.0 image (built from the tag `v0.5.0`) and the 0.6.0 image (built from `main` at d77f287), with the Compose file of `main`, which is identical to the one of 0.5.0. The images were built locally and tagged, so there was no pull; the trial used an override file to name the container and publish port 18460, and the project name `rel060` (so its volume was `rel060_data`, where yours is `orrby_data`).

1. Back up first ([Back up and restore](backup-restore.md)) and note that you run 0.5.0.
2. The Compose file has not changed since 0.5.0: keep yours and your `docker-compose.override.yml`.
3. Set `ORRBY_IMAGE_TAG=0.6.0`, then `docker compose pull` and `docker compose up -d` (with `--profile outils` when you run the Tools container). In the trial (local images, no pull): `ORRBY_IMAGE_TAG=<0.6.0 image> docker compose -p rel060 up -d` recreated the container in 0.45 s.
4. Read the log. Orrby copies the database first (`orrby-31-to-33-<date>.db` in `/data/backups`), then migrates from schema 31 to 33. Wait for `database ready` with `schema_version` 33:

   ```sh
   docker logs orrby | grep -E 'copying|copied|database ready|listening'
   ```

5. Shared spaces: a space without an owner made before 0.6 (a shared space) becomes a team space, with its files and its permissions, and appears in Administration > Team spaces. It has **no limit of its own** until an administrator gives it one there. In 0.5.0 a file sent to such a space had to fit in the quota of the person who sent it, without counting in it afterwards; from 0.6.0 it counts in the space's quota, never in the sender's, so the people who send files there get that room back for their own uploads.
6. Passwords: the rules stay those of 0.5.0 (10 characters for an account, 8 with the four kinds of characters for a link) until an administrator changes them in Administration > Security. A stricter rule never locks anyone out: an old password still signs in, and My account asks for a new one ([Password rules](teams.md#password-rules)).
7. No component is added by the update. To mount Orrby as a drive, add Network drive (WebDAV): Administration > Components, or `docker exec orrby orrby install webdav`; then each person makes an API token in My account ([Mount Orrby as a drive](webdav.md)).

Measured in the Docker trial:

- 0.5.0, started in 0.37 s, set up with the code from `docker logs`: the administrator "alex" and two people, "sam" and "robin"; a folder and three files (a 5 MiB file of random bytes, a text file and a CSV) uploaded by tus; a share link of the 5 MiB file and a drop link on the folder (both without options), and a visitor without a session who sent a 1,048,699 bytes file through the drop link by tus; Notes added by `docker exec ... orrby install notes` and one note.
- 0.5.0 refused an 8-character password with no digit for "sam" (`too_short`: 0.5.0 asks for 10 characters), so "sam" got an 11-letter password with no digit.
- 0.5.0 has no API to make a shared space, nor to set a quota: with the container stopped, the trial added them to a copy of `orrby.db` with SQL (a `managed` space "Team" without an owner, `write` for "sam" and `read` for "robin" on its root, a quota of 3 MiB for "sam") and put the copy back. "sam" then sent a 1 MiB file into "Team" by tus: accepted, and "sam" still used 0 bytes; a 4 MiB file was refused (`413 quota_exceeded`) by the 3 MiB quota of "sam".
- Updating to 0.6.0: the copy (a 577,536 bytes database, a copy of 573,440 bytes) took 16 ms, `database ready` at schema 33 came 28 ms after it, `orrby listening` 62 ms later, and the container was running 0.45 s after the command. The four files read back with the same SHA-256 (the 1 MiB file of "Team" included), and the note was there. The share link still worked: `/s/<token>` answered 200 (with `Referrer-Policy: no-referrer`), and a download without a session gave the same SHA-256; the drop link's page answered 200 and its list of received files named the visitor's file.
- "Team" was listed in Administration > Team spaces with its 1,048,576 bytes, no quota and the access of "sam" and "robin". "sam" still used 0 bytes with a quota of 3 MiB, and the 4 MiB file refused by 0.5.0 was now accepted in "Team".
- With the account rule changed to ask for a digit (`PATCH /api/v1/admin/password-rules`), "sam" signed in with the old password (200), and the answer carried `"passwordChangeAsked": true` (it was absent before the rule changed).
- An API token made by "alex" (`POST /api/v1/account/tokens`, read and write, 90 days, 49 characters): `curl -H "Authorization: Bearer <token>" .../api/v1/spaces` answered 200, and making a link with it answered `403 token_not_allowed`.
- `docker exec ... orrby install webdav` returned after 5.1 s (`webdav added.`; installing Notes on 0.5.0 also took 5.1 s in this trial). `curl -u alex:<token> -X PROPFIND -H "Depth: 1" .../api/v1/addons/webdav/` answered 207 with the space `alex/`, and `.../webdav/alex/Projects/` listed the 5 MiB file, the visitor's file and the CSV with their sizes. "Team" answered 404 to the token of "alex": an administrator's token is never an administrator, and "alex" had no permission on "Team".
- After `docker restart`, `/healthz` answered 200 within 0.47 s.

To go back to 0.5.0: 0.5.0 refuses a database at schema 33 and changes nothing, exit code 1, with the message `database schema 33 comes from a newer version of Orrby (this one knows up to 31): run that newer version, or restore a copy from /data/backups: see "Upgrade and roll back" in the README`; with `restart: unless-stopped`, Docker starts it again and again (the trial counted 6 restarts in 5 seconds), so stop it first. In the trial, following [Roll back](#roll-back) with the copy `orrby-31-to-33-<date>.db` (`docker compose stop`, a `docker run ... alpine:3.24 sh -c` that puts the copy in place of `orrby.db` as in step 2, with the volume of the project, 0.27 s, then `ORRBY_IMAGE_TAG=0.5.0 docker compose up -d`) gave `database ready` at schema 31 with 0.5.0, the four files back with the same SHA-256, the note there, "sam" signing in, and the drive gone (`addon_not_found`). Everything done since the update is lost: groups, team space settings and quotas, permissions, file type rules, password rules, the journal, API tokens (a drive mounted with one stops working), and the components added since. A file sent since the update (here the 4 MiB file of "Team") stays in the storage, not listed by 0.5.0: see [Roll back](#roll-back) for when it is deleted. The details of the new tables are in [Schemas 32 and 33](#schemas-32-and-33-teams).

## From 0.4.0 to 0.5.0

Last checked: 2026-11-24, on amd64, with Docker Compose: the 0.4.0 image (built from the tag `v0.4.0`) and the 0.5.0 image (built from `main` at 8d0cdeb, the same code as the release), with the Compose file of `main`, which is identical to the one of 0.4.0. The images were built locally and tagged, so there was no pull; the trial used an override file to name the container and publish port 18430, and the project name `orrby-v05trial` (so its volume was `orrby-v05trial_data`, where yours is `orrby_data`).

1. Back up first ([Back up and restore](backup-restore.md)) and note that you run 0.4.0.
2. The Compose file has not changed since 0.4.0: keep yours and your `docker-compose.override.yml`.
3. Set `ORRBY_IMAGE_TAG=0.5.0`, then `docker compose pull` and `docker compose up -d` (with `--profile outils` when you run the Tools container). In the trial (local images, no pull): `ORRBY_IMAGE_TAG=v05trial-050 docker compose -p orrby-v05trial up -d` recreated the container in 0.42 s.
4. Read the log. Orrby copies the database first (`orrby-28-to-31-<date>.db` in `/data/backups`), then migrates from schema 28 to 31. Wait for `database ready` with `schema_version` 31:

   ```sh
   docker logs orrby | grep -E 'copying|copied|database ready|listening'
   ```

5. Who may create links: the update writes the server's default from the setup's audience, everyone for "For me and my family", only the people allowed for "For a team". Change it, and the setting of each person, in Administration > Users ([Share links and drop links](links.md)).
6. A copied link starts with `ORRBY_BASE_URL` when it is set, otherwise with the address the browser used: behind a reverse proxy, set `ORRBY_BASE_URL` to the public address ([ORRBY_BASE_URL](configuration.md#orrby_base_url)).
7. No component is added by the update. Devices: Administration > Components, or `docker exec orrby orrby install devices` ([Devices](addons.md#devices)). Adding it makes a copy `orrby-before-addons-<date>.db` first. Each open page of Orrby keeps a WebSocket to `/api/v1/addons/devices/ws`: Caddy passes it as it is; nginx needs `proxy_http_version 1.1;`, `proxy_set_header Upgrade $http_upgrade;` and `proxy_set_header Connection "upgrade";` in the `location` block (not run for this page).

Measured in the Docker trial: 0.4.0 started in 0.75 s and set up with the code from `docker logs`; a folder and six files (a 5 MiB file of random bytes and five small ones: a text file, a list, a CSV, a JSON file and a file of one byte) uploaded by tus; Notes and Reminders added by `docker exec ... orrby install` (0.10 s and 0.08 s); two notes and one reminder. Updating to 0.5.0: the copy (a 585,728 bytes database, a copy of 581,632 bytes) took 13 ms, `database ready` at schema 31 came 5 ms after it, `orrby listening` 70 ms after the start, and the container was running 0.42 s after the command; the six files read back with the same SHA-256, and the two notes and the reminder were there. A share link of the 5 MiB file, made without options (it ends in 7 days): its page `/s/<token>` answered 200 (with `Referrer-Policy: no-referrer`), and a download without a session gave the same SHA-256. A drop link on the folder (7 days by default): a visitor without a session uploaded a 1,048,699 bytes file by tus through `/api/v1/public/<token>/upload`; it landed in the folder with the same SHA-256 and the link's list of received files named it, with the name the visitor gave. `docker exec ... orrby install devices` took 0.10 s (`devices added.`), `install calendar` 0.07 s and `install convert` 0.08 s (Convert waits for the Tools container, which the trial did not start). After `docker restart`, `/healthz` answered 200 within 0.41 s.

To go back to 0.4.0: 0.4.0 refuses a database at schema 31 and changes nothing, exit code 1, with the message `database schema 31 comes from a newer version of Orrby (this one knows up to 28): run that newer version, or restore a copy from /data/backups: see "Upgrade and roll back" in the README`; with `restart: unless-stopped`, Docker starts it again and again (the trial counted 6 restarts in 5 seconds), so stop it first. In the trial, following [Roll back](#roll-back) with the copy `orrby-28-to-31-<date>.db` (`docker compose stop`, the `docker run ... alpine:3.24 sh -c` command of step 2 with the volume of the project, 0.27 s, then `ORRBY_IMAGE_TAG=0.4.0 docker compose up -d`) gave `database ready` at schema 28 with 0.4.0, the six files back with the same SHA-256, the two notes and the reminder there, and Devices gone (`addon_not_found`; the components were Notes and Reminders again). Everything done since the update is lost: the links (their addresses stop working), the list of received files, the devices and the files waiting for them, and the components added since. The files received through a drop link stay in the storage, not listed by 0.4.0: see [Roll back](#roll-back) for when they are deleted. The details of the new tables are in [Schemas 29 to 31](#schemas-29-to-31-links-and-files-of-components).

## From 0.3.0 to 0.4.0

Last checked: 2026-11-21, on amd64, with Docker Compose: the 0.3.0 image (built from the tag `v0.3.0`, in 64 s) with the Compose file of 0.3.0, then the 0.4.0 image (built from `main` at 7260114, the same code as the release, in 53 s) and the Compose file of `main`, which was then identical to the one of 0.3.0 (the memory of the Tools container went from 512 MB to 1 GB after the trial, on 2026-11-22). The Tools image was built from `main` with `docker build -f tools/Dockerfile` (29 s). The images were built locally and tagged, so there was no pull; the trial used an override file to name the container and publish port 18095.

1. Back up first ([Back up and restore](backup-restore.md)) and note that you run 0.3.0.
2. Take the new `deploy/docker-compose.yml` and keep your `docker-compose.override.yml`. The file changed in one place since 0.3.0: the Tools container has 1 GB of memory instead of 512 MB (`mem_limit` and `memswap_limit`), which lets Convert take larger pictures; if you keep your own copy, change those two lines in it.
3. Set `ORRBY_IMAGE_TAG=0.4.0`, then `docker compose pull` and `docker compose up -d` (with `--profile outils` when you run the Tools container). In the trial (local images, no pull): `ORRBY_IMAGE_TAG=v04trial-main docker compose up -d` recreated the container in 0.57 s.
4. Read the log. Orrby copies the database first (`orrby-27-to-28-<date>.db` in `/data/backups`), migrates from schema 27 to 28, and the components already added update their own tables when they start. Wait for `database ready` with `schema_version` 28:

   ```sh
   docker logs orrby | grep -E 'copying|copied|database ready|listening'
   ```

5. No component is added by the update. Calendar and Convert: Administration > Components, or `docker exec orrby orrby install calendar` and `docker exec orrby orrby install convert` ([Components](addons.md)). Adding one makes a copy `orrby-before-addons-<date>.db` first.
6. Convert needs the Tools container: `docker compose --profile outils up -d`. Wait until `docker compose --profile outils ps` shows it `healthy` (about 10 seconds) before converting: right after it started, a conversion was refused with `tools_missing` ("Conversions need the Tools service") and Convert's status said it was not available; a moment later both were fine. Its memory is the `mem_limit` of `deploy/docker-compose.yml` and decides how large a picture can be converted: [Memory of the Tools container](addons.md#memory-of-the-tools-container).
7. The Orrby image no longer has `apk`, and its `wget` does not speak HTTPS. The health check (`wget` on `http://127.0.0.1:8080/healthz`) and `docker exec orrby orrby ...` are not concerned.

Measured in the Docker trial: 0.3.0 set up with the code from `docker logs`, a folder, a 5 MiB file and five small ones uploaded (tus: a text file, a list, a CSV, a 103 KB PNG, a 2 KB MP4), Notes and Reminders added by `docker exec ... orrby install` (0.17 s and 0.10 s), two notes (one linked to the folder) and one reminder. Updating to 0.4.0: the copy (a 565,248 bytes database, a copy of 561,152 bytes) took 14 ms, `database ready` at schema 28 came 4 ms after it, `orrby listening` 60 ms after the start, and the container was running 0.57 s after the command; the six files read back with the same SHA-256, the two notes, their link to the folder and the reminder were there, and the list of tasks answered empty. `docker exec ... orrby install calendar` took 0.21 s and `install convert` 0.14 s, each with its copy (Convert answered "waits for the Tools container"); a weekly event was created and listed. `docker compose --profile outils up -d` started the Tools container in 0.38 s. With it healthy, a 103 KB PNG became an 8,248 bytes JPG and the 2 KB MP4 became `sample (2).mp4` (the name `sample.mp4` was taken), both done 1.32 s after the request. A zip of three files (44 bytes, 0.16 s) and the zip of the whole folder (8 files and 1 folder, 5,359,041 bytes, 0.13 s) passed Python's `zipfile.testzip()`, and the three small files in the first had the same SHA-256 as the originals.

To go back to 0.3.0: 0.3.0 refuses a database at schema 28 and changes nothing, exit code 1, with the message `database schema 28 comes from a newer version of Orrby (this one knows up to 27): run that newer version, or restore a copy from /data/backups: see "Upgrade and roll back" in the README`; with `restart: unless-stopped`, Docker starts it again and again (the trial counted 6 restarts in 5 seconds), so stop it first. In the trial, following [Roll back](#roll-back) with the copy `orrby-27-to-28-<date>.db` (`docker compose stop`, the `docker run ... alpine:3.24 sh -c` command of step 2 with the volume of the project, 0.39 s, then `ORRBY_IMAGE_TAG=0.3.0 docker compose up -d`) gave `database ready` at schema 27 with 0.3.0, the six files back with the same SHA-256, the two notes and the reminder there, and Calendar gone (`addon_not_found`; the list of components had no Calendar and no Convert). Everything done since the update is lost: calendar events, the Convert component, and the list of the work shown in Activity. The details of the new table are in [Schema 28](#schema-28-task-queue).

## From 0.2.0 to 0.3.0

Last checked: 2026-11-20, on amd64, with Docker Compose: the 0.2.0 image (built from the tag `v0.2.0`) with the Compose file of 0.2.0, then the 0.3.0 image (built from `main` at 4f07d64, the same code as the release) and the Compose file of `main`, which is identical to the one of 0.2.0. On 2026-11-19 the same update had been checked on the release binary of 0.2.0 replaced by a binary built from `main`, with a mounted space of 303 files.

1. Back up first ([Back up and restore](backup-restore.md)) and note that you run 0.2.0.
2. Take the new `deploy/docker-compose.yml` and keep your `docker-compose.override.yml` (the file did not change between 0.2.0 and 0.3.0).
3. Set `ORRBY_IMAGE_TAG=0.3.0`, then `docker compose pull` and `docker compose up -d` (with `--profile outils` when you run the Tools container). In the trial (local images, no pull): `ORRBY_IMAGE_TAG=0.3.0 docker compose up -d` recreated the container in 0.4 s.
4. Read the log. Orrby copies the database first (`orrby-25-to-27-<date>.db` in `/data/backups`), migrates from schema 25 to 27, and the components already added update their own tables when they start (Notes builds a new search index of its notes; Video previews a table of refused sources). Wait for `database ready` with `schema_version` 27:

   ```sh
   docker logs orrby | grep -E 'copying|copied|database ready|listening'
   ```

5. No component is added by the update. Version history and Reminders: Administration > Components, or `docker exec orrby orrby install history` and `docker exec orrby orrby install reminders` ([Components](addons.md)). Adding them makes a copy `orrby-before-addons-<date>.db` first.

Measured in the Docker trial: 0.2.0 set up with the code from `docker logs`, a folder, a 5 MiB file and three small ones uploaded (tus), Notes added by `docker exec … orrby install notes` with three notes, one linked to the folder. Updating to 0.3.0: the copy (405,504 bytes) took 10 ms, `database ready` at schema 27 came 16 ms after it started, the container was running 0.4 s after the command; all four files read back with the same SHA-256, and the notes and the link to the folder were there. `docker exec … orrby install history` took 0.08 s and `install reminders` 0.10 s, each with its copy; a reminder was created, the spaces showed `history: true`. Two-step sign-in was turned on (10 recovery codes): after it, the password alone gave only the challenge (200 with `twoFactor`), and no session (`/auth/me` answered 401).

To go back to 0.2.0: 0.2.0 refuses a database at schema 27 and changes nothing, exit code 1, with the message `database schema 27 comes from a newer version of Orrby (this one knows up to 25): run that newer version, or restore a copy from <data>/backups`; with `restart: unless-stopped`, Docker starts it again and again (the trial counted 5 restarts in 5 seconds), so stop it first. In the trial, following [Roll back](#roll-back) with the copy `orrby-25-to-27-<date>.db` (`docker compose stop`, the `docker run … alpine:3.24 sh -c` command of step 2 with the volume of the project, then `ORRBY_IMAGE_TAG=0.2.0 docker compose up -d`) gave `database ready` at schema 25 with 0.2.0, the files back with the same SHA-256, the notes there, and the two-step sign-in endpoints answering 404. Everything done since the update is lost: two-step sign-in (the account signs in with its password alone again), reminders and old versions. The details of the new tables are in [Schema 27](#schema-27-version-history).

## From 0.1.0 to 0.2.0

Last checked: 2026-11-18, with the 0.1.0 release binary replaced by a binary built from `main` (4ca6e51) on the same data folder, once with local storage (300 files, a mounted space, a trash) and once with S3 storage (MinIO), then back to 0.1.0 by the copy. The same day, the Docker Compose route was checked too: an image at schema 14 with the 0.1.0 compose file, then the 0.2.0 image and compose file (database copy, files unchanged, `tools-secret` volume made and the Tools container accepted), the old image refused on the upgraded database, and back by the copy with the commands below.

1. Back up first ([Back up and restore](backup-restore.md)) and note that you run 0.1.0.
2. Take the new `deploy/docker-compose.yml` and keep your `docker-compose.override.yml`. The new file declares the `tools-secret` volume and `init: true` for the Tools container; if you run Tools, you need both ([the details](#tools-container-shared-secret-02)).
3. Set `ORRBY_IMAGE_TAG=0.2.0`, then `docker compose pull` and `docker compose up -d` (with `--profile outils` when you run the Tools container).
4. Read the log. Orrby copies the database first (`orrby-14-to-25-<date>.db` in `/data/backups`) and migrates from schema 14 to 25: the migrations only add tables and triggers, and one builds the index of names for search (about 1 second per 100,000 files and folders: [the part below](#schemas-15-to-19-name-index-and-change-feed)). Wait for `database ready` with `schema_version` 25.
5. No component is added by the update: Administration > Components, or `docker exec orrby orrby install notes` ([Components](addons.md)).

Measured in that trial: from the line that starts the copy to `database ready`, 28 ms with 300 files (20 ms with S3); every file read back with the same SHA-256, the trash, favorites, search, the storage report and a mounted space worked, and Notes could be added and linked to a file.

To go back to 0.1.0: 0.1.0 refuses a database at schema 25 and changes nothing ("database schema 25 comes from a newer version of Orrby"), so follow [Roll back](#roll-back) with the copy `orrby-14-to-25-<date>.db`. What was done in Orrby since the update (favorites, notes, a restored trash item) is lost, and the files added since stay in the storage, as described there.

## Upgrade

From 1.2.0, Orrby tells administrators when a new version is out: once a day it asks GitHub for the number of the latest release, and when it is newer than the one running, a banner shows at the top of Administration and a dot on its menu entry. Administration, About, **Updates** gives the new version, a link to what changed and the steps below for the way Orrby is installed (Docker Compose, Podman, or the binary with systemd), each command with a copy button, and a choice of the other ways above them. Orrby never updates itself. To turn the check off, untick **Check every day for a new version** in Administration, About, then **Save**: Orrby then makes no request at all, and the notice goes. What the request sends: see [Installation](installation.md#what-orrby-sends-out).

1. Back up first (see [Back up and restore](backup-restore.md)), and note the version you run now: that is the tag to go back to. Orrby writes it in its log when it starts, and shows it in Administration, About (the same page gives the data folder and the schema number of the database, which "Read the logs" below also explains):

   ```sh
   docker logs orrby | grep 'orrby listening'
   ```

   ```
   "msg":"orrby listening","version":"1.0.0","addr":":8080"
   ```

   The `version` of a published image is its tag (`1.0.0`, set by `.github/workflows/release.yml`); an image you built yourself shows the `VERSION` build argument, which `make docker` sets to the commit it was built from (`9ce2cfe`); a plain `docker build .` gives `dev`. If you run `latest`, write that version in `ORRBY_IMAGE_TAG` now, so you always know it. The published versions are on the [releases page](https://github.com/quelquun667/orrby/releases); each release is tagged with its full version (`0.2.0`) and its minor version (`0.2`) on the image.

2. In the folder of `docker-compose.yml`. It takes `latest` by default; if you set `ORRBY_IMAGE_TAG`, change it first, in your shell or in the `.env` file next to `docker-compose.yml`:

   ```sh
   export ORRBY_IMAGE_TAG=<new version>
   ```

   Then pull the new image and restart:

   ```sh
   docker compose pull
   docker compose up -d
   ```

3. Read the logs: `docker logs orrby`. When the new version changes the database schema, Orrby copies the database before migrating it:

   ```
   "msg":"copying the database before migrating","size_bytes":684032,"dir":"/data/backups","from_schema":35,"to_schema":37
   "msg":"database copied before migrating","backup":"/data/backups/orrby-35-to-37-20261203T073444Z.db","from_schema":35,"to_schema":37
   "msg":"database ready","path":"/data/orrby.db","schema_version":37,"boot_count":2
   ```

   The copy is named `orrby-<old schema>-to-<new schema>-<UTC date and time>.db`. The schema your database is at is the `schema_version` of the `database ready` line, at every start (`docker logs orrby | grep 'database ready'`). Orrby keeps the last 3 copies, plus the one taken before the update in progress. Each migration is applied whole or not at all, but an update that runs several keeps the ones that succeeded before the one that failed. The server does not start, the log says why and names the copy, and the copy is still there. An older version of Orrby then refuses the partly migrated database: to run it again, restore the copy (see "Roll back").

An update that does not change the schema takes no copy. These copies only protect the database, in the same volume: they do not replace the backup of step 1.

### With Podman

Not run yet: these commands were written from the Docker ones and have not been run on a machine with Podman (a rootless Podman with `podman compose` and the `deploy/docker-compose.yml` of the release). This note is replaced by the date of the check and what was run when it is done.

The image and the volume are the same as with Docker, so the back-up and the roll back are the same too ([Back up and restore](backup-restore.md)). Orrby knows it runs under Podman when the image is run by Podman (`container=podman`, or the file `/run/.containerenv` in the container): Administration, About then shows **Podman** as the detected installation.

Go to the folder of `docker-compose.yml`. The file takes `latest` by default; if you set `ORRBY_IMAGE_TAG`, change it first, in your shell or in the `.env` file next to `docker-compose.yml`:

```sh
export ORRBY_IMAGE_TAG=<new version>
```

Then pull the new image and restart:

```sh
podman compose pull
podman compose up -d
```

Read the log (the line `database ready` gives the schema of the database, as in step 3 above):

```sh
podman logs orrby | grep 'database ready'
```

### Without Docker (binary and systemd)

Not run for this page. Back up first ([Back up and restore](backup-restore.md#without-docker-binary-and-systemd)), download the new archive and check it as in [Installation](installation.md#binary-and-systemd), then replace the program and restart. Keep the previous program, to be able to go back:

```sh
sudo systemctl stop orrby
sudo cp /usr/local/bin/orrby /usr/local/bin/orrby.old
sudo install -m 0755 orrby /usr/local/bin/orrby
sudo systemctl start orrby
journalctl -u orrby | grep -E 'copied before|reusing the copy|database ready'
```

The copies of the database taken before a migration are in `/var/lib/orrby/backups`. To go back, replace `orrby.db` by the copy as in "Roll back" below (with the service stopped, and `chown orrby:orrby` on the file), and put `orrby.old` back as `/usr/local/bin/orrby`.

## Roll back

You can go back to the version you ran before, as long as the update took a copy (a line `database copied before migrating` in its logs, or `database copied before the addons migrate` when only components were updated, or `database copied` with `"before":"addons"` when a component added from Administration or with `orrby install` was migrated). The older version has to get the database as it was, so the new database is replaced by the copy. **What was done in Orrby since the update is lost** (files added, folders and users created, settings changed). Files that you purged from the trash since the update are gone from the disk, and the restored database still lists them: they can be missing.

The files added since the update are still in the storage, but the copy does not name them. Orrby does not delete them: the storage holds a marker written by the newer database, and while it does not match the database, the daily cleanup of the objects nothing names deletes nothing and logs `orphan sweep held` with `the storage was last swept by another database`. Keep the newer database aside (step 2 below copies it to `/data/before-rollback/`): if you go back to the newer version with it, those files come back. Once you are sure you will not, remove the marker; the next cleanup (an hour after a start, then every day) deletes the objects nothing names and older than 24 hours:

```sh
docker run --rm -v orrby_data:/data alpine:3.24 rm /data/files/objects/00/00000000-0000-0000-0000-000000000000
```

With S3 storage, the marker is the object `<prefix>00000000-0000-0000-0000-000000000000` of the bucket: delete it with the tool you use for the bucket. Checked on 2026-11-29 on a running image: after the rollback the log said `orphan sweep held` with `the storage was last swept by another database`, and the command above removed the marker (the tests of `internal/api/orphans_marker_test.go` cover the sweep itself). A backup made after the last start, put back before the next start or cleanup, matches the marker: the files added after that backup are then deleted 24 hours later.

**Calendar sync (CalDAV)**: after a roll back, the database is older than the storage, which the first start sees (the marker above). Orrby then draws a new sync generation, once, and logs `calendar sync: the database is older than the storage (a copy put back): a new sync generation, devices load their calendars again`; the phones and computers that sync reload their calendars at their next sync, and nothing is to be done. Checked on 2026-12-07 on a binary built at `v1.5.0-55-g95e06b79`: an older copy put over the database, then the start. A whole volume put back with local storage is the case Orrby cannot see: see [Calendar sync after the volume is put back](backup-restore.md#calendar-sync-after-the-volume-is-put-back).

1. Stop Orrby and list the copies:

   ```sh
   docker compose --profile outils stop
   docker run --rm -v orrby_data:/data alpine:3.24 ls -l /data/backups
   ```

2. Choose the copy named `orrby-<schema you go back to>-to-<schema you left>-...`, the one dated just before the update (here `orrby-35-to-37-20261203T073444Z.db`), and put it in place of `orrby.db`. Remove `orrby.db-wal` and `orrby.db-shm` too: they belong to the database you replace, and Orrby would apply them to the copy.

   ```sh
   COPY=orrby-35-to-37-20261203T073444Z.db
   docker run --rm -e COPY=$COPY -v orrby_data:/data alpine:3.24 sh -c '
     mkdir -p /data/before-rollback &&
     cp /data/orrby.db* /data/before-rollback/ &&
     cp /data/backups/$COPY /data/orrby.db &&
     rm -f /data/orrby.db-wal /data/orrby.db-shm &&
     chown 1000:1000 /data/orrby.db &&
     chmod 600 /data/orrby.db'
   ```

   When the update migrated only components (the core's schema did not change, so there is no `orrby-<schema>-to-<schema>-...` copy of that day), choose the copy named `orrby-before-component-update-...` dated just before the update, and put it back the same way:

   ```sh
   COPY=orrby-before-component-update-20261204T091500Z.db
   ```

   An update of the components takes one copy, before any of them migrates. When a migration fails, the next starts of the same version take no other copy until the update succeeds: they reuse that one, and the error in Administration, Components names it (`the copy taken before this update is ...`). The copy the errors name always takes you back to the version that ran just before this one. When a component removed earlier was migrated by adding it again (Administration or `orrby install`), its copy is the `orrby-before-addons-...` that add took, or, when an update of the components had not finished then, the copy of that update; the error names it the same way.

   When the update migrated both the core and components, the components take no copy of their own: they use the core's, `orrby-<schema>-to-<schema>-...`, taken first, and their errors name it. Put that one back.

   Another version that starts ends an update of the components that had not finished: a newer one, or the older one started again without putting the copy back. The next update of the components then takes a new copy, of the database as the version that ran just before left it (a component that had failed is still at its older schema, the others at their newer one). The older copies stay in `/data/backups` for a while (the newest three of each kind are kept): to go back further than the version that ran just before, take the one dated just before the update you want to undo.

   A component removed (its data kept) while an update of the components had not finished no longer holds that update open: once the other components reach their new version, the update is over, and the next one takes a copy of its own. Adding the component again takes a copy of the database as it is then.

   If the copy the errors name was removed by hand, the next start takes a new one, of the database as it is then: it holds the components that did migrate at their newer schema, which the older version refuses for them.

   Without that, the older version starts but keeps those components in error: Administration, Components shows `migrations: schema version 4 is newer than this build's 3`.

   Leave `secret.key` where it is: it is the same key before and after.

3. Set the old tag and start:

   ```sh
   export ORRBY_IMAGE_TAG=<old version>
   docker compose up -d
   docker logs orrby
   ```

   The log shows `database ready` with the old `schema_version`, and `http://<server-ip>:8080/healthz` answers 200.

Do not start an older Orrby on the migrated database without these steps. Orrby refuses a database from a newer version: it stops with exit code 1 and `database schema 37 comes from a newer version of Orrby (this one knows up to 35): run that newer version, or restore a copy from /data/backups: see "Upgrade and roll back" in the README`, and leaves the database untouched. With the Compose file's `restart: unless-stopped`, Docker starts that older container again and again (`docker compose ps` shows `Restarting (1)`) and the same message fills the log: stop it with `docker compose stop orrby`, then either run the newer version again, or roll back as above.

To undo a rollback you made too early, restore the backup taken in step 1 of the upgrade ([Restore](backup-restore.md#restore-the-volume)).

## Tools container: shared secret (0.2)

This part concerns an installation that runs the Tools container (`docker compose --profile outils up -d`) and updates to 0.2.

Last checked: 2026-11-18, by the tests of `internal/tools/secret_test.go` and `tools/test-image.sh`, and with the binary and the Tools image built from the same branch.

From 0.2 the Tools container answers only the jobs that carry a secret Orrby writes at each start into a volume both containers mount (`tools-secret`). The Compose file of 0.2 declares that volume and an init for the Tools container (`init: true`). With the Compose file of an earlier version the images still update, but the Tools container has no secret: it refuses every job (`no_secret`), Orrby logs `tools: the Tools service refuses Orrby's shared secret: video previews wait for it; both containers must mount the tools-secret volume (docs/upgrade.md)` and video previews wait. Nothing else changes, no data is touched.

Take the new `deploy/docker-compose.yml` (keep your `docker-compose.override.yml` as it is), then recreate both containers:

```sh
docker compose --profile outils up -d
```

When Orrby starts, or when a component that needs Tools is added, it checks the container and says `tools: the Tools service is ready (the sample video was read through a job token)`. If Orrby was already running when Tools started, that line comes at the next of these two events; recreating Orrby (`docker compose --profile outils up -d --force-recreate orrby`) gives it at once.

## Schemas 15 to 19: name index and change feed

This part concerns the update from 0.1.0 (schema 14) to 0.2 (schema 19 or later).

Last checked: 2026-11-16, by the tests of `internal/db/v02schema_test.go` with `ORRBY_V02_NODES=100000`, on a container with 4 shared cores; the first scan on 2026-11-17, by `internal/space/scanbench_test.go` with `ORRBY_SCAN_NODES=100000`, on the same machine.

These migrations only add tables and triggers. One of them fills the index of names (used by search) with every file and folder already known, so the first start after the update takes longer than the usual second: 1.0 s for 100,000 files and folders on the machine above, copy of the database included, and in proportion for more. Wait for `database ready` in the log before you open Orrby.

From schema 19 on, each file or folder added, changed, renamed, moved, trashed, restored or deleted writes into the name index and the change feed as it happens. Measured on 100,000 items on the same machine:

- the first scan of a folder already on the server (a mounted space) of 100,000 files uses 20 s of processor time, against 16 s without these triggers and 49 s with 0.1.0, which wrote each item with its own statement;
- deleting a space of 101,000 items took 5.5 s instead of 1.8 s, in one transaction: other changes wait for it.

To roll back to 0.1.0, follow [Roll back](#roll-back) with the copy named `orrby-14-to-<schema>-<UTC date and time>.db`, where `<schema>` is the schema of the version you updated to (25 since the schemas below): 0.1.0 refuses a database at schema 15 or later.

## Schemas 36 and 37: trash mark and confirmed sessions

Last checked: 2026-12-03, against the migrations `00036_mount_trash_mark.sql` and `00037_session_confirmed.sql`, and on an image built from `main` (f40c179) updated from 0.7.0, put back by the copy and updated again (see "From 0.7.0 to 1.0.0" above); not yet on a release image.

- Schema 36: `trash_mark` on `mounts`, the secret of the file `.trash/.orrby-trash-mark` that Orrby writes in the trash of a mounted space. It is empty until the first start of 1.0, which adopts the `.trash` already there and writes the mark; it never changes afterwards.
- Schema 37: `confirmed_at` on `sessions`, when the person last proved it was them (the sign-in, a password change, two-step sign-in turned on or off, or `POST /api/v1/auth/confirm`). Sessions opened before have none, so their first sensitive action asks for a confirmation.
- Only additions; the update copies the database first (`orrby-35-to-37-<UTC date and time>.db`, one copy for the two migrations). 0.7 refuses a database at schema 37: to go back, follow [Roll back](#roll-back) with that copy.

## Schemas 34 and 35: directory and single sign-on

Last checked: 2026-11-27, against the migrations `00034_directory.sql` and `00035_identity_name.sql`, and on an image built from `main` (f9a82d3) updated from 0.6.0 and put back by the copy (see "From 0.6.0 to 0.7.0" above); not yet on a release image.

- Schema 34: on users, `display_name` and `email` (what the directory or the provider says), `disabled_by` (`admin` or `directory`: a sync enables again only an account it disabled itself, and an account disabled before 0.7 counts as disabled by an administrator), `directory_seen_at` and `directory_missing_since` (the "Gone from the directory" list), `directory_sid` (the Windows SID, for the import of Windows rights) and `must_change_password` (set by `orrby admin reset-password`); on groups, `directory_seen_at`, `directory_missing_since` and `directory_sid`; the tables `user_identities` (an account linked to an identity of single sign-on, always by issuer and subject, never by email or name), `directory_conflicts` (the To link list; a trigger deletes the lines of a local account when it is deleted) and `directory_sync_changes` (the accounts each applied sync disabled, kept 24 hours, so that many small syncs are held like one big one). Existing accounts and groups are not changed.
- Schema 35: `name` on `user_identities`, the name the provider gave when the identity was linked, shown in My account and the Journal.
- Only additions; the update copies the database first (`orrby-33-to-35-<UTC date and time>.db`, one copy for the two migrations). 0.6 refuses a database at schema 35: to go back, follow [Roll back](#roll-back) with that copy.

## Schemas 32 and 33: teams

Last checked: 2026-11-26, against the migrations `00032_teams.sql` and `00033_tasks_by_token.sql`, and on an image built from `main` (d77f287) updated from 0.5.0 and put back by the copy (see "From 0.5.0 to 0.6.0" above); not yet on a release image.

- Schema 32: quotas of people (`quota_unlimited`, `quota_alert_percent`, `quota_full_mode`), of groups (`quota_bytes` and the same three) and of team spaces (`quota_bytes`, `quota_alert_percent`, `quota_full_mode`); `deleted_at` on spaces (a deleted team space is kept 30 days); `password_changed_at` and `password_outside_rule_at` on users; the tables `file_type_rules`, `audit_log` (the journal) and `api_tokens` (only the SHA-256 of each token); triggers that check the settings of the teams, and that forget the "Create links" setting of a deleted group or person. A space without an owner made before 0.6 is a team space as it is: it is not changed, and its quota is empty (no limit).
- Schema 33: `by_token` on `tasks`, so that a task asked for with an API token runs with the rights of that token, never as an administrator.
- Only additions; the update copies the database first (`orrby-31-to-33-<UTC date and time>.db`, one copy for the two migrations). 0.5 refuses a database at schema 33: to go back, follow [Roll back](#roll-back) with that copy.

## Schemas 29 to 31: links and files of components

Last checked: 2026-11-24, against the migrations `00029_addon_blobs.sql`, `00030_share_links.sql` and `00031_link_received.sql`, and on an image built from `main` (8d0cdeb) updated from 0.4.0 and put back by the copy (see "From 0.4.0 to 0.5.0" above); not yet on a release image.

- Schema 29: `addon_blobs` and `addon_blob_saves`, the whole files a component holds for a while (Devices: a file on its way to another device), counted in the quota of their owner ([Files a component keeps outside the person's files](addons.md#files-a-component-keeps-outside-the-persons-files)).
- Schema 30: `share_links` (share and drop links: item, kind, end date, password hash, limits and counters, disabled date) and `link_permissions` (the setting "Create links" of a person or a group), and the settings key `link_creation_default`, written from the setup's audience.
- Schema 31: `link_received`, one row per file that arrived through a drop link (the file, the name the visitor gave, its size and the date).
- Only additions; the update copies the database first (`orrby-28-to-31-<UTC date and time>.db`, one copy for the three migrations). 0.4 refuses a database at schema 31: to go back, follow [Roll back](#roll-back) with that copy.

## Schema 28: task queue

Last checked: 2026-11-21, by `TestTasksUpgradeFrom27` (`internal/db/tasks_upgrade_test.go`) and on an image built from `main` (7260114) updated from 0.3.0 and put back by the copy (see "From 0.3.0 to 0.4.0" above); not yet on a release image.

- One new table, `tasks` (owner, kind, state, progress, input and output file, error code, dates in Unix milliseconds), and its indexes. Nothing else changes; the update copies the database first (`orrby-27-to-28-<UTC date and time>.db`).
- A task left running by a stop is queued again at the next start. Finished tasks are removed a week after they ended, by an hourly core task.
- 0.3 refuses a database at schema 28: to go back, follow [Roll back](#roll-back) with that copy. Tasks created since are lost.

## Schema 27: version history

This part concerns the update to 0.3 from schema 25 or lower.

Last checked: 2026-11-19, by `internal/db/history_upgrade_test.go` (a schema 25 database with 100,000 files, then the migration and the add of the component) and `internal/addonhost/history_restart_test.go`, and on a binary and then an image built from `main` (4f07d64) updated from 0.2.0 (see "From 0.2.0 to 0.3.0" above); not yet on a release image.

- **Nothing is recorded before the component is added.** The migration adds the history tables and their triggers, and changes no existing row: until an administrator adds Version history (Administration > Components, or `orrby install history`), the triggers write nothing. On the test database, the migration took of the order of 0.5 to 1 s (it varies with the load of the server).
- **Adding it writes one line per file or folder** of every managed space (the starting state of the timeline), in one transaction: the database is held for writing meanwhile, of the order of 0.5 to 1 s for 100,000 files and folders (it varies with the load of the server). Uploads and renames made during it wait, then go through. Restarting Orrby does not write it again: the timeline keeps its start until the component is removed.
- **Rolling back to the copy taken before the update erases the history**: that copy has no history tables. The old contents kept for the history are then named by nothing in the database, and the storage marker keeps them, as for the files added since the update (see [Roll back](#roll-back)).
- **0.3 brings schema 26 too** (two-factor sign-in). A database already at 27 refuses a 26 that arrives after it: the start stops with `detected 1 missing (out-of-order) migration lower than database version (27): version 26`. Update to a release (which carries both), never from a build of one branch to a build of another.

The rollback copy of this update is named `orrby-25-to-27-<UTC date and time>.db` (from the schema you had to the last one of the release); 0.2 refuses a database at schema 26 or 27.

## Schema 25: posters of components

This part concerns the update to 0.2 from schema 24 or lower.

Last checked: 2026-11-18, by `internal/db/v02schemad_test.go`, `internal/api/addon_thumbs_test.go` and `internal/addonhost/videopreviews_test.go`, and on the release binary in Docker with the Video previews component.

This migration only adds two triggers, and changes no existing row:

- `thumbnails_addon_content`: when the content of a file changes, the thumbnails a component made of it (a video poster) are deleted, and the file shows none until the component makes a new one;
- `node_changes_type`: when Orrby reads from a file's content a type other than the one it had (a file of a mounted space is first named by its extension), the change feed gets a `content` row, so a component that follows videos learns of it.

The rollback copy of this update is named `orrby-24-to-25-<UTC date and time>.db`; 0.2 builds at schema 24 refuse a database at schema 25.

## Schema 24: files queued for their content hash

This part concerns the update to 0.2 from schema 23 or lower.

Last checked: 2026-11-17, by `internal/db/v02schemac_test.go` and `internal/api/hashes_test.go`, and on the binary with a mounted folder.

This migration only adds two triggers: a file is queued for its content hash when another live file of the same space has its size (the only files that can be duplicates), when it lands, changes, is restored or is moved. It changes no existing row and reads no file: the files already there are queued when the Storage page asks for duplicates. Each new or changed file pays at most four lookups in the size index, however many files share its size.

The first scan of a mounted space keeps the figures of the part [Schemas 15 to 19](#schemas-15-to-19-name-index-and-change-feed): measured again at schema 24 on 2026-11-18 with `internal/space/scanbench_test.go` and `ORRBY_SCAN_NODES=100000`, alternating with and without these two triggers, it used 20.5 and 20.6 s of processor time with them and 21.4 and 20.5 s without. The files of that measure are empty, and empty files are never queued: a scan of files of many equal sizes also pays the queue's rows.

## Schemas 20 to 23: content hashes, preferences and the largest files

This part concerns the update to 0.2 from schema 19 or lower.

Last checked: 2026-11-16, by `internal/db/v02schemab_test.go` and `internal/space/scanbench_test.go` with 100,000 files, on a container with 4 shared cores.

These migrations only add: a queue for the background hashing of files, the preferences of each account (the layout of the home page), an index of the files of each space by size (the largest files of the Storage page), and the addon that made a thumbnail, if any. They change no existing row: from schema 19, 100,000 files migrate in 0.35 s, copy of the database included.

A file whose content changes loses its stored hash until it is hashed again. The figures of the first scan in the part above were measured at schema 23: they include these migrations.

## Schema 13: account and space ids never given out twice

This part concerns only a database made by an image built before commit d3a30da (2026-11-16), at schema 12 or lower: every published release starts at schema 14 or later. The `database ready` line tells your schema.

Last checked: 2026-11-16, by the tests of `internal/db/ids_migrate_test.go` and `internal/db/ids_guards_test.go` (a process killed during the migration, a full disk, a failed statement) and on a database made by the binary of `main`.

Schema 13 rebuilds the `users` and `spaces` tables so that the id of a deleted account or space is never given to a new one (issue #75). It is the only migration that rewrites tables instead of only adding to them. It runs in one transaction:

- If Orrby is stopped or killed, or the disk fills up, during the migration, the transaction of this migration is rolled back: the database keeps every migration before 13 that already ran (from schema 11, it is left at 12), the log shows the error and the name of the copy, and the next start runs the migration again. To go back to the older version instead, restore the copy. Free some space first if the disk was full.
- If the log says `CHECK constraint failed` (a rule of `users` or `spaces`, or `integrity_check_is_ok`), these two tables already held a row that breaks a rule of the schema. Every start fails the same way, and the copy holds the same row: roll back as below, and open an issue with the log line. A defect in another table does not stop this migration.
- If Orrby still does not start after that, roll back as above with the copy named `orrby-<old schema>-to-<new schema>-<UTC date and time>.db` (from schema 11 to 14: `orrby-11-to-14-...db`).

An account or space deleted before this update, if it was the newest one, can still see its id given once more to the next account or space created: before schema 13 SQLite kept no trace of it. Every id given from schema 13 on is never given again.
