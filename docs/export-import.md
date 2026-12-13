# Export and import your data

Last checked: 2026-12-04 (the parts about calendars and lists of 1.9.0 were written on 2026-12-12 from the source and tried in the tests against the real Calendar and Reminders: export, then import into another account with Merge and with Replace, a calendar made with its colour, the shares kept by Replace, a 51st calendar refused alone, an empty file; not yet on a running server); on a binary built from `main` at 0c7f0cc3 (version 1.3.0-dev, schema 38, local storage, a new database, Alex as administrator, the Notes, Calendar and Reminders components added). Tried by the API with `curl`: the archive with and without a passphrase, a passphrase that is too short, the archive opened with `age` 1.4.0, the three component files (written like Google Calendar, Apple Reminders and Markdown apps write them) merged twice, bad files, an archive imported with no passphrase, a wrong one and a good one, a second import while the first ran, an API token on each route. Looked at in a browser at 1440 x 900: the **My data** section of **My account**. Not tried: **Replace** in a browser and the window that asks for the password (read from the code and its tests), the **Export** buttons of the three screens, the switch in Administration (read from the code), a phone, an archive of a team (no team space was made).

Everything you own can leave Orrby in one archive, and come back into an Orrby server, the same one or another. Three things are in your hands: **Export all my data** (one zip), the **Export** button of Notes, Calendar and Reminders (one file each), and **Import** (the zip or one file).

This is not a backup of the server. It holds one person's data, not the other accounts, the settings, the shares or the team spaces. To protect a whole server, see [Back up and restore](backup-restore.md).

## Export everything you own

1. Open the menu with your name, then **My account**.
2. Under **My data**, **Export all my data**, then the button of the same name.
3. The download starts in a few seconds ("Preparing the archive..." shows meanwhile). The file is `orrby-<your name>-<date>.zip`, for example `orrby-alex-2026-12-04.zip`, with the date in UTC.

![The My data section of My account in English: the Export all my data block with the Protect with a passphrase box, then the Import block with its two ways to choose an archive](images/export-my-data.png)

### What is inside

```
files/             the files and folders of your personal space
notes/             your notes: one .md file per note, a folder per notebook
calendar/          your calendars: one .ics file each
reminders/         your lists of reminders: one .ics file each
orrby-export.json  what the archive holds
README.txt         what each part is
```

Since 1.9.0 you can have several calendars and several lists of reminders, and the archive holds each one you **own** in its own file, named after it: `calendar/Personal.ics`, `calendar/Work.ics`, `reminders/Reminders.ics`. A calendar or a list that was never named (the one every account had before 1.9.0) takes the default name, "Calendar" or "Reminders" (in French, "Calendrier" or "Rappels", when your browser asks for French). The characters a file name cannot hold (`/ \ : * ? " < > |`) become `_`, a name is cut at 100 characters, and two names that differ only by their capital letters are told apart: `Work.ics` and `Work (2).ics`. A calendar or a list **shared with you** is not in your archive: it belongs to the person who shared it. Neither are the shares themselves (who can see what).

`orrby-export.json` is now of **format 2**. Besides the parts, it lists `calendars` and `reminderLists`: for each, its `file`, its `id`, its `name`, its `colour`, whether it is the default one (`legacy`) and how many items it holds (`events` or `reminders`). A calendar that could not be read has `"state": "error"` and a reason instead of a file, and the others are exported anyway.

On the trial server of 1.4.0, with two files, one folder, four notes, three events and two reminders, the archive listed `files/Holidays/packing-list.txt`, `files/budget.csv`, `notes/Recipes/Pancakes.md`, `notes/Garden ideas.md`, `calendar.ics` and `reminders.ics` (the layout of before 1.9.0), and `orrby-export.json` said `"personalSpace": true`, `"files": 2`, `"folders": 1` and, for each component, `"state": "exported"` with its number of items.

A component that is not added on the server has no part in the archive, and `orrby-export.json` says so (`"state": "not_added"`). A component that does not answer is listed with its reason (`"state": "error"`) and the rest is exported anyway.

What the archive does **not** hold:

- the team spaces and the mounted spaces: they belong to the team or to the folder on the server, not to you;
- the older versions of your files (Version history) and what is in your trash: only the files as they are now;
- who each of your calendars and lists is shared with, your share links, your tokens, your passwords, your two-step sign-in, your favorites and the arrangement of your home page;
- the links between a note, an event or a reminder and a file or a folder: they only mean something on this server, and a note never carries the path of a file.

