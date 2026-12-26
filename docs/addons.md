# Components

Last checked: 2026-11-29, against `main` at 9ce2cfe: the `orrby` command (a binary built with and without `-tags addontest`, and the image built by the `Dockerfile` with its Tools container), and the tests of `internal/addon`, `internal/control` and `internal/addons/ntfsimport`; 2026-12-26 for the pages of Administration > Components (the 1.13.0 branch on `npm run dev:mock`). Each section carries the date it was last checked; a section that still carries an older date was not run again on the later one.

Components (addons in the code) are optional features shipped inside Orrby but asleep until an administrator adds them. A component that is not added uses no table, route, background task, screen or menu. How to write one is in [CONTRIBUTING.md](../CONTRIBUTING.md#addons).

The components of this build, as the page names them and as `orrby list` names them:

| Page name | `orrby list` name | What it does | Who can use it | More |
| --- | --- | --- | --- | --- |
| Notes | `notes` | Markdown notes | yes | [Notes](#notes) |
| Reminders | `reminders` | Things to do, with a date and a repeat | yes | [Reminders](#reminders) |
| Calendar | `calendar` | Your own events | yes | [Calendar](#calendar) |
| Calendar sync (CalDAV) | `caldav` | Calendar and Reminders on your phone and computer | yes | [caldav.md](caldav.md) |
| Devices | `devices` | Send a file from one of your devices to another | yes | [Devices](#devices) |
| Video previews | `videopreviews` | A poster for each video; needs the Tools service | yes | [Video previews](#video-previews) |
| Convert | `convert` | Convert pictures and videos; needs the Tools service | yes | [Convert](#convert-the-tools-containers-limits) |
| Version history | `history` | Earlier versions of files, folders as they were | yes | [Version history](#version-history) |
| Network drive (WebDAV) | `webdav` | Mount Orrby as a drive | yes | [webdav.md](webdav.md) |
| Directory (AD/LDAP) | `ldap` | Sign in with and sync a directory | no | [directory.md](directory.md) |
| Entra ID | `entra` | Sync the people and groups of Microsoft Entra ID | no | [entra.md](entra.md) |
| Single sign-on (SSO) | `sso` | Sign in with OpenID Connect | no | [sso.md](sso.md) |
| Import Windows rights | `ntfsimport` | Copy the permissions of a Windows share | no | [windows-rights.md](windows-rights.md) |

Entra ID asks for Single sign-on (SSO) and cannot be added with Directory (AD/LDAP): one directory at a time. At rest it takes about 3 MiB and one background task (estimated); it is not tried on a real Entra tenant ([entra.md](entra.md)).

"Who can use it" says whether an administrator can limit the component to chosen groups and people: [Who can use a component](#who-can-use-a-component).

## What a component is

Last checked: 2026-12-26, against the Administration > Components pages (`/admin/components` and `/admin/components/<id>`) on the 1.13.0 branch, run on the in-memory API (`npm run dev:mock`), and against `web/messages/en.json`.

A component that is not added, or that an administrator closed to you ([Who can use a component](#who-can-use-a-component)), shows nowhere else in the app: no sidebar entry, no screen (its address `/a/<id>` is the "Page not found" page), no action on files, no result in the search palette. An added one brings its sidebar entry, its screens and its actions; the sidebar entries come from the list of added components that the app reads at sign-in and after each change.

Administrators manage the components in **Administration** > **Components**. It is a catalogue, and each component has its own page.

### The catalogue

The catalogue lists the components under two headings, each with its number: **Added** (running, in error, or waiting for the Tools service) and **Available** (never added, erased, or removed with their data kept). A card gives the name, what the component does, its category, its state and, for an added one, a **Settings** button; an available one has an **Add** button, and its name is a link to its page.

![Administration, tab Components, in English: a search field and the categories All 13, Personal 4, Files and sharing 3, Accounts and sign-in 4 and Tools 2; six added components, each with its state Running and a Settings button; seven available ones with an Add button, the Directory one greyed with "Not together with Entra ID: remove Entra ID first."](images/components-list.png)

_Screenshot of 2026-12-26, 1440 x 1220, in-memory API (`npm run dev:mock`, `/admin/components?mock=ready&addons=all&mockEntra=ready`)._

- **Search.** The field **Search for a component** looks in the name, the description and the keywords of each component (for example "Active Directory" finds Directory (AD/LDAP), and "iPhone" finds Calendar sync). It ignores case and accents. A card found only by a keyword says "Found by the keyword ...". With no match, the page says "No component matches ..." and **Clear the search** empties the field.
- **Categories.** **Personal**, **Files and sharing**, **Accounts and sign-in** and **Tools**, each with the number of components it holds, and **All**. The numbers and the two headings follow the search; a heading with nothing under it is hidden.
- **The filter is in the address.** The search and the category are kept in the address, `/admin/components?q=sync&cat=accounts` (`cat` is `personal`, `files`, `accounts` or `tools`), so a reload or the Back button finds them again.
- **Add.** **Add** on a card only marks the component, "Will be added when you save" (the button becomes **Undo**); the **Unsaved changes** bar counts the marks, and nothing is applied until **Save**. After a save, you stay on the catalogue and the card moves under **Added**.
- **What cannot go together is greyed out**, with the reason on the card: Entra ID and Directory (AD/LDAP) exclude each other, and Entra ID needs Single sign-on (SSO).

Leaving the page with marks that are not saved opens the dialog "Leave without saving?", with **Save and leave**, **Leave without saving** and **Stay**, as on the other settings pages.

### A component's page

Each component has a page, `/admin/components/<id>` (`notes`, `entra`, ... as `orrby list` names them): from **Settings** on the card of an added component, from the name of an available one, or by typing its address. A page for an identifier this version does not have says "Component not found" with a link back to the catalogue.

![The page of Entra ID: the breadcrumb "Components > Entra ID", the name with its state Running, its version, the date it was added and its category, its description and what it costs when idle, the shortcuts Settings, Test, Sync and Remove, then the sections Settings, Test, Synchronization and Remove, each in its own card](images/components-page.png)

_Screenshot of 2026-12-26, 1440 x 2090, in-memory API (`/admin/components/entra?mock=ready&addons=all&mockEntra=ready`)._

From top to bottom:

- **The header.** The name, the state (**Running**, **Available**, an error, or waiting for the Tools service), the version, the date it was added, the category, the description and what it costs while idle (memory and background tasks).
- **The shortcuts** to the sections below. A section can also be reached by its anchor in the address, for example `/admin/components/entra#synchronisation` (the anchors are `#ajouter`, `#reglages`, `#test`, `#synchronisation`, `#acces` and `#retirer`).
- **Add**, for a component that is not added: the **Add** button marks it, then **Save** applies it, as in the catalogue. Once **Add** is marked, a component for people also shows its **Who can use it**, so the list can be chosen before the component opens ([Who can use a component](#who-can-use-a-component)).
- **Settings**, in cards. A component with settings shows its form: Entra ID, Directory (AD/LDAP) and Single sign-on (SSO) have **Settings**, **Test** and, for the two directories, **Synchronization** (see [entra.md](entra.md), [directory.md](directory.md), [sso.md](sso.md)); Version history has its retention and its cap; Import Windows rights has its actions ([windows-rights.md](windows-rights.md)). The others say "This component has no settings."
- **Who can use it**, for the components that people use (see below).
- **Remove**, and, for a component removed with its data kept, **Erase the data...** ([Remove a component](#remove-a-component)).

Each page has its **own Save bar**, which sends only what was changed on that page. The bar says how many changes there are and names the settings: "1 unsaved change: Sync every (minutes)". Under the field, the note "Changed: 60 before. Applied when you save." gives the old value. A secret (the client secret of Entra ID, the password of a directory) is named but its value is never shown, neither in the bar nor under the field: the note only says "Changed. Applied when you save." A change made on one page and a change made on another do not go in the same save: save the one, then the other. Leaving a page with changes opens the dialog "Leave without saving?" too.

What the **Save** of a page sends, in this order, a refusal stopping everything after it:

1. the settings are checked in the page, and a refused field is marked before anything is sent;
2. the list **Who can use it**, if it changed;
3. the addition, the removal or the erase, if one is waiting;
4. the settings.

A refusal comes back on the page that sent it: on the field for a setting, in the section for a list, and in a box at the top of the page ("The change did not complete") for an addition, a removal or an erase.

A component waiting for the Tools service shows the command that starts it, with a "Copy the command" button, on its card and on its page. The page opens at once, with the last state of the Tools service that Orrby knew: until Orrby has had its first answer from the Tools service (a few seconds after it starts), the card says "Checking…" and "Checking the Tools service", and updates by itself; if it stays so, reload the page. Later checks run in the background: meanwhile the card keeps the last answer, and the page announces the Tools service only when that answer changes. When the Tools container answers and no added component needs it any more (Video previews and Convert removed, or never added), the catalogue says so at the top, "The Tools container is no longer needed", with the command that stops and removes only that container and the one that deletes its image, each with a "Copy the command" button (see [Stop the Tools container](installation.md#stop-the-tools-container)). Orrby never starts or stops a container itself. The page says it from the last answer of the Tools service, so it appears within a minute of saving the last removal, can stay up to a minute after the container is stopped (a reload after that asks the Tools service again, and the notice goes once it no longer answers), and never when ffmpeg runs inside Orrby (`ORRBY_FFMPEG`: there is no container to stop). One in error shows the reason the server gave.


## Add a component

Last checked: 2026-11-29, against the API (`GET /api/v1/admin/addons`, `POST /api/v1/admin/addons/apply`) and the `orrby` command on a binary and in the image (the words of the states below are those `orrby list` printed); 2026-12-26 for the pages of Administration > Components (the 1.13.0 branch on `npm run dev:mock`).

Administration > Components lists every component of this build, with its state (the catalogue puts them under **Added** and **Available**, see [What a component is](#what-a-component-is); a component's page shows what it costs while idle, memory and background tasks):

| State | Meaning |
| --- | --- |
| (none) | Never added, or erased with its data. |
| `added` | Added and running, or being started or stopped by a change that runs right now. |
| `waiting_tools` | Added, but it needs the Tools container, which does not answer: `docker compose --profile outils up -d`. Once the container answers, the state turns to `added` by itself (seen in the image, about 15 seconds after the container started). |
| `error` | Added, but it failed; the reason is shown (see [A component in error](#a-component-in-error)). |
| `removed` | Removed with its data kept: adding it again brings the data back. |

To add a component, press **Add** on its card in the catalogue, or on its page, then **Save**. "Add" and "Remove" only mark changes; "Save" sends them in one request, applied in the order of the page, without restart. The catalogue saves the additions; the page of a component saves what concerns that component only. Before a change that adds or erases, the database is copied to `<data>/backups/orrby-before-addons-<date>.db` (the older ones beyond the 5 latest are deleted once the change ran to its end; a change that fails or is stopped keeps the copy it took); without that copy nothing changes. `orrby list` writes the states in words: `not added`, `added`, `added, waiting for the Tools container`, `in error: <reason>` and `removed, data kept`. A component that fails to start is shown in error and the other changes go on. Adding a component that is added, or removing one that is not, changes nothing. A change goes no further, and applies nothing more, when the administrator who asked is demoted, disabled or signed out while it runs (what was already done stays done).

A change that fails half way keeps what its first changes did and runs none of the next ones. "Save" then answers 500 with what happened, for example: `The change stopped at "erase sample", which failed (see the server log). Done before it: notes running. Not run: add tasks. The database was copied first to <data>/backups/orrby-before-addons-20261117T091500Z.db.` The log line `addon change failed` gives the same (`failed`, `done`, `not_run`, `backup`) with the cause. When the copy itself fails (no space left, the backups directory cannot be written), the answer names "copy the database first" and nothing changed.

![The catalogue after a Save that failed: a red box "The change did not complete" with the sentence "The save stopped on the way. Server detail:", the text of the server, and the pending Video previews still marked "Will be added when you save", with the Unsaved changes bar and its Cancel and Save buttons at the bottom](images/components-save-error.png)

_Screenshot of 2026-12-26, 1440 x 900, in-memory API (`/admin/components?mock=ready&addons=fail`, then Add Video previews and Save). The server's own text is in English whatever the language of the interface; the sentence before it is translated._

Only one change of the components runs at a time: a second "Save" while one runs (from another admin, or from the `orrby` command) is refused (409 `addon_busy`, "Another change of the components is running. Try again when it is done."; the page says "Another change is running"), and nothing of it is applied; save again once the first is done. The answer of a "Save" is the list as that change left it.

Each change is written to the log with who asked and what, then what it did:

```
{"level":"INFO","msg":"addon change requested","by":"user admin (1)","changes":"add notes"}
{"level":"INFO","msg":"addon change applied","by":"user admin (1)","changes":"add notes","results":"notes running","backup":"/data/backups/orrby-before-addons-20261129T003218Z.db"}
```

The log is one JSON object per line, with a `time` field first; `by` reads `local socket uid=1000` for the `orrby` command.

## A component in error

Last checked: 2026-11-29, against `main` (9ce2cfe): `internal/addonhost/registry.go` and `apply.go`, `internal/scheduler/scheduler.go`, and the tests `TestTooManyPanics`, `TestTooManyPanicsDrainsTheRequests`, `TestApplyAddStartsAnAddonInErrorAgain`, `TestApplyAddsBackADependentPutInError`, `TestLastErrorStaysValidUTF8WhenCut`, `TestAManifestThatPanicsIsLoggedAtBoot` (`go test -short -tags addontest ./internal/addonhost`, all pass).

A component that fails (migrations, `Start`, settings, routes), panics, overruns the start time (30 seconds) or whose tasks panic three times within 10 minutes is put "in error": its routes answer 503 `addon_in_error`, the requests they were serving finish (up to 10 seconds), its tasks stop (with `Stop`, at most 15 seconds), `Stop` is called (never while its `Start` still runs), and `addons.last_error` says why (at most 1000 bytes, cut on a character boundary). Orrby keeps serving, and so do the other components. The components that require it (`Requires`) are put in error with it, the last started first, with the reason `requires: <id> is in error` (or `requires: <id> was removed` when it is removed), and their requests in flight finish the same way.

Adding a component in error again starts it again, without restart: its migrations (those a failed start applied stay, the next ones run), then `Start`. Nothing is rolled back when a start fails, and each boot tries again. A component put in error because one it requires was removed is not started again when that one is added back: add both, in any order, since a change adds the required components first.

One case cannot be put in error: a compiled component whose `Manifest` panics. Its id is unknown, so Orrby cannot tell which `addons` row is its own: it stays "not in this build" (404 `addon_not_found`), and the log at boot says that an added component missing from the build may be the one whose manifest panics.

## Remove a component

Last checked: 2026-12-26, against the dialog and the page on the 1.13.0 branch (`npm run dev:mock`), `web/messages/en.json`, and the API (`GET /api/v1/admin/addons/{id}/impact`, `POST /api/v1/admin/addons/apply`) in `internal/api/addons_admin.go`.

**Remove** is in the last section of the component's page: **Remove Notes...** opens a dialog that asks what to do with the component's data. The removal is only marked: **Save** applies it, and you stay on the page, which then reads **Available**. If other added components need this one, the section lists them first ("Removing it puts these components in error, as they need it:").

- **Keep the data** (the default): the component stops (its routes answer 404 at once, the requests in progress finish, up to 10 seconds), and its tables, its links to files and folders and its settings stay. Adding it again brings them back as they were.
- **Erase the data**: the same, then its tables, its links, its stored secrets and its settings are deleted, once the database is copied. To erase, type the component's identifier in the field "Type the identifier of the component to confirm" (`notes`: lower case, no space; it is not the displayed name); anything else refuses the whole "Save" with "Type the component's name to erase its data. Nothing was changed." (422 `addon_confirm_mismatch`).

Before you choose, the dialog shows what an erase would delete: the component's own counts ("214 notes"), the links to files and folders, and the stored secrets, counted at that moment. It also warns when other added components require this one (removing it puts them in error) and when it runs background tasks (they stop). A component whose own count fails, or does not answer within 5 seconds, is shown with a warning instead of its counts (the links and secrets are still counted); erasing it still works.

![On the page of Notes, the dialog "Remove Notes?" with Erase the data chosen: the counts "6 notes" and "4 links to files and folders" under "What erasing deletes", the field where "notes" is typed, and the red button "Remove and erase the data"](images/components-remove.png)

_Screenshot of 2026-12-26, 1440 x 900, in-memory API (`/admin/components/notes?mock=ready&addons=all&mockEntra=ready`, Remove Notes..., Erase the data, "notes" typed)._

The choice to erase stays unavailable until these counts are shown: when the request for them fails, the dialog says so and offers "Retry", and keeping the data stays possible. A count the server could not make (the warning above) is a successful answer: erasing is then possible.

An erase can be undone only from the copy taken before it: stop Orrby and restore that file as described in the README, "Back up and restore".

An erase also asks you to [confirm it is you](accounts.md#confirm-it-is-you) when your last sign-in or confirmation is more than 10 minutes old: on "Save", the window **Confirm it is you** opens (your password, and the code when two-step sign-in is on; the provider for an account that signs in with single sign-on), then the save goes on by itself. **Cancel** sends nothing: the page reads "Confirmation cancelled: nothing was changed." and the erase stays chosen. The whole save waits for it, the adds and removals saved with the erase included; the server refuses it with `403` `confirm_required` before it copies the database. Removing with the data kept never asks. `orrby uninstall --erase`, run on the server itself, does not ask.

### Erase the data of a removed component

Last checked: 2026-11-18 for the behaviour, on a binary built from `feat/v02-erase-removed` with `-tags addontest`, in a new data directory (the words of the page, 2026-12-26, on the 1.13.0 branch): `sample` and Notes added, given data, removed with their data kept, then erased (`sample` through `POST /api/v1/admin/addons/apply`, the request of the page; Notes with `orrby uninstall notes --erase --confirm notes`); `sqlite_master`, `node_links`, `secrets`, `addons` and `backups/` read before and after.

The page of a component removed with its data kept shows "Erase the data..." next to "Add" (the catalogue card only has "Add"). It opens the same dialog, erase only: the counts first (erasing stays unavailable until they are shown, with "Retry" when they fail), then the component's identifier typed exactly. The page then reads "Its data is erased when you save", and "Undo" drops the choice. On "Save", as for an added component: the database is copied first, then its tables (FTS tables of Notes and their shadow tables included), its links to files and folders, its stored secrets and its settings are deleted in one transaction. The component is then listed as never added.

When there is nothing left to erase (another administrator, or `orrby uninstall --erase`, erased it in the meantime), the save is refused, nothing is changed, and the page reads the list again: "<Name> has no data left to erase: it was erased already, ..." (409 `addon_no_data`).

An erase is sent with the state the page had when it was chosen (`"from": "removed"`, or `"added"` from the removal dialog). When the component was added again in the meantime (another administrator, `orrby install`), erasing would also delete what was created since: the whole save is refused before the copy, nothing is changed (409 `addon_changed`, log line `addon change refused`), and the page reads the list again, drops that erase and names the component: "Notes was added again since you chose to erase its data". The erase also carries the `addedAt` the page had read (none when the component had no row, only some data left): a component that was added again, given data and removed again in the meantime is in the same state, but adding it back moved its `addedAt` forward (a second at least), so the save is refused the same way and nothing added meanwhile is erased. The command does the same with the state and the `addedAt` read when it counted the data; a change saved while Orrby is stopped keeps those of the database, and the start refuses it (log line `pending addon change not applied`) when they differ. An erase saved while an install of the same component also waits for the start is refused at once, nothing saved (`<name> waits to be added at the next start`): that start sets its `addedAt`, unknown before.

## Who can use a component

Last checked: 2026-12-07 (the words of the page: 2026-12-26, on the 1.13.0 branch), on a binary built from the source of this change (`v1.6.0-30-g3098fb61`, schema 40, local storage, a new database, `TZ=Europe/Paris`), with Alex (group Accounting), Sam (group Sales) and an administrator in no group, and the components Notes, Calendar, Reminders and Calendar sync (CalDAV) added. Two trials, with `curl` and, for CalDAV, vdirsyncer 0.21.0. The first one covered the behaviour: every path of a closed component compared with the same path of a component that was never added (status, headers except `Date`, body), the errors, the journal, the archive and its import, a list kept through a removal and dropped by an erase, an account and a group deleted while they were the last entry of a list, vdirsyncer, and 1,000 requests with and without a list. The second one ran again every command of [With the API](#with-the-api). Not tried: Apple (iPhone, iPad, Mac), DAVx⁵ and Thunderbird; a network drive (WebDAV) mounted by a client while its component is closed; a restore of a backup (covered by the tests only); the screens of this section in a browser (their words are those of `web/messages/en.json`); Video previews, Convert and Version history closed to someone, a closed component in error or waiting for the Tools service, and the closing of a Devices socket (read from the code and its tests: Tools did not run in the trial).

Every component that people use has a list of who can use it. The components that serve the server (Directory, Entra ID, Single sign-on and Import Windows rights) have none: they are for administrators, and closing sign-in to someone would cut them off.

| Component | Who can use it |
| --- | --- |
| Notes, Calendar, Reminders, Calendar sync (CalDAV), Video previews, Convert, Devices, Version history, Network drive (WebDAV) | the list on its page |
| Directory (AD/LDAP), Entra ID, Single sign-on (SSO), Import Windows rights | no list |

### Choose who

In Administration > Components, the page of a component for people has a section **Who can use it**, with two choices:

- **Everyone**: every account, the default. After an update to this version every component is on it, and nothing changes for anyone.
- **Chosen groups and people**: **Add a group or a person** searches the groups and the accounts by name; each one chosen is a button with its cross (**Remove** and its name). A list holds 200 groups and people at most (**200 groups and people at most. Use a group.**); a group counts as one, whatever its members. Local groups, groups of the directory and groups filled by single sign-on all count the same.

The block says how many people the list reaches: **3 people can use it**. It counts the accounts that are not disabled, once each, whether they are listed or members of a listed group. An empty list says **Nobody can use it. Add a group or a person, or choose Everyone.**, and that is allowed.

A group that came from the directory and that the directory no longer has is marked **Absent from the directory**, and stays in the list.

When you leave yourself out, the block warns: **You are not in this list: once saved, you will no longer see this component. You can still change the list here.** Administrators follow the list like everyone else, so an administrator who is not on it does not see the component in their menu, nor can they use it. Changing the list stays open to them, in Administration, whatever the list says.

The choice is part of the changes of the page: nothing is sent before **Save** (the bar names it, "Who can use it"), and leaving with a list changed opens the dialog of three buttons, like the rest of the page. On **Save**, the lists go first and the additions and removals after, so a component added with a list is never open to everyone, even for a moment; the list is chosen on the page of a component that is about to be added (press **Add**, choose the list, then **Save**); an **Add** made in the catalogue alone opens the component to everyone until its list is saved. If a list is refused (a person or a group that no longer exists, or more than 200), nothing else is applied, the section says why and you save again. A list takes effect at the next request of each person, a session, a token or a device alike; a request already begun (a long `REPORT`, a `PUT` of a big file) finishes.

**Users** shows the result for one person, in their page, **Components**: **Can use: ...** and **No access: ...**, with **Change in Components** to go and edit.

### What a person left out sees

For the person, a component closed to them is a component that was never added. Every path answers what it would answer if the component were not there, the same status, the same code and the same body:

- **The menu and the address.** No entry in the sidebar. `/a/notes` shows "Page not found". A page of the component that is open when you save is gone at its next call to the server (the badge of Reminders asks every 60 seconds), and the menu loses the entry at the same time.
- **Search and links.** The Ctrl+K palette does not search the component and does not list it as unavailable. A file's panel has no group for it, and a file or a folder shows no link that this component made (the badge of a linked file, in the explorer, ignores its links too).
- **The API.** Everything under `/api/v1/addons/<id>/` answers `404` `addon_not_found` ("No such component."), by session, by API token and by Basic (CalDAV and the drive), and before any other answer: even a component in error, or waiting for the Tools service, gives this `404`, never `503 addon_in_error`. `GET /api/v1/auth/me` does not list it. The component's own export, `/api/v1/addons/<id>/export`, answers the same `404`.
- **Tasks.** A conversion already running when the list changes finishes, and its result is an ordinary file of the folder. A task that is only waiting, retried with **Retry** or started again after a restart is refused at its start: the Activity panel says "The component that runs this task is no longer available. Retry once it is added again."
- **Devices.** The browser that is connected to Devices is disconnected at the next check, which runs every 10 seconds (read from the code, not run). A person who can no longer use Devices counts as signed out for that check. If the database cannot be read, a Devices socket that is already open stays open until the database is back, as a session does: this is on purpose, because closing the sockets after a few errors would also close the legitimate ones when the database is only busy.
- **CalDAV.** See [When a component is closed to you](caldav.md#when-a-component-is-closed-to-you). `/.well-known/caldav` still answers `301` as soon as Calendar sync is added: the request has no account yet, and what follows answers `404`.

A person who may use the component sees nothing of this, and nothing in their answers changes.

The three components that do not keep their data by person are as follows. Take a shared folder, with Alex allowed and Sam left out:

- **Video previews.** The poster of a video belongs to the file: Sam sees the same poster as Alex in the grid and in the viewer, as he sees the thumbnail of a photo. Sam does not see the duration nor the state of the preview. The rest of this choice is not written here yet.
- **Convert.** Sam has no **Convert** in a file's menu, and the route answers `404`. The files Alex converted are files of the folder and stay. Alex converts as before.
- **Version history.** Orrby keeps the versions of every file, including the ones Sam changes. Sam sees neither **Versions** nor **Activity** and restores nothing. Alex sees and restores all of them, those that came from a change of Sam too.

### What is kept

Closing a component erases nothing: its tables, its links to files, the files a device was sending, its search index and its settings stay, and the work in the background that looks after them goes on (the index of Notes, the 24-hour deletion of what Devices holds, the posters of the videos). Opening it again gives everything back, ETags included: a phone that syncs again reloads nothing.

The person can still take their data out. **My account** > **My data** > the whole archive includes the part of a closed component ([Export and import your data](accounts.md#export-and-import-your-data)). A new import of that archive does not fill it: the part of the closed component is answered `not_added`, like a component that is not there, and the other parts go on. This is the case of a closed component in error or waiting for the Tools service too.

**Remove** keeps the list with the data: adding the component again finds the list, and the component does not open to everyone. **Erase the data** erases the list as well: the component comes back as a component that was never added, on **Everyone**.

A list never opens by accident. When an account or a group that was the last entry of a list is deleted, the list is not turned into **Everyone**: it becomes **Nobody can use it** (the page says it). A list can exist for a component that is not added yet: it applies as soon as the component is added. A group or an account deleted does not write a line `addon.access` in the journal: its own line (`user.delete`, `group.delete`) does.

### What the journal says

**Administration** > **Journal** writes one line for each change of a list, action `addon.access`, with the person who saved it and before and after: "{admin} opened the component {name} to everyone", "limited the component {name} to chosen groups and people", "opened the component {name} to the group {group}" and "closed the component {name} to the group {group}", and the same for a person. A save that changes nothing writes nothing. When it changes several things, the lines come in this order: the mode, then the groups, then the people.

### What it costs

Orrby keeps nothing in memory for this: it reads the list at every request of a component, which is why a change counts at the next request. Measured on 2026-12-07 (1,000 requests in a row on one connection, a machine at a load of 2 to 3 on 4 cores): `GET /api/v1/addons/notes/notes` answered in 0.38 ms (median) and 0.51 ms (95th percentile) with **Everyone**, and 0.48 ms and 0.64 ms with a list of 200 entries (150 accounts and 50 groups) in which the account is only a member of a listed group, the dearest case; a `PROPFIND` on a CalDAV calendar went from 0.52 ms to 0.86 ms for both its components (two lists read). That is about 0.1 ms and 0.34 ms more. The gate itself, measured on its own, takes 20 µs with **Everyone** and 239 µs with a list of 200 entries and an account in 50 groups.

### What a person left out can guess

A person left out gets the same answer as for a component that was never added: the same bytes, headers included (only `Date` differs), on every path of the trial, each compared with `diff`, by session, by token and by Basic. The time of the answer is not hidden: a component that is added but closed may answer a little later than one that was never added, since Orrby reads the list. A person who measures it can guess that the component **is added**; they cannot learn anything of what it holds, who may use it, nor whether they ever could.

### With the API

Administration > Components uses these routes; they are for administrators, by session only (an API token gets `403` `token_not_allowed`). Last checked: 2026-12-07, each command below run on the binary above (Orrby at `http://127.0.0.1:18773`, `<cookie>` the session of an administrator, `Origin` as a browser sends it).

Read the list, then see how many people a draft would reach without saving it (`group=1` is the id of the group; `user=` is the id of an account; repeat them):

```sh
curl -b <cookie> -H 'Origin: http://127.0.0.1:18773' \
  http://127.0.0.1:18773/api/v1/admin/addons/notes/access
curl -b <cookie> -H 'Origin: http://127.0.0.1:18773' \
  'http://127.0.0.1:18773/api/v1/admin/addons/notes/access/preview?everyone=false&group=1'
```

```
{"id":"notes","access":{"everyone":true,"users":[],"groups":[],"people":3}}
{"people":1,"includesYou":false}
```

Save a list. The body gives the ids; the answer gives the names. Two entries that are the same are kept once:

```sh
curl -b <cookie> -X PUT -H 'Origin: http://127.0.0.1:18773' -H 'Content-Type: application/json' \
  -d '{"everyone":false,"users":[],"groups":[1]}' \
  http://127.0.0.1:18773/api/v1/admin/addons/notes/access
```

```
{"id":"notes","access":{"everyone":false,"users":[],"groups":[{"id":1,"name":"Accounting","source":"local"}],"people":1}}
```

See what one account can use, among the components that are added:

```sh
curl -b <cookie> -H 'Origin: http://127.0.0.1:18773' \
  http://127.0.0.1:18773/api/v1/admin/users/3/addons
```

```
{"addons":[{"id":"caldav","allowed":true},{"id":"calendar","allowed":true},{"id":"notes","allowed":false},{"id":"reminders","allowed":true}]}
```

`GET /api/v1/admin/addons` gives each component two more fields: `audience` (`"people"` or `"server"`) and `access` (the list, `null` for a component of the server). What Sam gets from Notes once it is closed to him, by cookie or by token (`Bearer`):

```
$ curl -i -b <sam's cookie> http://127.0.0.1:18773/api/v1/addons/notes/notes
HTTP/1.1 404 Not Found
Cache-Control: no-store
Content-Type: application/json
...
Content-Length: 68

{"error":{"code":"addon_not_found","message":"No such component."}}
```

Refusals, with their status and code:

| What was sent | Answer |
| --- | --- |
| an identifier that is not a component of this build | `404` `addon_not_found`, "No such component." |
| a component of the server (`ldap`, `entra`, `sso`, `ntfsimport`) | `400` `addon_for_server`, "This component serves the server: it has no list of who can use it." |
| an unknown field, a JSON that does not read, a preview parameter that is not a number | `400` `bad_request` |
| `everyone: true` with entries | `422` `validation`, `{"everyone":"with_entries"}` |
| more than 200 entries (`users` and `groups` together), in a `PUT` or in a preview, refused before anything is read | `422` `validation`, `{"entries":"too_many"}` |
| an account that does not exist, or the id 0 | `422` `validation`, `{"users":"unknown"}` |
| a group that does not exist | `422` `validation`, `{"groups":"unknown"}` |
| an account that does not exist (`/admin/users/<id>/addons`) | `404` `not_found`, "No such user." |
| an API token | `403` `token_not_allowed`, "An API token cannot be used here." |
| an account that is not an administrator | `403` `forbidden`, "Only administrators can do this." |

A disabled account can stay in a list (the page marks it **disabled**): it is not counted in the number of people. A list can hold an account that was deleted since: it is dropped from the list at the deletion.

## Commands

Last checked: 2026-11-29, on `main` 9ce2cfe: a binary built with `go build` and another with `-tags addontest` (the test component `sample`), run as the user that runs Orrby, and the image built by the `Dockerfile` (official components only) run with a copy of `deploy/docker-compose.yml` (container `orrby-d331c` and port 18364 in place of `orrby` and 8080), running and stopped, with the Tools container started by `docker compose --profile outils up -d`. The commands as `nobody`, `daemon` and root, and under systemd, were not run again; the outputs below are those of the image.

The same changes as Administration > Components, from the server, without a browser. With Orrby running, they are run by it: the same checks, the same copy of the database before an add or an erase, the same log lines (with `"by":"local socket uid=<uid>"`), and the same refusal while another change runs. With Orrby stopped, `install` and `uninstall` save the change and the next start applies it the same way (see [Orrby stopped](#orrby-stopped)).

| Command | What it does |
| --- | --- |
| `orrby list` | Every component of this build, its version and its state (the states of [Add a component](#add-a-component)). |
| `orrby install <name>` | Adds it, as "Add" then "Save". |
| `orrby uninstall <name>` | Removes it and keeps its data ("Keep data"): `orrby install <name>` brings it back. |
| `orrby uninstall <name> --erase` | Removes it and erases its data ("Erase data"). It first prints what the erase deletes (the counts of the dialog), then asks to type the component's name, as the dialog does. Without a terminal (a script, `docker exec` without `-it`), give the name with `--confirm <name>`; without it nothing is sent. A name typed wrong refuses the erase and changes nothing. It also erases the data of a component removed with its data kept (checked 2026-11-18). With Orrby running, an erase of a component that has none (never added, or erased already) is refused right after the counts, before the name is asked: "`<name>` has no data to erase", exit code 1, nothing changed. With Orrby stopped, nothing can count it: the erase is saved without that check, and the start refuses it then, which only its log says (`pending addon change not applied`, `nothing to erase`). |
| `orrby install <name> --config <file>` | For components with settings (`--config -` reads them from stdin). The command cannot give settings yet: for Version history, Directory (AD/LDAP) and Single sign-on (SSO) it answers "The settings of <name> cannot be given by the command yet. Nothing was changed." (exit 1), so set them on the component's card; for the others it answers "<name> has no settings: run the command without --config." (exit 1). A settings file that does not exist is exit 2. `orrby --help` lists every command. |

With Docker (the Compose file names the container `orrby`):

```bash
docker exec orrby orrby list
docker exec orrby orrby install notes
docker exec orrby orrby uninstall notes
docker exec -it orrby orrby uninstall notes --erase             # asks to type "notes"
docker exec orrby orrby uninstall notes --erase --confirm notes  # from a script
```

With the container stopped, the same commands through a one-off container on the same volume (the image runs as the `orrby` user):

```bash
docker compose run --rm orrby list
docker compose run --rm orrby install notes
docker compose run --rm orrby uninstall notes --erase --confirm notes
docker compose up -d                                             # applies them
```

With systemd ([installation](installation.md)), as the `orrby` user and with the unit's data directory, running or stopped:

```bash
sudo -u orrby ORRBY_DATA_DIR=/var/lib/orrby orrby list
sudo -u orrby ORRBY_DATA_DIR=/var/lib/orrby orrby install notes
```

What it prints (in the image, official components, Orrby running):

```
$ docker exec orrby orrby list
COMPONENT      VERSION  STATE
caldav         0.1.0    not added
calendar       0.1.0    not added
convert        0.1.0    not added
devices        0.1.0    not added
history        0.1.0    not added
ldap           0.1.0    not added
notes          0.1.0    not added
ntfsimport     0.1.0    not added
reminders      0.1.0    not added
sso            0.1.0    not added
videopreviews  0.1.0    not added
webdav         0.1.0    not added
$ docker exec orrby orrby install notes
notes added.
$ docker exec orrby orrby uninstall notes
notes removed; its data is kept: orrby install notes brings it back.
$ docker exec orrby orrby uninstall notes --erase
To erase without a terminal, add --confirm notes (the component's name). Nothing was changed.
$ docker exec orrby orrby uninstall notes --erase --confirm notes
Erasing notes deletes:
  notes: 0
  notebooks: 0
  tags: 0
notes removed and its data erased. The database was copied first into <data>/backups/ (the server log names the file).
$ docker exec orrby orrby install videopreviews
videopreviews added; it waits for the Tools container: docker compose --profile outils up -d
```

`--erase` without a terminal exits with 2. A second `--erase --confirm notes` prints "notes has no data to erase: it was never added, or its data is erased already. Nothing was changed." and exits with 1.

The counts are those of the page's dialog: the component's own (named by their key, `items` here), `links to files and folders` and `stored secrets`, then what else the removal does (`Its background tasks will stop.`, `Components that require it will be put in error.`).

Exit codes: 0 done, or saved for the next start; 1 refused or failed (the message says what changed); 2 wrong usage, nothing sent; 3 Orrby is starting and applies the changes saved while it was stopped (the command waited 2 minutes): run it again.

### Orrby stopped

When nothing answers on `<data>/run/orrby.sock`, `orrby install` and `orrby uninstall` add the change to `<data>/addons-pending.json` and the next start applies it; `orrby list` reads the database without writing it (no lock, no migration) and adds the changes saved. Outputs in the official image, the container stopped (`docker run --rm -v <volume>:/data <image>` is what `docker compose run --rm orrby` runs):

```
$ docker compose run --rm orrby install notes
Orrby is not running: the change is saved and will be applied at the next start.
$ docker compose run --rm orrby list
Orrby is not running: the states below are those its database kept.
COMPONENT      VERSION  STATE
(the table, as above)
Saved for the next start:
  orrby install notes (uid 1000, 2026-11-29T00:32:26Z)
$ docker compose run --rm orrby uninstall notes --erase --confirm notes
notes waits to be added at the next start: its erase cannot be saved for that same start. Start Orrby, then run the command again. Nothing was saved.
```

At the next start, once the added components run and before the command's socket listens, Orrby applies the changes one by one, in the order they were saved, as the page does: the same copy of the database, the same refusal of an erase whose typed name is not the component's, and the same log lines by `pending file uid=<uid>`, then `pending addon change applied` (or `not applied`, with why) for each. A refused change does not stop the next ones. Before the first change, the file is renamed `addons-pending.json.applying`, and it is removed once all of them ran, so a change runs at most once. If Orrby stops in the middle, the next start renames that file `addons-pending.json.interrupted-<time>` and logs it without applying any of it again (some changes may have run: check the components page); the changes saved since then run as usual. If the file cannot be moved, nothing is applied and it waits for the next start. A start that applies one change logs:

```
{"level":"INFO","msg":"pending addon changes found","path":"/data/addons-pending.json","count":1}
{"level":"INFO","msg":"addon change requested","by":"pending file uid=1000","changes":"add sample"}
{"level":"INFO","msg":"addon change applied","by":"pending file uid=1000","changes":"add sample","results":"sample running","backup":"/data/backups/orrby-before-addons-20261117T092428Z.db"}
{"level":"INFO","msg":"pending addon change applied","by":"pending file uid=1000","change":"install sample","saved_at":"2026-11-17T09:24:27Z"}
```

Before saving, the command refuses (exit 1, nothing saved) a name that is not a component of this build, `--config` (settings go to a running Orrby only), and an erase whose typed name is wrong; the start checks again. The file is written whole under a temporary name, then renamed, mode 0600. Only Orrby's uid (the owner of the data directory) or root may save a change; root gives the file to that owner. At the start, a file that does not belong to Orrby's uid, whose mode is wider than 0600, that is a link or not a regular file, or that cannot be read is renamed aside, nothing of it is applied, and Orrby starts anyway:

```
{"level":"ERROR","msg":"pending addon changes refused: nothing of them applied, the file set aside","path":"/data/addons-pending.json","kept_as":"/data/addons-pending.json.refused-20261117T092431Z","reason":"mode 0644, wider than 0600"}
```

A command and a starting Orrby never cross: both lock the data directory (`flock`), and the start holds the lock from before it reads the file until the socket listens, so a command run during the start waits, then talks to the socket. Once started, Orrby keeps the lock shared until it stops, with or without its socket: when the socket could not be created (the log says `control socket not started`, for example on a filesystem without Unix sockets), a command saves nothing and says `Orrby is running, but its control socket <data>/run/orrby.sock does not answer`, exit code 1, and `orrby list` does not read the database. A change saved then would only run at the next restart, maybe weeks later, and an erase would delete what was added meanwhile.

The command reads `addons-pending.json` as the start does: a symbolic link, a file of another uid, wider than 0600 or over 64 KiB is refused (`cannot be read`), never copied into the new file.

**Who may run it.** The command talks to Orrby through a Unix socket, `<data>/run/orrby.sock`; nothing listens on the network. The `run` directory is 0700 and the socket 0600 from the moment it exists. Orrby also asks the kernel which uid is calling (`SO_PEERCRED`) and answers only its own uid and root: another uid gets `Orrby refuses commands from uid <uid>` even if the permissions were widened by hand, and uid 65534 (`nobody`, the uid of a process whose user namespace does not map into Orrby's, as with rootless Docker) is always refused. Any process of the server running with Orrby's uid can use the socket: the same trust as `orrby.db`, which such a process can open anyway. Only one command runs at a time; a second one gets `Another orrby command is running`.

**Language.** The messages are in the instance's language: French when Orrby's `LC_ALL`, `LC_MESSAGES` or `LANG` (the first one set) starts with `fr`, English otherwise. The Compose file sets none, so English; add `LANG: fr_FR.UTF-8` to the `environment` of your `docker-compose.override.yml` for French. `docker exec` runs the command with the container's environment, so both agree. Before Orrby answers (a wrong option, Orrby stopped), the command uses its own environment.

**A long data directory.** A Unix socket path is at most 107 bytes. With an `ORRBY_DATA_DIR` longer than 92 bytes (107 less `/run/orrby.sock`), Orrby starts without the command and logs one line at boot: `control socket not started: the data folder path is too long for a Unix socket, so the orrby command cannot reach this Orrby. Use a shorter ORRBY_DATA_DIR, or a short symbolic link to the data folder (ln -s <data folder> /srv/orrby, then ORRBY_DATA_DIR=/srv/orrby)`, with the `path`, its length in `bytes` and the `limit`. The command says the same, with the length (for 202 bytes: "The socket path ... is 202 bytes, over the 107 a Unix socket allows, so the orrby command cannot reach Orrby. Use a shorter ORRBY_DATA_DIR, or a short symbolic link to the data folder ... for both Orrby and this command."), and exits with code 1. A short symbolic link works: with `ORRBY_DATA_DIR` set to a link of a few bytes that points to the long folder, for Orrby and for the command, the socket is created in the long folder and `orrby list` answers (tried on 2026-12-03 on a binary, and by a test of `internal/control`).

## Links between components and files

Last checked: 2026-11-29, against `main` (9ce2cfe): `internal/access/links.go`, `internal/api/links.go` (limits at lines 34, 47 and 52), `internal/addonhost/links.go`, the tests `TestLinkVisibility`, `TestLinksFollowTheNode`, `TestLinksAfterTheTrashPurge`, `TestNodeLinksLeakNothing`, `TestNodeLinksAddons`, `TestLinkedByMe`, `TestLinksOfADeletedAccount`, `TestLinksHideDotNamesOfAMount` and `TestSightOfLink` (`go test -short`, all pass). Nothing in this section changed with #352, #359 or #363.

A component's object (a note, a reminder or an event) can be linked to a file or a folder. The link writes no path into the object and does not show in the folder: it points at the file itself.

- **Renamed or moved:** the link follows the file.
- **In the trash:** the link stays, and the file is shown "In the trash". Restored, it is linked again as before.
- **Deleted for good** (by hand, by the trash emptied after 30 days, with its folder, its mounted space or its owner's account): the object stays, and the link is kept as a witness "A linked item was deleted", without the file's name.
- **How many:** an object takes at most 1000 links to files and folders that still exist (`Links.Link` answers `addon.ErrTooManyLinks` past that). Linking it again to a file it is linked to does nothing; links left by deleted files do not count.
- **Component removed:** keeping its data keeps its links; adding it again finds them. "Erase the data" deletes its links with its tables.
- **Account deleted:** the links it made are deleted with it, in the same transaction (the objects they name, such as its notes, go with the account); the links others made to its files stay. An object id must never be given out again once its object is gone (draw it at random): a link names its object by that id alone, so a reused id would inherit old links.

- **Removing a link:** `Links.Unlink(ctx, objectID, linkID)` removes the link only when it belongs to the calling component and to that object; any other id is left alone (the call does nothing and answers no error, so it tells nothing about the links of others). A link id that comes from a client must never be trusted to name an object of the caller: the component passes the object it has itself checked. `Links.UnlinkObject` removes every link of an object, witnesses included, when the component deletes it; `Links.UnlinkObjectIn(ctx, tx, objectID)` does the same inside a transaction the component began on `Host.DB()`, so the links go or stay with the object's own row (Notes deletes a note and its links that way).

### Who sees a link

A link gives no right. A person sees a linked object on a file only when both are true: they may read the file (Read or more where it is, with the same rules as its content: shares, hidden folders, and, in a mounted space that does not show hidden names, no file or folder whose name, or whose folder's name, starts with a dot), and the component shows them the object (a note is private to its author). From the object's side, the file is shown as follows:

| The file is      | The person                                  | They see                                                                                 |
| ---------------- | ------------------------------------------- | ---------------------------------------------------------------------------------------- |
| live             | may read it                                 | its name and path                                                                        |
| in the trash     | has it in their trash (they may restore it) | "In the trash", its name and path                                                        |
| deleted for good | made the link                               | "A linked item was deleted"                                                              |
| anything else    |                                             | "Unavailable", with nothing that tells whether it exists, is in the trash or was deleted |

A person who may only read a shared folder does not have its trashed files in their trash: a linked file trashed there is "Unavailable" to them, as a file they lost access to. The person who made a link learns that the file was deleted for good even when they had lost access to it before. This is on purpose (owner's decision, 2026-11-17): they learn that it was deleted, with neither name nor content.

Nothing tells how many objects others linked to a file, nor who: the answer of `GET /nodes/{id}/links`, and a listing of the folder, are the same byte for byte whatever others linked. Every added component that links is asked about the file at the same time and gets 500 ms; one that is slower, fails or is in error is listed as unavailable ("{name}: unavailable for now.") and does not hide the others. A component that does not give up when its 500 ms are over keeps at most 32 of these questions running; past that it is listed as unavailable without being asked, until some of them return. The explorer badge (`linkedByMe`) shows only the links the person made to their own objects.

`LinkedObjects(ctx, viewer, objectIDs)` must answer in one query, whatever the number of ids (in slices of a few hundred ids when the database limits the parameters, as the sample component does), never one query per id. The ids are those of every account's links to the file, so a component whose time depends on the number of links of others would turn the 500 ms limit into a signal: it would go "unavailable" exactly when many links exist, and betray it.

### Mounted spaces

A rescan keeps a file's node when the scanner recognizes the file: renamed or moved inside the space (found by its device and inode), or replaced at its path by an editor that writes a new file (the node stays with the path). The links follow the node. The scanner gives a new node, and the links become witnesses, when the file leaves the disk, is moved out of the space, or comes back with another identity at another path (copied then deleted, moved across two file systems inside the mount, restored from a backup). An editor that renames `a.txt` to `a.txt~` and writes a new `a.txt` keeps the node, and the links, on `a.txt`.

## Writes that make a component's data grow

Last checked: 2026-11-29, against `main` (9ce2cfe): `internal/addonhost/host.go` (`RequireRoom`, line 380), `internal/api/upload.go` (`DiskRoom`, margin at line 171) and the callers in `internal/addons/notes/http.go`, `reminders/http.go` and `calendar/http.go`. The Notes and Reminders search tests ran with `go test -short -tags addontest ./internal/addons/notes ./internal/addons/reminders -run 'Search|Integrity|Limits'` (pass). The FTS5 `integrity-check` on the old tables was not run by hand: that sentence is the migrations' own comment.

The quota of an account counts files only: what a component keeps in its own tables is outside it. So a component that lets a person add data (a note, an event, a reminder) does two things, and Notes is the model (Reminders and Calendar do the same):

- it bounds what one account may hold (a number of objects and a number of bytes), checked in the transaction of the write, and refuses with an error code of its own;
- it calls `Host.RequireRoom(ctx, size)` before every write that makes the data grow, with the bytes the write adds. The core answers `addon.ErrDiskFull` while the disk of the data has less free room than `size` plus the margin the uploads keep (1 GiB, one constant for both). A write that does not grow the data (a shorter text, a pin) does not call it.

Checking the database by hand: the old search tables of Notes (`a_notes_fts`) and Reminders (`a_reminders_fts`) are out of service. They are empty, have no trigger and stay only because migrations never drop anything. `PRAGMA integrity_check` passes on them, but the FTS5 `integrity-check` command fails on them by design: run it on `a_notes_search` and `a_reminders_search` only.

## Long tasks a person asked for

Last checked: 2026-11-29, against `main` (9ce2cfe): `internal/addon/tasks.go`, `internal/addon/addontest/tasks.go`, `internal/addonhost/tasks.go`, `internal/tasks/queue.go` (limits at lines 49 to 54) and the tests `TestAddonTasksRunThenFailOnceRemoved`, `TestAddonTasksWaitWhileOrrbyStops`, `TestHostTasksEnqueueChecksTheOwner` (`internal/addonhost/tasks_test.go`) and the package `internal/tasks` (`go test -short`, all pass).

Long work a person starts (a conversion) runs on the core's task queue and shows in the Activity panel. A component reaches it only through `Host.Tasks()`, never the queue nor the `tasks` table:

- `Register(kind)` in `Start`: the kind's name starts with the component's id and a dot (`convert.image`), otherwise it is refused;
- `Enqueue(ctx, addon.TaskRequest{Owner, Kind, InputNodeID, Params})` returns the task's id. The component checks the person's rights first, and puts in `Params` (JSON, at most 4096 bytes) all a run needs to start again from the beginning, and no secret: they are stored as they are, and kept 7 days after the task ends. The same task (owner, kind, input and `Params`) already queued or running is returned instead of a second one. `Room(ctx, owner)` says how many more tasks the account may queue: ask it first for a selection, so that one that does not fit is refused as a whole (`addon.ErrTooManyTasks`) before its first task. `addon.ErrTooManyTasks` when the account has 100 tasks queued or running (Convert answers 429 `too_many_tasks`). A task asked for with an API token keeps that limit when it runs, days later: `tasks.RunByTokenOf(ctx, id)` is true in its `Run` and `Cleanup`, and the rights are checked as the token would, never as an administrator. The Host refuses a task for another account than the signed-in one (`addon.ErrForbidden`) and one whose input the owner cannot read (`addon.ErrNotFound`). A task queued with no request (from a scheduled job, say) has no signed-in account: only the check that `Owner` may read the input applies, so the component must be sure `Owner` is the right account. `addontest.Host` does the same: with no `CallerID`, only the input check.

The queue runs the kind's `Run`, at most `ORRBY_HEAVY_JOBS` at once, and calls its `Cleanup` after a cancel or a failure. A `Cleanup` that fails before a run that follows a stop keeps the task from running: it fails as "cleanup" (the panel says "What an earlier attempt left could not be removed. Retry to try again."), and "Retry" tries again.

- **`Run` checks the rights again**: "Retry" and the restart after a stop call `Run` without going through the component's routes, maybe days later. `Run` checks with `Host.Can` that the owner may still read the input and write in the target folder, and fails with a `TaskError` otherwise.
- **`Run` must respect `ctx`**: it returns soon after `ctx` ends. Otherwise the task keeps its heavy-job slot after a cancel or the component's removal, until `Run` returns: nothing can take it back.

When the component stops:

- **Orrby stops**: its running tasks stop and stay "running", its queued ones wait; the next start queues them again, `Cleanup` first;
- **removed, or put in error**: its running tasks stop, are cleaned up while its Host still answers, and fail; its queued ones fail too. Both show "The component that runs this task is no longer available. Retry once it is added again." in the Activity panel, and "Retry" works once the component runs again.

Tests of a component use `addontest.Host`: `Tasks()` keeps the kinds and the tasks in memory, `RunTasks(ctx)` runs the queued ones and returns how each ended.

## Files a component keeps outside the person's files

Last checked: 2026-11-29, against `main` (9ce2cfe): `internal/addon/blobs.go`, `internal/addonhost/blobs.go`, `internal/api/addon_blobs.go`, migration `00029_addon_blobs.sql`, `internal/api/addon_blobs_test.go` and `internal/api/addon_blobs_saves_test.go` (`go test -short ./internal/api -run TestAddonBlob`: 7 tests, all pass). Nothing here changed since 2026-11-23 but #263.

A component that holds whole files for a while (Devices: a file on its way from one device to another) keeps them through `Host.Blobs()`, never in its tables nor in the person's files. The objects live in the storage of Orrby (the local disk or S3), under keys of the component (`send-<id>`: 1 to 128 characters of a-z, 0-9, `.`, `_` and `-`, the first one a letter or a digit), and the core keeps one row per object in `addon_blobs`:

- **Quota**: an object counts in its owner's quota while it is kept, as a file does (the used bytes of the account, of `/auth/me` and of Administration include it). `Room(owner)` says what is left; `Put` refuses past it (`addon.ErrQuotaExceeded`), and on the local disk below the margin of the uploads (`addon.ErrDiskFull`).
- **Put** stores exactly the announced size: a shorter or longer content is `addon.ErrSizeMismatch` and nothing is kept. A key already used is `addon.ErrExists`. **PutNode** copies a file of Orrby that the owner may open (`addon.ErrNotFound` otherwise).
- **Open** reads an object (it seeks: `http.ServeContent` answers Range requests); **Delete** takes it out of the quota at once and deletes it.
- **Keys** lists the component's objects, so that it can delete the ones it no longer knows (a stop, or a failed delete, after it forgot what they were for). An object is listed only once its `Put` has ended: the core writes its row in the transaction that counts it, so an object still being written is never listed and never taken for an orphan.
- **SaveAs** makes a file of the object, as the owner, in a folder where they may add files ("" for the root of their own space), with the rules of an upload: the right to add a file there (`addon.ErrForbidden`, or `addon.ErrNotFound` for a folder they do not see), "name (2).ext" for a taken name, and the quota of that space, counted once: the object leaves the owner's count as the file enters the space's. The file takes the object over without a copy (the same SHA-256); into a mounted space, the object is copied, then deleted. The core remembers which file a key became (`addon_blob_saves`): called again by the same owner, `SaveAs` returns that file while it is live, so a save interrupted before the component wrote it down resumes without a second file. `Delete` of the key, or a new `Put` under it, forgets it. Into a mounted space, a stop after the copy and before that record leaves the object, and a retry copies it again ("name (2).ext").
- **Deleted with**: the account of its owner, and the erase of the component ("Erase the data" deletes the objects with the tables). Each deleted row queues its object in `pending_blob_deletes`; the cleanup, at start and every hour (`internal/api/blobs.go`), deletes what was not deleted at once. "Remove" without erasing keeps the objects, still counted in the quota.

`addontest.Host` keeps the objects in memory: `BlobQuota` per account, `BlobKeys()`, `BlobBytes(owner)`, and `Saved()` for the files `SaveAs` made.

## Notes

Last checked: 2026-11-29, against `main` 9ce2cfe: the limits and error codes in `internal/addons/notes`, every name of the screen in `web/messages/en.json`, the saving delays in `web/src/lib/addons/notes/autosave.ts`, and the Notes screen on `npm run dev:mock`. The links, the search and the removal were read in the code and its tests, not run again on a binary for this check.

Notes keeps Markdown notes. Once an administrator adds it, every account can use it; it holds no memory and runs no task while nobody uses it.

- **Private:** a note, a notebook and a tag are seen only by the account that wrote them. Administrators do not see the notes of others either: Administration shows only how many there are, when it asks before erasing. Any route that names a note of another account answers as if it did not exist (404).
- **Text:** a title (300 characters at most, may be empty: the first line of the text is shown instead) and Markdown text, 1 MiB at most.
- **Ceilings per account:** 20 000 notes and 256 MiB of text in all (the sum of the bodies), checked in the transaction that creates or changes a note: a creation, or a change that makes a note grow, over a ceiling answers 409 `notes_too_many_notes` or `notes_too_much_text` and changes nothing; a change that does not make a note grow always works, so a person at the ceiling can cut down. The screens say which ceiling it is.
- **Free disk:** a write that makes the data grow is also refused (507 `notes_disk_full`, with no figure) while the disk of the data has less than 1 GiB free once the write is counted: the margin of the uploads. The editor keeps the text and tries again by itself.
- **Notebooks, tags, pins:** a note is in one notebook or none, and has up to 100 tags. A notebook name has 100 characters at most and a tag 50. Names are unique per account, case ignored. Deleting a notebook keeps its notes, without notebook; deleting a tag takes it off its notes. Pinned notes come first.
- **Sort and group:** the screen sorts by "Last changed" (the default) or "Title" (the API also sorts by creation date), and groups by "By notebook", "By tag" or "By linked folder" (or "No grouping"). Pinning a note does not change its date.
- **Search:** in the title and the text, every word as the start of a word, accents and case ignored, titles first. Quotes, `*`, `-`, `NEAR` and other punctuation are text, never search syntax. The Ctrl+K palette shows the best notes of the person searching.
- **Links:** a note is linked to files and folders the author may read, as described in [Links between components and files](#links-between-components-and-files); the text of the note never holds the path. Deleting a note deletes its links, in the same transaction.
- **Linking from a note:** the editor shows "Linked files and folders" under the title. "Link to a file or folder" opens a picker: it starts at the root of the person's own space (a select lists the other spaces they can open), a folder is opened to look inside, "Link this folder" links the one on show and a click on a file picks it, then "Link "name"" links that file. "Unlink" (the cross on a row) removes a link; a note takes at most 1000 links to items that still exist.
- **The four states of a link,** as [the server gives them](#who-sees-a-link): a live link shows the name and path and opens the item (a folder, or a file in its folder); "In the trash" shows the name, the path and, only when the item is in the caller's trash (the list of their trash holds it), a "Restore" button; an item trashed with its folder has none, restore the folder; "A linked item was deleted" shows no name; "Unavailable" shows nothing, whether access was lost, the item is in someone else's trash or it does not exist. Every state has "Unlink".
- **Grouping by linked folder:** the list groups notes by the folders they are linked to, by folder name (live or in the trash, marked), a note under each of its folders, then the notes linked to no folder (a link to a file only, or to a deleted item, does not count). Pinned notes stay first. The list does not carry links: choosing this grouping reads the links of the notes on screen, six at a time, and again for the notes a later page brings; with another grouping nothing is asked.
- **From a file or folder:** in the details panel (and the phone sheet), the "Link" button (a plus sign) > "Link a note" lists the person's notes (the latest first, or what the search finds) to pick one, shows the notes already linked as "Already linked", and "New linked note" makes a note titled like the item and links it. The "Linked" section then reads the links again. The dialog is its own piece of JavaScript, loaded only when the action is chosen.
- **Export and import:** an **Export** button downloads your notes, and **My account** > **My data** imports a file, merging or replacing: see [Export and import your data](export-import.md#export-or-import-one-component).
- **Remove:** "Remove" keeps the notes, notebooks, tags and links; adding Notes again finds them. "Erase the data" deletes them all, with the search index and the links, and leaves no `a_notes_` table.
- **Account deleted:** its notes, notebooks and tags are deleted with it, even while Notes is removed with its data kept; the links of its notes are deleted by the core in the same transaction.
- **Screens:** `/a/notes` shows the list on the left and the open note on the right; on a phone the list fills the screen until a note is opened, then the editor with a back arrow. The open note is in the address (`/a/notes/<id>`), so a reload or a link lands on the same note. The screens are their own chunk of JavaScript, fetched only when the page opens.
- **Writing:** a title, a notebook, tags and the text in Markdown, written or rendered ("Write" and "Preview"). The rendered view uses the same safe renderer as the preview of a `.md` file: a `<script>`, an event handler, a `javascript:` link or a remote image shows as text or not at all.
- **Saving:** there is no Save button for the content. What is typed is sent 0.8 s after the last key; the indicator reads "Saving…", then "Saved". After a network or server failure it reads "Not saved, trying again…", keeps the text and tries again by itself (after 3, 6, 12, then every 30 seconds); when the server refuses the content (a text over 1 MiB, a title over 300 characters) it reads "Not saved" and waits for "Try now". Leaving the note sends what is waiting. Pins, notebooks and tags are sent at once.
- **List:** pinned notes first, then by last change or by title; filtered by notebook or tag, grouped by notebook or by tag (a note with several tags appears under each); the search box replaces the list with the results of the search above. The "Notebooks and tags" button renames and deletes them.

![Notes at 1440 x 900, in English: the list grouped by notebook with a pinned note, its notebook and tag, and the open note rendered, with the Write and Preview switch and the linked files and folders of the note](images/notes-list.png)

![Notes on a phone, in English: the open note in the editor with the back arrow, the pin and delete buttons, the notebook and tag fields and the Markdown text](images/notes-phone.png)

_Screenshots of 2026-11-29, on the real binary built from `main` 9ce2cfe (1440 x 900 and 390 x 844)._

![The editor of a note in English, 1280 x 900: under "Linked files and folders", a live folder (Docs), a folder "In the trash" with its Restore button, "A linked item was deleted" and "Unavailable", each with a cross to unlink; the list of links scrolls after its third row](images/notes-links.png)

_Screenshot of 2026-11-18, on the real binary, as a second account whose access to a mounted space was withdrawn._

## Reminders

Last checked: 2026-11-29, against `main` 9ce2cfe: the limits and error codes in `internal/addons/reminders`, every name of the screen in `web/messages/en.json`, and the new-reminder dialog in `web/src/lib/addons/reminders`. Added on the image built from `main` (`orrby install reminders`), which started. The time zone, repeat and search rules were read in the code and its tests, not run again.

Reminders keeps things to do, with a date and a repeat when wanted. Once an administrator adds it, every account can use it; it holds no memory and runs no task while nobody uses it. It shows nothing outside the browser: no e-mail, no system notification (a phone shows the reminders through the **Calendar sync (CalDAV)** component: [caldav.md](caldav.md)).

- **Private:** a reminder is seen only by the account that owns its list and by the people that list is shared with (1.9.0, see below), administrators included. Any route that names a reminder of another account answers as if it did not exist (404).
- **A reminder:** a title (required, 300 characters at most), a note (plain text, 10 000 bytes at most), a date and a time or none, a repeat (never, every day, week, month or year; a repeat needs a date), done or to do.
- **Time zones:** the date and the time are kept as the person wrote them, with the time zone of their browser when they set them (an IANA name such as `Europe/Paris`), and the server works out the moment they fall on. "Every day at 9:00" stays at 9:00 on the wall clock across the changes of the clocks. A time skipped when the clocks go forward (2:30 on the last Sunday of March in Paris) reads as an hour later, 3:30; a time that happens twice when they go back is the first of the two, so a reminder never comes an hour late. A reminder keeps its zone when someone travels; changing its date or time takes the zone of the browser again. The time zone database is built into the binary, so the Docker image needs none.
- **More repeats, a date without a time, text kept:** a reminder repeats like an event (every few days, several weekdays, the n-th or last weekday of the month, a number of times; [the set](caldav.md#repeats)); a rule Orrby cannot edit, written by a device, is kept and only its first date shows, and the date stays greyed until "Replace the rule". A due date without a time (`DUE;VALUE=DATE`, as tasks.org writes it) stays a date without a time, late only once its day is over. The text of a reminder from a device or an import is kept as written (alarms, priority, subtasks, the rest), merged line by line when the web changes it, and counts in the 32 MiB ([what Orrby keeps](caldav.md#what-orrby-keeps)).
- **Repeats:** marking a repeating reminder done moves it to its next time to come (the first one after now, so a daily reminder missed for a week moves to tomorrow, or to today when its time is still ahead) and leaves it to do; it never shows under "Done". A monthly reminder of the 31st falls on the last day of a shorter month (30 April) and on the 31st again after it; a yearly one of 29 February falls on 28 February in other years. Changing the date starts the series again from it. To stop a series, set the repeat to "Never" or delete the reminder.
- **Lists:** "To do" (everything not done), "Today" (not done, due before the end of the person's day, overdue ones included), "Scheduled" (not done, with a date), "Done" (latest first). Each list shows its count. Sorted "By date" (the default; without a date last), "Newest first" or "By title"; grouped "By day" (overdue, today, tomorrow, each later day, no date) or "No groups". A list shows the first 200 reminders and says so when there are more.
- **Overdue:** a reminder due now or before and not done. They show first, in red, in "To do" and "Today", and their number shows on the sidebar entry of Reminders (asked again on each page and every minute).
- **Search:** in the title and the note, every word as the start of a word, accents and case ignored, those to do first. The search box of the screen and the Ctrl+K palette use it.
- **Ceilings per account:** 10 000 reminders and 32 MiB of text (titles, notes and the kept text), checked in the transaction of the write: a creation, or a change that makes the text grow, over a ceiling answers 409 `reminders_too_many` or `reminders_too_much_text` and changes nothing; marking done, changing the date and shortening always work.
- **Free disk:** a write that makes the data grow is refused (507 `reminders_disk_full`, with no figure) while the disk of the data has less than 1 GiB free once the write is counted.
- **Links:** a reminder is linked to files and folders the author may read, as described in [Links between components and files](#links-between-components-and-files). The open reminder shows "Linked files and folders" with "Link to a file or folder" (the picker of Notes); a live link opens the item, the other states say "In the trash", "A linked item was deleted" or "Unavailable", and each has a cross to unlink. From a file or folder, the "Link" button (a plus sign) > "Link a reminder" lists the reminders to do (or what the search finds) and "New linked reminder" makes one titled like the item, without a date. In the details panel, the "Reminders" group shows each linked reminder with its date. Deleting a reminder deletes its links in the same transaction.
- **Screens:** `/a/reminders` shows the lists and the reminders on the left and the open reminder on the right; on a phone one of the two fills the screen, with a back arrow. The open reminder is in the address (`/a/reminders/<id>`). "New reminder" opens a dialog that starts on tomorrow at 9:00. The fields of a reminder are saved with "Save"; "Mark done" and the round button of a row act at once. The screens are their own chunk of JavaScript, fetched only when the page opens.
- **Keyboard:** Tab reaches the lists, the search, the sort, the grouping and the rows; ArrowUp and ArrowDown move between the rows, Home and End go to the first and the last, Enter opens one. In every dialog the focus starts on the first control, Tab stays inside, and Escape closes it and gives the focus back to the button that opened it.
- **Several lists, shared (1.9.0):** the same for lists of reminders: up to 50 lists you own, shared to read or to edit, hidden or coloured by each person for themselves; the list every account already had is the default one. The badge of the sidebar counts only the lists that are shown. A list is chosen in the routes with `listId` (the word `list` still names the views To do, Today, Scheduled and Done).
- **Export and import:** an **Export** button downloads your reminders, and **My account** > **My data** imports a file, merging or replacing: see [Export and import your data](export-import.md#export-or-import-one-component).
- **Remove:** "Remove" keeps the reminders and their links; adding Reminders again finds them. "Erase the data" deletes them all, with the search index and the links, and leaves no `a_reminders_` table.
- **Account deleted:** its lists, its reminders and the shares of its lists are deleted with it, even while Reminders is removed with its data kept.

![Reminders at 1440 x 900, in English: the lists with their counts, the reminders grouped by day with an overdue one in red, and an open reminder with its date, its repeat and a linked file](images/reminders-list.png)

![Reminders on a phone, in English: the list of reminders grouped by day](images/reminders-phone.png)

_Screenshots of 2026-11-29, on the real binary built from `main` 9ce2cfe (1440 x 900 and 390 x 844)._

## Calendar

Last checked: 2026-11-29, against `main` 9ce2cfe: the limits and error codes in `internal/addons/calendar`, every name of the screen in `web/messages/en.json`, and the view constants in `web/src/lib/addons/calendar`. The repeat and time zone rules (`internal/addon/recur`) were read in the code and its tests, not run again.

Calendar keeps each account's own events. Once an administrator adds it, every account can use it; it holds no memory and runs no task while nobody uses it. It syncs with the calendar of a phone or a computer once the **Calendar sync (CalDAV)** component is added too: see [Sync your calendar and reminders](caldav.md).

- **Private:** each account has its own calendars, administrators included; an event is seen by the people its calendar is shared with (1.9.0, see below). Any route that names an event of another account answers as if it did not exist (404), and the details panel of a file shared with others lists only the viewer's own events.
- **An event:** a title (required, 300 characters at most), a place (300 characters at most), a description (plain text, 10 000 bytes at most), a colour among seven (Teal, Blue, Green, Amber, Red, Violet, Grey), a start and an end, or "All day" over one or more days. An event lasts a year and a day at most.
- **Time zones:** as for Reminders, the start and the end are kept as the person wrote them, with the time zone of their browser, and the server works out the moments. An event over whole days runs from the midnight that starts its first day to the one that ends its last (25 hours on the day the clocks go back).
- **Repeats:** every few days, weeks, months or years, on several days of the week, on the n-th or the last weekday of the month, on a day of the month, with the rules of Reminders (`internal/addon/recur`, shared by both): the same time on the wall clock across the changes of the clocks; the 31st of a shorter month on its last day and 29 February on 28 February for a repeat made in Orrby, and, for one a device wrote, the months without a 31st skipped, as RFC 5545 says. The earliest year is 1900 (a birthday from a phone fits). **A rule Orrby cannot edit** (every hour, `BYHOUR`, an odd `BYSETPOS`) is kept as the device wrote it and only its first date shows; the editor is locked on it until "Replace the rule" ([details](caldav.md#repeats)). A repeat may end on a day ("Until", that day included, on the wall clock of the event): no occurrence after it shows in the month, week and list views, and the key of one after it answers 404. Moving that day keeps the occurrences changed on their own: those after it show again if the series is made longer. An event that does not repeat has no last day.
- **This one or all:** opening one occurrence of a repeating event offers "This event only" or "All events in the series" for "Save" and "Delete". "This event only" keeps a change or a deletion for that occurrence alone, keyed by its start on the wall clock (`2026-10-29T09:00`), a key the changes of the clocks do not move. "All" from an occurrence moves the whole series by what that occurrence was moved by. Changing the start or the repeat of the series drops the occurrences changed on their own; a new title, place, colour or end keeps them.
- **Views:** month (six weeks from Monday, three events a day then "+3 more" (the number left), a day number opens a new event on that day), week (seven columns; one under the other on a phone) and the list of the next 60 days (the list shows the first 1,000 events and says so); "Today", "Previous" and "Next" page them. A phone starts on the list. An event named in the address (`/a/calendar/<id>`, from a link or a search) opens in its box.
- **Search:** in the title, the place and the description, every word as the start of a word, accents and case ignored, among the events of the person searching only; the Ctrl+K palette shows them under "Calendar".
- **Links:** an event is linked to files and folders the author may read from its box ("Link to a file or folder"), or from the details panel of the item ("Link" > "Link an event": one of the coming events, a search, or a new event titled after the item); the details panel of the item lists it under "Calendar" with its start. Deleting an event deletes its links in the same transaction.
- **What a device or an import wrote is kept:** the text of an event that came from a phone, a computer or an imported file is kept as it was written, with its alarms, its guests, its attachments and the properties Orrby does not know; a change made in the web is merged into it line by line, and the export gives it back ([what Orrby keeps](caldav.md#what-orrby-keeps)). An event with no title shows as "Untitled"; a title or a description too long for the screens shows cut and read-only.
- **Ceilings per account:** 10 000 events, 1 000 occurrences changed on their own in one series, and 32 MiB of text (the kept text counts); a write over a ceiling answers 409 and changes nothing. A write that makes the data grow is refused while the disk is short (507 `calendar_disk_full`).
- **Several calendars, shared (1.9.0):** you can own up to 50 calendars (the one every account already had keeps its events and its address and is the default one). Each is shared with chosen accounts and groups, **to read** or **to edit**; only its owner renames, colours, shares, links, exports, imports into or deletes it, and the events of a shared calendar count in the owner's ceilings. Each person chooses, for themselves, to hide a shared calendar or give it another colour. A calendar nobody can see answers exactly like one that does not exist (404). The administrator is not an exception: sharing is between people, and the share window shows "N people have access" only to an administrator. When the owner's account is deleted, the calendar goes with it for everyone it was shared with. How a share is made: [Teams](teams.md#sharing-a-calendar-or-a-list). On a device: [Sync your calendar and reminders](caldav.md).
- **Export and import:** an **Export** button downloads your events, and **My account** > **My data** imports a file, merging or replacing: see [Export and import your data](export-import.md#export-or-import-one-component).
- **Account deleted:** its calendars, their events and the shares of its calendars are deleted with it, for everyone they were shared with. An administrator is warned before: [Deleting an account](teams.md#sharing-a-calendar-or-a-list).
- **Remove:** "Remove" keeps the events, their changed occurrences and their links; adding Calendar again finds them. "Erase the data" deletes them all and leaves no `a_calendar_` table.

## Devices

Last checked: 2026-11-29, against `main` 9ce2cfe: the limits, delays and error codes in `internal/addons/devices` and every name of the screen in `web/messages/en.json`. Added on the image built from `main` (`orrby install devices`), which started; no file was sent for this check. The trial of 2026-11-23 stands (two sockets of one account, a 1 GB file sent then saved, same SHA-256).

Devices sends a file from one of my devices to another, at once, through the server. Every browser signed in to an account and open on Orrby is a device; only a person's own devices in this version (no sending to another person).

- **Where:** the "Devices" button of the top bar opens the list of devices; "Send to…" is in the menu of a file. The received files show under "Received".
- **A device**: registered once by the browser, which keeps its id; its name is guessed ("Firefox on Windows") and can be changed (60 characters at most). 50 devices per account at most (409 `devices_too_many`); the "Forget" button of a device (then "Forget this device") closes its connection and deletes the files waiting to or from it.
- **Online**: each open tab holds one WebSocket (`/api/v1/addons/devices/ws`). It is refused from another site (the `Origin` must be Orrby's own host, or the host a proxy forwarded in `X-Forwarded-Host`), for a device of another account (404), and past 20 connections per account (429). A second connection of the same device replaces the first. The server pings every 10 s and closes a connection silent for 25 s: a closed tab ends its presence at once, a lost network within 25 s.
- **Sending**: a file already in Orrby that the person may open (copied, so that the original may change or go), or a file of the device (its bytes in a second request, of exactly the announced size, 400 `devices_size_mismatch` otherwise; a send that receives nothing for 2 minutes is cut with 408 `devices_upload_stalled`, and the screen says "the send stopped, nothing was coming any more. Try again."). While it waits, the file counts in the person's quota (413 `quota_exceeded` when it does not fit) and 200 files at most wait per account (429). A device that was offline gets the files waiting for it when it comes back.
- **Receiving**: "Save to…" makes a file in a folder where the person may add files, with the rules of an upload (a taken name becomes "name (2).ext"); "Download" (the file is then marked "Already downloaded") leaves the file waiting, so that a cut download can be taken again; "Decline" deletes it at once, and so does the sender's cancel. A picture (PNG, JPEG, GIF, WebP) shows a preview.
- **Expiry**: a file nobody took is deleted 24 hours after it was sent (checked every minute); its row stays a day more, so that a late action answers 410 `devices_send_gone`. Before a row is forgotten, its file is deleted again (nothing happens when it is gone already), and every run deletes the objects whose send is gone or over (`Blobs.Keys`): a stop between the end of a send and the delete of its file, or after a device was forgotten, leaves nothing for more than a minute once Orrby runs again.
- **A save cut short**: when Orrby stops after the file was made and before the send was marked saved, "Save to…" again marks it saved and answers with that file (no second copy, except into a mounted space when the stop came before the core wrote the save down).
- **Remove**: "Remove" keeps the devices and the waiting files (still counted in the quota) until the component is added again; "Erase the data" deletes them all, the files with them, and leaves no `a_devices_` table.

## Video previews

Last checked: 2026-11-29, against `main` 9ce2cfe, on the image built by the `Dockerfile` and the Tools image built from `tools/Dockerfile`, run with a copy of `deploy/docker-compose.yml` (container `orrby-d331g`, port 18381) and `--profile outils`: a 12-second MP4 made by the ffmpeg of the Tools container was uploaded (poster `ready`, 12.08 s, the 1024-pixel poster served), then the Tools container was stopped and a second video uploaded (see "Waiting for Tools"). The trial of 2026-11-18 with 20 videos (MP4, MOV, MKV in portrait, WebM) in a mounted space stands. The bullets "A source that stays refused" and "Orrby's own thumbnails of a video go" were added on 2026-11-19 and checked against the code and its unit tests only.

Video previews gives each video a poster, a frame taken at a tenth of its duration: the grid shows it (256 pixels), the details panel and the viewer show it larger (1024 pixels), and the details panel shows the duration. A video the browser cannot play (MOV, MKV) opens in the viewer as its poster, with the download button. The frames are made by ffmpeg in the Tools container, described in [Installation](installation.md#the-tools-container-video-previews); without it the component can be added, and waits.

- **Which files:** every file whose type, read from its content, is a video (MP4, MOV, MKV, WebM, Ogg...), in managed and mounted spaces alike. The component reads the change feed every 10 seconds: a video added, changed or restored is queued, and so is a file of a mounted space once Orrby has read from its content that it is a video. At its first start, it looks at every video already there.
- **One video at a time:** each video takes one of the heavy-job slots shared with image previews and hashing ([`ORRBY_HEAVY_JOBS`](configuration.md#orrby_heavy_jobs)). A probe gives the duration and the picture size, then one frame at 10 % of the duration, at most 1024 pixels on its longest side; the 256 thumbnail is made from it. A portrait video keeps its orientation; a video smaller than 256 pixels has only the small thumbnail.
- **Waiting for Tools:** while the Tools container does not answer, the card in Administration > Components, and the page of the component, show the badge "Waiting for Tools" and says "Waiting for the Tools service" with the command `docker compose --profile outils up -d` and the button "Copy the command". The page reports the last known answer of the Tools service, checked at most once a minute: after you stop Tools, the card keeps reading "added" for up to a minute, and it reads "Checking…" while Orrby asks. Once Tools is back, the card turns to "added" within about half a minute (checked on 2026-11-29). Nothing is counted as failed: the queue tries again after 30 seconds, then after a delay that doubles up to 15 minutes, and goes on by itself once Tools answers.
- **States of a video** (`GET /api/v1/addons/videopreviews/media/{id}`, for a file the caller may view): `pending` (queued, or waiting for Tools), `ready` (with `durationSeconds`), `failed`, or `none` (not a video it knows). While Tools is stopped, a video uploaded then is `pending` here, and the file itself has no poster (the grid shows the usual icon); the posters made before stay (checked on 2026-11-29).
- **A file that fails:** a file ffmpeg cannot read as a video (damaged, or not a video) gets no poster, and is not tried again until its content changes. Another error is tried 3 times, 1 then 2 minutes apart. The grid shows the usual icon. A video moved, or trashed and restored, while ffmpeg read it is not a failure: Orrby refuses the file to that job, and the component tries again 5 minutes later.
- **A source that stays refused** (a mounted share or an S3 bucket that is down): the refusals are not failures, but they do not go on every 5 minutes for ever. The wait doubles at each refusal in a row (5, 10, 20, 40, 80, 160, 320 minutes) and stops at 6 hours. Seven days after the first refusal the video is given up: its state is `failed`, with the reason kept (`given up: refused for 168h0m0s (...)`, in the log and in the job's `last_error`), and it is not tried again by itself. It starts again when its content changes (as for any failed video). There is no command to start the previews again, so touching the file (so that its size or modification time changes) is the way to make it try again.
- **Orrby's own thumbnails of a video go:** a video that had thumbnails made by Orrby (a file first typed as an image) is refused to the component while they stand, and nothing is failed. When the preview job of Orrby removes them without the content changing, it writes a "content" change to the feed, and the component queues the video again: it gets its poster without waiting for a change of its content or for a full scan.
- **A change of content** (a new upload over the file, a file changed on the disk) drops its poster at once: a poster never shows a frame of an older version. The component makes a new one. A poster made while the file changed, or moved in a mounted space, is not kept either: Orrby compares the content ffmpeg read with the file's when the poster is stored.
- **Remove:** "Remove" keeps the posters already made and the component's tables. A video whose content changes meanwhile loses its poster and gets none until the component is added again; it then catches up from the change feed (or looks at every video again, if the feed was purged meanwhile).
- **Erase the data:** deletes its tables (`a_videopreviews_*`) and the posters it made, and only those: the thumbnails of images and those of other components stay. The confirmation counts the videos that have a poster.
- **Memory:** on 2026-11-18, the release binary in Docker with the component added and its 21 posters made, after 5 minutes idle: 27.2 MB resident (`VmRSS`), 11.5 MiB for `docker stats`. The peak while posters are made was 66.7 MB (`VmHWM`): one frame of up to 1024 pixels is decoded and scaled at a time. The card says "about 1 MB": what the component itself keeps (a task every 10 seconds, no cache) is lost in the noise of the measure.

## Version history

Issues #201 and #202. The types are in `web/src/lib/api/types.ts` ("Version history") and `internal/addon/history.go`; the component is `internal/addons/history`, and the routes below answer 404 while it is not added. A restore that is not a dry run goes to its end even when the request is cut (the person confirmed it), but not once the session that asked for it has ended, or the account was disabled or lost its administrator role: the step in progress is rolled back and the rest is not made (`internal/history/restore.go:53`, #352; no test of its own, not run); its answer may take up to a few minutes (about 26 s for 20,000 changes on a small server), and the route gives itself 10 minutes to write it. A reverse proxy in front of Orrby needs a read timeout as long, or the answer is lost while the restore goes on: the page then says the restore failed, and the next dry run shows what is left (nothing, once it ended). Last checked: 2026-11-29, against `main` (9ce2cfe): `internal/addons/history` (routes `http.go:44-53`, bounds `gate.go:31-36`, constants `history.go:29-31`), `internal/history` (`restore.go:388`, `keeper.go:28-37`), `internal/addon/history.go:98-128`, `web/messages/en.json`, and their tests (`go test -short -tags addontest ./internal/addons/history ./internal/history ./internal/addon/...`, all pass). The figures of time (26 s, 0.63 s, 10 s) are measures of 2026-11-19, not measured again.

The settings (retention and the cap of the spaces without a quota) are set in Administration > Components, on the page of the component once it is added (**Settings** on its card; "Version history settings"): `GET` and `PUT /api/v1/admin/addons/history/settings` (administrators; 409 `addon_not_added` before it is added, 422 `validation` with the refused fields). A save is checked, handed to the running component, which hands it to the core, then kept: the next start applies it again.

Version history keeps the earlier versions of files and rebuilds any folder as it was at a past date. Nothing is recorded before an administrator adds the component: the timeline starts at the date it was added, and keeps that start while the component stays added, through restarts of Orrby and while the component is in error. Removing it stops the recording. After a removal with "Keep data" and a new add, the timeline starts again from the date of the new add: the folders can no longer be shown as they were before it, but the earlier versions of each file stay in its list of versions (until the retention ends) and can still be opened and restored. Mounted spaces have no history: Orrby shows their folders as they are on the disk.

The data stays in the core (`internal/history`): triggers on `nodes` record every change of a managed space, and an old content is kept by pointing at its stored object, never copied. The component owns the switch, the settings screen, the routes and the screens, and reaches the core through `Host.History()`, which judges the rights of each call itself and serves the content of a version itself (`ServeVersion`), so that the headers on a person's content live in one place.

### Settings and limits

Owner's decisions, 2026-11-19:

- Old versions are **not** counted in the quota of the space. `GET /usage` tells the room they take, and the **Storage** page shows it under the figures of the space, once the component is added: "Old versions: 4 MB in 3 versions, outside the quota", the cap that applies, and how far back the history goes. The answer gives an administrator only the bytes and the cap of another person's personal space, not the versions nor how far back they go (the Storage page does not show that space), and a space without a quota also shows the total of the spaces without one against their shared cap (administrators only). A space the answer has no line for shows nothing.
- They go by age: an old version is kept for the retention (30 days by default, 1 to 365) after it was replaced, and the timeline goes back as far.
- They go by room: all the old versions of a space with a quota take at most 50% of its quota together, so a space never takes more than 1.5 times its quota, whatever the number of versions. The spaces without a quota share one cap set by the administrator: by default 10% of the size of the disk that holds the files (50 GB on S3, whose size is unknown), otherwise 1 GB to 1 PB. Past a space's own cap, its oldest versions go first. Past the shared cap, the purge takes from the space without a quota that holds the most old versions, its oldest first, then looks again. Either way the oldest date the timeline shows moves forward: the timeline never has a hole. A quota or a cap lowered applies at the next purge run.
- With the component added, "Replace" in the upload conflict dialog makes a new version of the same file (same id, favorites, links and access) instead of putting the old one in the trash, and the dialog says so. This is for a file replacing a file in a managed space: a folder replaced, or anything in a mounted space, still goes to the trash. The quota then counts the new size only: the check made when the upload starts leaves the replaced file out.
- Every deletion for good erases the old versions of what it deletes: "Delete forever", "Empty trash", the 30-day purge of the trash, and the deletion of an account or of a space. The confirmation text is for the person's own gestures: "Delete forever" and "Empty trash" say so ("The old versions of these items will be erased too, at least 3 versions that you can see (12 MB).", with the count and the size from `POST /count`; the shorter "The old versions of these items will be erased too." when there is no count). That count covers only what the person may see and change: an item, or something inside it, that is not theirs to change is left out, so the count can be lower than what the deletion would erase. The timeline still shows the name, greyed and not restorable, until the retention ends.

The purge is a core task, not the component's: every hour, while any history line is left, the core removes what is past the retention, then the oldest versions while a cap is passed. It runs with the component added, removed with its data kept, or in error. The component hands its settings to the core at each start and settings change (`History.Enable`); the core keeps the last ones in its `history_settings` table (retention and cap; whether it records is kept per space in `history_spaces`), and the purge reads them there.

### Routes

All under `/api/v1/addons/history/`, behind a session. Dates are Unix seconds; a date after now is read as now. A version id is opaque (sealed by the server, bound to its file): it shows nothing of how many changes the server records.

| Route | Answer |
| --- | --- |
| `GET /spaces/{spaceId}/children?at=` | `HistoryChildren` of the space root: the items as they were, what each became (`now`), the ids added since |
| `GET /nodes/{id}/children?at=` | `HistoryChildren` of a folder (404 for a file) |
| `GET /nodes/{id}/versions` | `{ floor, versions }`, newest first (404 for a folder) |
| `GET /nodes/{id}/versions/{versionId}/content` and `/download` | the content, served by the core as `/nodes/{id}/content` and `/download`: the same headers, Range, `Last-Modified` set to the version's date, `?as=svg` on `content`; without `read` on the file, 404 on `content` and 403 on `download` |
| `GET /spaces/{spaceId}/activity?folder=&from=&to=&limit=` | `{ floor, changes: [{ at, n }], more }`: the exact instants the folder's listing changed, oldest first |
| `POST /nodes/{id}/versions/{versionId}/restore` | `{ node, at }`: the old version becomes the content again; `at` is the instant of the change (null when nothing changed), and restoring to `at - 1` undoes it |
| `POST /restore` `{ nodeId?, spaceId?, at, dryRun, expect? }` | `{ plan, node?, at?, done?, remaining?, undo? }`: `dryRun: true` changes nothing and gives the plan with its `fingerprint`; the restore itself sends it back as `expect`, and answers with `at`, the instant of its first change, `done` and `remaining` (changes made, and not made: above 0, run the restore again), and `undo`, `{ nodeId }` or `{ spaceId }` (restoring it to `at - 1` undoes the restore; left out when the caller may not restore it). Each skipped item has a `reason`: `content_gone`, `no_access`, `holds_target`, `too_deep`, `rights_gone`, `file_type_blocked` (a file type rule of the space refuses its name now: it stays as it is, #329) |
| `POST /count` `{ nodeIds }` or `{ trash: true }` | `{ versions, bytes }`: what deleting these items, or emptying the caller's trash, would erase with them |
| `GET /usage` | the room the old versions take per space, with the caps |

Bounds (after the validation, before the core is asked; design decision, 2026-11-19): an account runs at most 2 dry runs or counts (`POST /count`) at once, and 1 restore; the server runs at most 2 restores at once, all accounts together. Past a bound the answer is 429 `rate_limited` with `Retry-After: 2`, at once: nothing queues (`internal/addons/history/gate.go`, on the model of the search's). The bound is taken before the 404 and 403 checks, so an account aiming at a space it cannot reach holds one of the server's 2 restore places for the time of the plan (a few milliseconds); this is accepted.

Validation (422 `validation`, before anything else): `at` is a whole number above 0; `activity` takes `limit` from 1 to 10,000 (10,000 by default), refuses `to` before `from`, and reads a `from` before the floor as the floor, without error; `restore` needs exactly one of `nodeId` and `spaceId`, and `expect` when `dryRun` is false; `count` takes 1 to 1,000 ids.

Errors, in this order (the first that applies wins, so an answer never tells apart what the caller may not reach): 422 `validation`, 429 `rate_limited` with `Retry-After` (the bounds above: they come right after the validation, before the core), 404 `not_found` (what the caller cannot reach is "not found", and so is a version id of another file), 409 `history_unavailable` (a mounted space), 422 `before_floor` (`children` and `restore` only; the body carries `floor`), 422 `not_then` (the item was not there at that date), 403 `forbidden`, then the errors of the change: 409 `in_trash` (an old version of a file in the trash: restore the file first), 410 `version_gone` (the content is no longer kept; nothing changed), 409 `restore_busy` (another restore of the same space, by another account, is running, an Undo too; nothing changed, try again when it ends), 409 `plan_changed` (the tree changed since the dry run; nothing changed), 413 `restore_too_large` (more than 20,000 changes: restore the subfolders one by one), 413 `quota_exceeded`.

### Who sees what

No answer gives the name, the size, the number or the existence of an item the person could not reach today by browsing:

- They must be able to list the folder now. Each item shown at a past date is judged by its folders at that date with today's access entries, and what it became by its folders today: an item out of reach today is shown as `elsewhere`, with no current name. The path of a folder skips the folders the person may not see.
- A personal space shows its history to its owner only, even to an administrator. On `GET /usage`, an administrator sees every managed space, but only the bytes of another person's personal space (as the used room of an account); anyone else sees their own spaces only, without the total of the spaces without a quota.
- Restoring needs `write` on the target (the folder, or the file's folder) and on every item the restore brings back from elsewhere, or the whole restore is 403. An item under the target that the person sees but may not change is left as it is (`skipped`, `no_access`); an item they may not see is neither changed nor counted nor listed. If the restored item's name is taken next to it, even by an item the person may not see, it gets "name (2)", and nothing names the other item.
- A folder added since the date that holds an item the person may not see or may not change stays where it is, listed `no_access`. That tells that something is under it, as the explorer's trash does (403 on such a folder).
- A folder or file deleted for good that had rights of its own (inheritance cut, or hidden from who has no access) lost its access entries with it, and the history does not keep them. It comes back closed: inheritance cut, hidden, no entries, with what was under it. Only who reaches it without entries sees it then: an administrator in a shared space, the owner of a personal space; they give it its rights again. Anyone else may not bring it back: it stays deleted with what was under it, listed `rights_gone`. It never comes back open.

### How a restore applies

- **In steps.** The plan is computed without holding the database, then applied in steps of at most 500 changes, each a short write. Between two steps, uploads, renames and sign-ins go through: on a folder of 10,000 changed files a rename every 50 ms waited at most 0.63 s and never failed, where a restore in one piece held the database 10 s and made it fail after 5 s (measured on a small shared server).
- **Safe to run again.** Restoring to a date puts each item back as it was then. If a restore stops half way (an error, Orrby stopping), `remaining` says how many changes were not made: the screen says "Restore incomplete: some changes could not be made (3). Restore again to the same date.", and the same restore (a new dry run, then the restore, same date) puts back what is left and leaves alone what is already as it was. Closing the page does not stop a restore that started.
- **The tree changes during it.** `expect` is checked against the plan computed at the start. Each step reads its items again and applies them as they are now, as a restore run again would: an item renamed meanwhile still gets its name of then; an item deleted for good or moved meanwhile (into a folder the person may not see, perhaps) is not changed and counts in `remaining`. A name another item took meanwhile gives "name (2)". Each step judges its items with the rights of the moment: an item the person may no longer reach or change, or a folder they may no longer write in, is left as it is and counts in `remaining`; so is a folder that would go under itself (someone moved its new place into it meanwhile) or past 64 levels, and a content the purge forgot meanwhile.
- **One at a time.** While a restore of a space runs, another restore of that space (an Undo too) answers 409 `restore_busy`: two restores to two dates would leave a tree of neither. Dry runs still answer. The space is held only once the restore's plan is checked (`not_found`, `forbidden`, `before_floor` and the other errors of the plan come first), so a person who may not reach a space can never make its restores wait; a dry run never holds it. When another restore of the space ended between the plan and the hold, the plan is read again under the hold, and `expect` checked against it (409 `plan_changed` if it moved).
- **Quota.** The plan's total must fit the quota before anything changes. The steps then give back room before they take any: the files that grow come last, and a step that would go over the quota is refused (the restore stops there, and the rest counts in `remaining`), even when a later change of the plan would give the room back, since that change may be skipped by then.
- **One trash batch.** What was added since the date goes to the trash as one batch, with one trash date, even across steps: restoring it from the trash brings it all back at once. Running a stopped restore again puts what is left in a second batch. The batch has no name of its own in the trash (the trash shows the folder and its date): there is no place for one yet.
- **Undo.** Every line a restore writes is dated at `at` or later. Restoring `undo` to `at - 1` undoes it, in steps too and safe to run again. `undo` is the restored item, or, when items were brought back from other folders, the folder that holds the target and those folders (the space root when nothing smaller does): restoring only the target would leave the items brought back in it, since they were not in it before. Undo needs `write` on that folder and on the folder holding it: `undo` is the deepest such folder the person may restore, and is left out (no Undo offered) when they may restore none, rather than offering one that answers 403. If someone changed the folder during the restore, their changes are dated after `at` too, so Undo takes them back as well; the dry run of the Undo counts them.
- **Left as they are.** A folder of then that now holds the restored folder cannot go under it: it stays, listed `holds_target`. A folder brought back that, with what it holds now, would go past 64 levels (the explorer's limit) stays, listed `too_deep`.

### Removing the component

Only a removal stops the recording, through the manifest's `Removed` hook. A restart of Orrby keeps it, with the same start of the timeline. So does a component in error (settings refused at start, or the secret store locked, see [Back up and restore](backup-restore.md)): its routes answer 503 `addon_in_error`, but the triggers of the core go on recording every change, on purpose, so that the timeline has no hole once the component works again.

"Keep data" stops the recording; what is kept stays and keeps ageing under the last settings (the core's purge). "Erase data" stops the recording, then deletes every history line, the settings and every content kept only for the history, through the manifest's `Erase` hook (the component has no table of its own); it can be run again after an error. The dialog counts the old versions first (`EraseImpact`, from `History.CountAll`).

## Convert: the Tools container's limits

Last checked: 2026-11-29, against `main` 9ce2cfe: the actions and limits in `internal/addons/convert`, and a trial on the image built from `main` with the Tools container: a PNG (800 x 600) converted to WebP, longest side 400, gave a 6,386-byte `pic.webp` next to the original in a few seconds; with the Tools container stopped, the list of conversions was empty and a conversion answered `tools_missing`. The memory figures of the table were not measured again (they are from 2026-11-22, below). On 2026-11-20, with the ffmpeg of the Tools image (8.1.3) in a container of 512 MB. On 2026-11-22, the same ffmpeg 8.1.3 (Alpine 3.24) converted, one thread, in a container of 1 GB without swap, PNG pictures of random pixels (the worst case) at the limits of the table below: 31.3 megapixels to WebP (784 MiB at most), 19.6 megapixels of 16 bits with transparency to WebP (874 MiB), 51.9 megapixels to JPG (837 MiB) and to PNG (497 MiB), 34.7 megapixels with transparency to PNG (446 MiB) and to JPG (608 MiB); none was stopped for memory.

### What it converts

Convert makes a copy of a file in another format, next to the original, which does not change. The copy has the same name with the new extension (`Beach.png` gives `Beach.webp`; a taken name becomes `Beach (2).webp`). It is the "Convert…" action of a file, or of up to 100 files at once (the same kind of file: a mix is refused with `mixed`). The result counts in the quota. It runs in the Tools container and shows in the Activity panel, where it can be cancelled.

| Kind | From | To | Limits |
|---|---|---|---|
| Picture | pictures | JPG, PNG, WebP; "Reduce the size of the picture" takes the longest side, 8192 pixels at most, and never enlarges | 200 MiB; megapixels by memory, below |
| Video | videos | MP4 (H.264 and AAC) | 8 GiB and 2 hours |
| Sound | sounds | MP3 | 2 GiB and 6 hours |

A video is not offered as MP3: only a sound file is. Without the Tools container the list of conversions is empty and a conversion answers `tools_missing` ("Conversions need the Tools service."); the dialog says "This file cannot be converted: its format is not supported, or it is too large." for a file nothing fits (checked on 2026-11-29 for the first two, in the code for the others).

### Memory of the Tools container

A picture is converted whole in memory, and the Tools container has 1 GB (`mem_limit: 1g` in `deploy/docker-compose.yml`; 512 MB before 0.4.0). This is a ceiling, not a reservation: the container takes it only while it converts a large picture. Before ffmpeg runs, the Tools service compares the picture's size with what its conversion can hold in that memory, and refuses a larger one with `too_large`; the message gives the picture's megapixels, the limit and the memory. The limits follow the container's memory, read when the Tools service starts. With 1 GB:

| Conversion | 8-bit picture without transparency (a photo) | Picture with transparency or 16 bits per channel |
|---|---|---|
| To WebP | 31.3 megapixels | 19.6 megapixels |
| To JPG | 52.2 megapixels | 34.8 megapixels |
| To PNG | 58.7 megapixels | 34.8 megapixels |

With 512 MB, the value of 0.3.0's Compose file, WebP takes 13.4 megapixels (8.4 with transparency) and JPG 22.4 (14.9).

A JPEG made smaller ("Max side") is read at a half, a quarter or an eighth of its size when that still leaves its largest side at least the size asked: a 48-megapixel photo made 1600 pixels wide is read as 3 megapixels.

To convert larger pictures, give the Tools container more memory: in `deploy/docker-compose.yml`, under `orrby-tools`, raise both `mem_limit` and `memswap_limit` (to `2g`: WebP up to 67 megapixels, JPG up to 111), then `docker compose --profile outils up -d`. The other containers do not change. With `ORRBY_FFMPEG` (no Tools container), the limit follows the memory each ffmpeg may use there, 1 GiB.

### One job at a time

The Tools container runs one job at a time: before and after each one, it stops every process left in the container, so that a crafted file can leave nothing running, and that needs no second job beside it. While a conversion runs (a 2-hour video at most), the posters of new videos wait: the Video previews component tries again after 30 seconds, then after a delay that doubles up to 15 minutes, and counts no failure. To make them sooner, cancel the conversion in the Activity panel. A conversion that hangs (no progress for 2 minutes) is stopped and ends with `timeout`.