A very large personal space is refused (`zip_too_large`, with the limits in the message): download its folders one by one instead. One export at a time per person.

A component that an administrator closed to you ([Who can use a component](addons.md#who-can-use-a-component)) is still in the archive: its folder (`notes/`) and its folders (`calendar/`, `reminders/`) hold what you wrote before. You can no longer see or use the component, but your data is yours to take out (checked on 2026-12-07 with `GET /api/v1/account/export` on a binary of the source of this change: Notes closed to the person, the archive held `notes/` and the note).

### Protect the archive with a passphrase

Tick **Protect with a passphrase**, type the passphrase twice and choose **Export with the passphrase**. The file is then `orrby-alex-2026-12-04.zip.age`: the same archive, locked.

![The passphrase boxes filled in, the characters hidden: 20 characters of at least 12, and the Export with the passphrase button](images/export-passphrase.png)

- At least 12 characters, counted after the spaces at both ends are cut. No other rule: a short sentence works well. A passphrase made only of spaces, or with control characters, is refused. With fewer than 12, the server answers `passphrase_too_short` and sends nothing.
- Orrby does not keep it. **A passphrase that is lost is an archive that is lost**: nobody, you and the administrator included, can open the file.
- The passphrase is sent in the body of the request, never in the address.

Open it outside Orrby with [age](https://age-encryption.org) (version 1.4.0 tried), which asks for the passphrase:

```
age -d -o orrby-alex-2026-12-04.zip orrby-alex-2026-12-04.zip.age
```

With a wrong phrase `age` answers `age: error: incorrect passphrase` and writes nothing. With the right one it writes the zip, which opens like the one of an archive without a passphrase. The `README.txt` inside repeats this command with the real names. Orrby itself opens the `.zip.age` file when you import it and give the passphrase: nothing else is needed.

## Import an archive

In **My account**, **My data**, **Import**, **An "All my data" archive**:

1. **Choose on this device**: the archive (`.zip`, or `.zip.age` when it is protected) is sent to your personal space like any upload, in the Activity panel. Or **Choose in my personal space** to take one that is already there.
2. If the archive is protected, type its **Passphrase of the archive**. Orrby does not keep it: it lives in memory until the import starts.
3. Choose what to do with what you already have:
   - **Merge**: nothing that exists is doubled. A file or an item you already have, the same, stays as it is. One you changed since the archive is updated.
   - **Replace**: erases what you have first. Your personal files go to the trash, in one batch, where you can still restore them (the archive and its folders stay), and the data of each component is erased. The trash counts in your quota, so replacing frees no room.
4. **Merge and import** or **Replace and import**.

**Replace** asks you to confirm it is you, as the other sensitive actions do ([Confirm it is you](accounts.md#confirm-it-is-you)): a sign-in less than 10 minutes old counts, so right after signing in the window does not appear. Without a recent confirmation the server answers `403 confirm_required` and changes nothing. Merge asks nothing.

The import runs in the background and shows in the **Activity** panel as **Import of my data**, with its progress. You can **Cancel** it: what was already imported stays. One import at a time per person: a second one answers `import_running`.

What a file that is already there becomes depends on your space, as for an upload that replaces a file: if the space keeps the version history, the file gets a new version and the old one stays in the history (`updated`); if not, the old file goes to the trash and a new one takes its place (`replaced`), and the shares and links stay on the old one. Imported files carry the date of the import, not the date they had.

Before it starts, the server checks the archive and answers at once if something is wrong:

| You see | Why |
|---|---|
| This archive is protected: give its passphrase | `passphrase_required` |
| This passphrase does not open the archive | `passphrase_wrong` |
| This file is not an Orrby archive that can be imported | `import_invalid`, with the reason: not a zip, too many files, too big once opened, impossible sizes, no list of contents, a version of Orrby this one does not know |
| The files do not fit in your space | `import_over_quota`, with what is needed, used and left |
| The server's disk does not have the room | `no_room` (507): tell the administrator |
| An import of your data is already running | `import_running` |

The exports switch of the administrator does **not** stop imports.

### The summary

When the import ends, **Summary of the import of <archive>** shows under the buttons: **Files**, **Notes**, **Calendar** and **Reminders**, each with its own words.

![The summary of an import: Files done with 2 already there, then Notes 4, Calendar 3 and Reminders 2 already there; the Activity panel says Done](images/export-import-summary.png)

- **added**, **updated**, **already there** (the same, left as it is), **replaced** and, for **Replace**, how many items went to the trash;
- **Skipped**, with a reason for each: an unsafe name (`..`, an absolute path), a name Orrby refuses, a name taken by a folder or by a file, a file type refused in this space, a folder nested too deep, the same path twice in the archive, a file that is empty, unreadable or too big, a file that is not Markdown. At most 100 are listed, then "... and N more";
- **Imported without a detail Orrby does not keep**: for a calendar or reminders file, what was dropped (see below);
- a component that is not added on this server says **Component not added on this server**; one that is not in the archive says **Not in the archive**; one that failed says why (it went over its limits, its file is unreadable...).

Importing the archive made on the trial server a second time, on the same server, gave **2 already there** for the files, 4 for the notes, 3 for the events and 2 for the reminders: nothing doubled.

**Calendars and lists in an archive.** An archive of format 2 (1.9.0) brings each calendar and each list back as itself:

- **Merge**: each calendar of the archive goes into your own calendar that has the same `id`, else the same name (capital letters ignored), else into a new calendar made for it. Items with the same identifier are updated, nothing is doubled. You can own 50 calendars: the 51st is not made, and the summary lists it under **failed** (`too_many_calendars`) while the others come back.
- **Replace**: the same matching; each calendar found is emptied then filled (its shares stay), a calendar of the archive that you do not have is made, and **your own calendars that the archive does not hold are deleted, with their shares**. Your default calendar is never deleted: it is emptied if the archive does not hold it, because its address is the one your devices sync. The summary says how many were removed. A calendar shared with you is never touched.
- A calendar the archive lists with an error was never exported: it is not made, and **Replace** leaves the one you have with that name alone.
- A file of `calendar/` or `reminders/` that the manifest does not name is left out (`not_in_manifest`).
- The same rules apply to the lists of reminders.

**An archive made by 1.8.0 or before** (format 1, `calendar.ics` and `reminders.ics`) is still read: its calendar goes into your default calendar and its reminders into your default list, as before, and nothing in it is lost. **Replace** empties only that default calendar. An archive of a later format than this server knows is refused (`format`): before 1.9.0 a server would have lost the calendars without saying it; now it says it.

If Orrby stops during an import, the summary says it was interrupted (not cancelled), keeps what was already brought back, and the import does not start again by itself: start it again from My account, and give the passphrase again if there was one. If the archive was moved or erased meanwhile, the Activity panel says so.

## Export or import one component

Notes, Calendar and Reminders each have an **Export** button in their toolbar (an icon on a phone). It downloads at once, without asking anything:

| Component | File | What it is |
|---|---|---|
| Notes | `orrby-notes-<date>.zip` | a `.md` file per note, a folder per notebook; the file starts with the title, tags, pin and dates |
| Calendar | `orrby-calendar-<date>.ics` | your events, with their repeats and the occurrences changed or cancelled |
| Reminders | `orrby-reminders-<date>.ics` | your reminders, with their due date, done or not, and repeat |

The `.ics` files open in Google Calendar, Apple Calendar, Thunderbird and Outlook. An empty export is a valid file with nothing in it.

Since 1.9.0 the **Export** button of a calendar (or of a list of reminders) downloads that calendar alone, and only its owner has it. The old route `GET /addons/calendar/export` (and `/addons/reminders/export`) stays: it gives **all your calendars** in one file. The old import routes put a file into your default calendar (default list), and **Replace** empties only that one. An API token never exports a calendar or a list (`403 token_not_allowed`), as it never exports the archive. When an administrator turns the personal exports off, the export of one calendar or one list is off too (`403 export_disabled`), as the old routes are. A file with no event (or no reminder) is a good import: with **Replace** it empties the calendar (or the list).

The import is in **My account**, **My data**, **A component's file**: choose the **Component**, the **File to import**, then **Merge and import** (or **Replace and import**, which erases your data in that component first and asks you to confirm it is you).

### What Orrby reads

- **Notes**: a zip of `.md` files. The header is optional. The title comes from the header, otherwise from the name of the file; the notebook from the first folder. A zip of plain Markdown files from another app (Obsidian, Joplin...) works. A note with an Orrby identifier is matched by it; one without is "already there" when a note of yours has the same title and the same text. Search finds the imported notes a few moments after the import: their text is indexed after it, in small batches, so that a large import does not hold up the rest of the server.
- **Calendar** and **Reminders**: a `.ics` file, with folded lines, escapes, time zones, whole days, a simple repeat (every day, week, month or year, with an end date), cancelled and changed occurrences, and for reminders a due date and done or not. Each item carries an identifier, so importing the same file again updates and doubles nothing. An item without a time zone, in a file that names none, takes the zone of your browser.

Tried: a notes zip with a plain file, a file with a header and a nested folder (4 added, `photo.png` skipped as `not_markdown`, the nested note imported with `nested_folder` lost), a calendar written like Google Calendar's (3 events added) and a reminders file written like Apple's (2 added), then the same files again (everything "already there"), and the calendar exported by Orrby read back (3 unchanged).

### What is simplified, and what is skipped

Orrby imports the item without what it cannot keep, and the summary lists the item and what was simplified:

| Simplified | Why |
|---|---|
| repeat rule | a rule outside the common set (every hour, `BYHOUR`, an odd `BYSETPOS`) is **kept** as the file wrote it, but only its first date shows in Orrby; the common ones (every few days, weeks, months or years, several weekdays, the n-th or last weekday of the month, a number of times) show in full, see [Repeats](caldav.md#repeats) |
| time zone | a zone Orrby does not know is guessed from the file's zone description, or read in your browser's zone, and the item says so |
| nested folder | a note deeper than the first folder goes in that first folder |

**Alarms, attendees, attachments, priority and subtasks are no longer lost** (before 1.6.0 they were listed here): the Calendar and the Reminders keep the text of each item as the file wrote it, with what they do not show, and the export gives it back as it was. A Google-style event with an alarm and a guest imports with nothing listed, and the export has its `VALARM` and its `ATTENDEE` unchanged (checked on 2026-12-07, on a build at `v1.5.0-55-g95e06b79`). What the file wrote counts in the 32 MiB of text of the account (see the limits below). The import goes through the same path as a device's `PUT` ([Sync your calendar and reminders](caldav.md)).

An item is **skipped**, and listed with its reason, when it is empty, unreadable, too big, outside the years 1900 to 2999 (`out_of_range`), twice in the file (the first is kept; `duplicate`), or, in a notes zip, not a `.md` file.

A file that is neither a zip of notes nor an iCalendar file is refused (`import_invalid`: "the file is not an iCalendar file" or "not a zip of notes") and nothing is written.

### Limits

- The file: 256 MiB for notes, 32 MiB for the calendar and the reminders (`import_too_large`). The text kept for each event and reminder (alarms, guests and the rest) counts in the 32 MiB of text of the account, so a very large file can reach that ceiling sooner than before 1.6.0. A zip is checked before it is read (number of files, sizes once opened, how much it shrinks) against booby-trapped zips: at most 20,100 files.
- Your account keeps its usual ceilings: 20,000 notes and 256 MiB of text, 1,000 notebooks and 10,000 tags; 10,000 events or 10,000 reminders and 32 MiB of text. An import that would go over one answers `import_over_limit`, with what you have, what the file adds and the limit, and **writes nothing**: an import is all or nothing.
- One import at a time per person and per component.
- Nobody can export or import another person's data, administrators included.

## The administrator's switch

Administration, **Users**, **Personal exports**: **Everyone can export their data**, saved with the other settings by **Save**. It is on for a server set up "For me and my family" and off for one set up "For a team" (in a company, nobody should take everything out in one click), until an administrator changes it.

When it is off, the **Export all my data** button gives way to a sentence: "An administrator turned exports off on this server, so you cannot export your data here. The files you can open can still be downloaded one by one." The **Export** buttons of Notes, Calendar and Reminders disappear, and the server answers `403 export_disabled` to the archive and to each component's export. It does not stop anyone from downloading or syncing, one by one, the files they can open. **Imports stay possible.** The window that erases a component says, for an administrator, whether people can still export their data first.

## API tokens

A token never takes data out: every export answers `403 token_not_allowed`, the archive (`GET` and `POST /account/export`) and each component's `GET /addons/<id>/export`. The whole `/account` area is closed to tokens, so `POST /account/import` is too.

A token that can write can still send a file into a component: `POST /addons/notes/import/merge` answered 200 to a read and write token. `import/replace` is refused, since a token cannot confirm it is you. A read only token cannot write at all. Tried with a read and write token on 9 routes: the archive (`GET` and `POST`), the account import and the three component exports answered 403; listing notes and the merge import answered 200; the replace import answered 403.
