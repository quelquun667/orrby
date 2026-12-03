# Contributing

How a feature goes from idea to merge in Orrby. The commands are in the README, under "Development".

## Contract first, then handler

The server and the web app of a feature are often built at the same time, on separate branches. They agree through one file: `web/src/lib/api/types.ts`, the API contract.

1. **Contract.** Add the types, the route and its rules in the doc comment of each type, the error codes, and the method on the `Api` interface. Add the method to the real client (`client.ts`) and an answer with realistic data to the in-memory API (`mock.ts`, or a `mock-<feature>.ts` file next to it): fictional people only ("Alex", "Sam"), names in French and in English.
2. **Route.** Register the route once in `routes()` (`internal/api/server.go`) with its middleware: `requireUser` for a session, `requireAdmin` for the admin pages, `requireStorage` when it reads file content. Changes (anything but GET) are checked for same origin by the router itself. When the server side is built later, the handler is a stub in the feature's own file that answers 501 `not_implemented` (`writeError(w, http.StatusNotImplemented, "not_implemented", ...)`; the v0.2 and v0.5 waves had a `writeNotImplemented` helper, removed once their handlers were filled). Add the route to the table of `internal/api/v02_routes_test.go`, which checks its middleware and that it answers 401, 403 and 501 as it should; when the handler is filled, add its pattern to `v02Filled` in the same file, so that the table keeps checking its middleware and 401 and leaves the rest to the handler's own tests.
3. **Web.** The screens are built on `npm run dev:mock` against the mock, without the Go server.
4. **Handler.** The feature's server issue replaces only the body of its handler. Its answers must match `types.ts` field for field; when they cannot, the contract changes first, in the same pull request, with the mock.

Contract waves group the routes of several features in one pull request, so that parallel branches never edit `routes()` or the same part of `types.ts`.

## Translations

Every text of the interface is in `web/messages/fr.json` and `web/messages/en.json`, never in a component.

- Keys are prefixed by their feature: `search_`, `favorites_`, `addons_`; the texts of one addon start with `addon_<id>_` (`addon_notes_menu`).
- Keys are inserted in alphabetical order in both files, so that two branches adding keys rarely touch the same lines.
- Both files always have the same keys. French addresses the reader as « vous ».

## Addons

Last checked: 2026-11-29, against `internal/addon` and `internal/addons/all` (`main` at 9ce2cfe); the test commands below were run for `./internal/addon/...` with `-race -short -tags addontest`, and `go test ./internal/db -run TestMigrationsNeverChange` passes. `npm run budget` passes (idle 16.3 KiB of 32 KiB).

An addon (a "component" in the interface) is an optional feature compiled into the binary but asleep until an admin adds it: an addon that is not added has no table, route, task, screen or menu. What admins see is in [docs/addons.md](docs/addons.md).

### Where the code goes

| Path                                  | What it holds                                                                                   |
| ------------------------------------- | ----------------------------------------------------------------------------------------------- |
| `internal/addon`                      | The contract: `Addon`, the optional interfaces, `Manifest`, `Validate`, `Host`.                 |
| `internal/addons/<id>/`               | One package per addon: its code, its goose migrations (`migrations/*.sql`) and its sqlc code.   |
| `internal/addons/all/all.go`          | The one hand-written list of shipped addons. Add the constructor to `builtin`.                  |
| `internal/addon/addontest`            | A fake `Host` for addon tests.                                                                  |
| `internal/addon/addontest/sample`     | A sample addon built only with `-tags addontest`, registered in `all` by `sample_addontest.go`. |
| `internal/addonhost`                  | The core side: the registry that starts added addons at boot, and the `Host` they get.          |
| `web/src/lib/addons/<id>/`, `/a/<id>` | The addon's screens and types in the web app (from v0.2).                                       |

### What an addon implements

- `Addon`: `Manifest()`, `Migrations() fs.FS` (the goose files at the root of the FS, usually `fs.Sub` of an `embed.FS`), `Start(ctx, Host)` and `Stop(ctx)`. `Start` returns quickly; long work goes through `Host.Go` or `Host.Every`, never a bare `go` statement, so a panic is caught and counted.
- Optional: `Router` (API under `/api/v1/addons/<id>/`, session required, the person from `Host.Caller`), `Configurable` (`Validate`, `Test`, `Apply` of JSON settings without secrets), `LinkTarget` (titles of linked objects a person may see; the core decides who may read the file, the addon who may see its object, see [docs/addons.md](docs/addons.md#who-sees-a-link)), `Searcher` (results in the Ctrl+K palette).
- An addon that works on files in the background follows the change feed (`Host.Changes` from a cursor it keeps in its own table, `Host.LastChange`). On its first start, or when the feed answers `ErrCursorExpired`, it rescans with `Host.Nodes().Files(ctx, mimePrefix, after, limit)`: the live files whose type starts with `mimePrefix` (`"video/"`, or `""` for any), by id, a page at a time from `after` (`""` for the first page). Like `Stat`, it checks no access: what the addon learns of a file is shown to a person only after `Host.Can`.
- `Host.Tools()` runs ffmpeg through the Tools container, for an addon whose manifest says `NeedsTools: true` (Video previews, `internal/addons/videopreviews`). `Available(ctx)` is cheap (the answer is kept a minute, ten seconds after a failure); `Probe(ctx, nodeID)` gives a `Media` (container, duration in seconds, picture size with the rotation applied, and `Version`, an opaque name of the content it read); `Poster(ctx, nodeID, at, width)` gives one JPEG frame, never enlarged, and the version it read. Each job reads the current version of the file: a probe and a poster of different versions saw two contents. Errors wrap `addon.ErrToolsUnavailable` (wait and try again, never count it against the file), `addon.ErrUnreadable` (the file is the problem: give up until its content changes) or `addon.ErrNotFound` (gone, moved, trashed or changed meanwhile, including a file Orrby refused or cut while the job read it: `Stat` it, and try a live file again later without counting the try; a move or a trash and restore brings no content change in the feed). Run each job inside `Host.HeavySlot`, shared with previews and hashing.
- Long work a person asks for (a conversion) is a task kind (`addon.TaskKind`, `internal/addon/tasks.go`) on the core's queue (`internal/tasks`, #228): `Kind()` (`<addon id>.<name>`), `Run(ctx, task, progress)` and `Cleanup(ctx, task)`. The queue runs at most `ORRBY_HEAVY_JOBS` tasks at once, each in a heavy-job slot it holds for the kind (so a kind never takes `Host.HeavySlot` itself), fair between accounts; it cancels (owner or administrator), retries a failed task (owner), queues again what a stop cut (`Cleanup` runs before that run), and removes finished tasks after 7 days. `Run` returns the file it made (`TaskResult.OutputNodeID`, which the Activity panel opens) or an error; an `*addon.TaskError` carries the code the web app shows (`activity_error_<code>` messages). The kind checks the person's rights before queueing (`tasks.Queue.Enqueue`) and again when it writes. Who sees, cancels or retries a task is `tasks.Decide`. Registering is `tasks.Queue.Register` (`api.Server.Tasks()`); an addon reaches it through `Host` once the Host offers it (#229).
- `Host.PutThumbnails(ctx, nodeID, thumbs)` stores the 256 and 1024 thumbnails of a file (JPEG, PNG or WebP, 4 MiB each at most), marked with the addon's id: the grid and the viewer show them, a change of the file's content drops them (core trigger `thumbnails_addon_content`), and erasing the addon removes them and only them. A file Orrby makes thumbnails of itself (an image) is refused with `addon.ErrHasThumbnails`: nothing failed, and there is nothing to do until its content changes. Set `Thumbnail.Version` to the version the job read, and a file whose content is no longer that one (changed, or moved in a mounted space, after ffmpeg read it), or changed while they were stored, is `ErrNotFound`, and nothing is kept. The fake Host of `addontest` does the same with `addontest.Version(node)`.

### The manifest

- `ID` matches `^[a-z][a-z0-9]{1,23}$` and never changes once released. It names the routes, the tables (`a_<id>_*`), the goose version table (`a_<id>_goose_db_version`) and the secrets (`addon.<id>.<field>`).
- `Tables` is the exact list of tables the migrations leave. Virtual tables carry their module (`fts5`, `fts4`, `rtree`); their shadow tables are derived, not listed. Erasing an addon drops this list in one transaction, so a table missing from it would stay behind.
- `Impact` counts what erasing would take away ("214 notes"); it reads only the addon's tables and works when the addon is not started.
- `Menu` lists the sidebar entries of its screens (`ID`, `LabelKey`, `Path`, `Icon`), sent by `GET /auth/me` while the addon is added. A path is `/a/<id>` or a page below it (lowercase letters, digits, `-`, `_`, `/`); the registry leaves out any other. The web side needs the matching `menuLabels` and an icon of `web/src/lib/addons/icons.ts`.

`addon.Validate(manifest, migrations)` checks all of it, and every addon test calls it. It refuses:

- an invalid id, message key, version or `Requires` entry;
- a menu entry with an invalid id, label key or icon, listed twice, or whose path is not a page of the addon;
- a table not named `a_<id>_<name>`, listed twice, or named like the goose version table;
- a migration that creates, changes, indexes, puts a trigger on, or writes a table outside `a_<id>_*`, or uses `PRAGMA`, `ATTACH`, `DETACH` or `VACUUM`;
- a view (it is not in `Tables`, so erasing the addon would leave it behind, and it can read any core table);
- a virtual table with a module other than `fts5`, `fts4` or `rtree`, or an external `content=` table that is not the addon's own;
- a `REFERENCES` clause to a core table, except `users(id)` with `ON DELETE CASCADE`: deleting an account takes its addon data, even when the addon was removed with its data kept. Files and folders are never referenced: links go through `Host.Links` (`node_links`), which keeps a witness row when the file is deleted for good;
- a difference between the tables the migrations create and `Tables`.

Migrations only add, as for the core: no column or table is ever dropped ([docs/compatibility.md](docs/compatibility.md)). `Validate` enforces it in the Up sections: `ALTER TABLE ... DROP COLUMN` is refused, and so is `DROP TABLE` except for a scratch table that the same file created (so a table changes by adding columns or by adding a new table; replacing a persisted table is not possible). Down sections may drop anything of the addon.

What `Validate` cannot see stays a review rule: it reads the SQL with a small lexer, not a parser, so a statement that reads a core table without naming it as a target (`INSERT INTO a_<id>_x SELECT * FROM users`, `CREATE TABLE a_<id>_x AS SELECT * FROM users`, a trigger body that selects from a core table) is not refused. The data an addon reads of the core goes through `Host`.

### Data an addon keeps outside its tables

An addon whose data lives in core tables (version history: its lines and the old contents it keeps) sets `Manifest.Erase` and `Manifest.EraseImpact`: erasing the addon calls `Erase` after the database copy and before its own tables go, with a Host that is not started (only `ID`, `History`, `Logger` and `Now`). `Erase` must be safe to run again; the history's `Erase` stops the recording first (`Disable`). What an addon keeps going while it is added, through Orrby's restarts and its own errors, ends in `Manifest.Removed`, never in `Stop`: `Stop` runs at every shutdown and whenever the addon is put in error, `Removed` only when an administrator removes it (data kept or erased, before `Erase`), after its `Stop`, with the same Host as `Erase`. An error from `Removed` stops the removal (the addon is stopped but stays added), and it must be safe to run again. The history stops its recording there (`Disable`): stopping it in `Stop` moved the start of the timeline to every boot. Work that must go on with the addon removed belongs to the core, not to the addon: the history's purge is a core task, and the core keeps the settings it needs (the `history_settings` table).

Any core path that deletes a stored object must also respect `history_blobs` (version history, #201): an object named there is an old version and is never deleted by another path. Every deletion for good erases the old versions of what it deletes, in the same transaction: "Delete forever", "Empty trash", the 30-day purge of the trash, and the deletion of an account or of a space (owner's decision, 2026-11-19). Only the person's own gestures ("Delete forever", "Empty trash") show the confirmation text. A path that forgets either rule loses a kept version or keeps an object forever. `history_blobs` has one owner per object key (the first node that released it): never give a node the object key of another node (copy by reference, dedup); a copy is a new object, or the old versions of one node are erased with the other.

### What an addon may import

An addon reaches the core only through `addon.Host`: access checks, read-only node lookups, the change feed, links, accounts, secrets, background tasks, heavy-job slots, thumbnails, logger and clock. `Host.DB()` is for the addon's own tables only.

A package under `internal/addon/` or `internal/addons/` may depend, even indirectly, on the standard library, third-party modules and only these packages of Orrby:

- `internal/addon` (the contract);
- `internal/access` (pure access rules);
- `internal/addon/...` and `internal/addons/...` (addons and their test helpers).

Everything else is closed, including `internal/db`, `internal/db/store`, `internal/storage`, `internal/secrets`, `internal/auth`, `internal/files`, `internal/config`, `internal/preview` and `internal/api`, and so is any package added to the core later.

`TestAddonsDoNotImportTheCore` in `internal/addon/guard_test.go` checks it with `go list` on every package under `internal/addon/` and `internal/addons/`, with and without `-tags addontest`, and for each published build: the host, `linux/amd64` and `linux/arm64` with `CGO_ENABLED=0`, since a file with a build constraint only shows in some of them. A build tag other than `addontest` is not covered: the release never sets one. When an addon needs something the Host does not offer, add it to `Host` (and to the fake in `addontest`) in its own change.

### The web side of an addon

Last checked: 2026-11-22, against `web/src/lib/addons/` and the tests next to it.

The web app learns which addons are added from `GET /auth/me` (`session.addons`) and what it can do for each from one hand-written list, `web/src/lib/addons/frontends.ts`, as `internal/addons/all/all.go` is for the server. To bring an addon's screens, add its entry there:

- `screen`: a dynamic `import()` of the root component under `web/src/lib/addons/<id>/`. It gets what follows `/a/<id>/` in `rest`; the route `/a/<id>/...` loads it only while the addon is added (otherwise the 404 page, or 503 for an addon in error).
- `menuLabels`: the message function of each `labelKey` of its menu entries (`m.addon_<id>_menu`), imported statically; no lookup by name in the opening.
- `linkActions` ("+ Link" on a file), `searchGroupLabel` and `commands` (Ctrl+K palette): optional. `registry.ts` answers `menuEntries`, `linkActions`, `commands`, `searchGroupLabel` and `pageFor` from the added list, and only for an addon whose state is `added`.
- `topBar` and `host`: an addon may put a button in the top bar (the explorer's and the home page's, and the phone's) and keep a part on every page while it is added. Each is a dynamic `import()` of a component, fetched once the page is drawn (`AddonParts.svelte`, `shellParts` in `registry.ts`) and unmounted when the addon is removed: that is how Devices opens its WebSocket only while it is added. `topBar` gets `phone` (larger buttons); keep the button small, and open a dialog kept by the `host` rather than mounting one in the bar.
- Texts: `addon_<id>_name`, `addon_<id>_description`, one `addon_<id>_impact_<what>` per count of its `Impact` (they take `{count}`) and one `addon_<id>_warning_<what>` per warning. The counts of links and secrets and the warnings the core adds are `addons_impact_links`, `addons_impact_secrets`, `addons_impact_warning_required`, `addons_impact_warning_tasks` and `addons_impact_warning_uncounted`.
- Erasing is confirmed by typing the addon's id, never its translated name.

### Testing an addon

```bash
go test -race ./internal/addons/<id>/...
go test -race -tags addontest ./internal/addon/... ./internal/addons/...   # with the sample addon, as CI does
```

`addontest.Host` is an in-memory `Host`: fill its fields (accounts, nodes, access levels, change feed), call `Start` with it, and drive the addon. Its `Go` and `Every` run the function once, at once. Its `Files` field is what `Nodes()` answers, `Files(...)` included; its `Media` field is the `Tools` it hands (nil gives a Tools service that is never available), so a fake ffmpeg is a small struct in the test.

## Pull requests

- One branch and one pull request per issue; the title is a Conventional
  Commit (`feat(api): ...`, `fix: ...`, `chore: ...`) and the merge is a squash
  once the CI is green.
- `main` is protected: the `backend`, `frontend`, `docker` and `title` checks
  must pass, with the branch up to date.
- The CI (`.github/workflows/`) runs on GitHub-hosted runners. On a first
  pull request from a new contributor, it waits until a maintainer approves the
  run. Workflows use `pull_request`, never `pull_request_target`, grant each job
  only the permissions it needs, and pin every action to a commit SHA (with its
  version in a comment; Dependabot keeps them up to date).
- Code, comments, commits and docs are in English.
- Database migrations only add (see [Upgrade and roll back](docs/upgrade.md)).
  `TestMigrationsOnlyAdd` catches `DROP`, `DELETE`, renames and the like in an
  Up section, not an `UPDATE` that overwrites a column: a review has to look
  for that one (a deliberate backfill, as in 00010, is fine).
- From 1.0, data and API stay compatible ([docs/compatibility.md](docs/compatibility.md)).
  A merged migration never changes: `TestMigrationsNeverChange` keeps their
  SHA-256, and a pull request that adds one records it with
  `go test ./internal/db -run TestMigrationsNeverChange -update`. `/api/v1`
  only adds: a new route goes into `apiV1Routes` (`internal/api/compat_v1_test.go`)
  with the types of its bodies, and `TestAPIV1Compat` fails on a field, a route
  or an error code that disappears; record what you add with
  `go test ./internal/api -run TestAPIV1Compat -update`.
- A test is never changed to make it pass: the code is.
- A long test (a million rows, a deep tree, a large archive: more than about
  ten seconds under `-race`) starts with
  `if testing.Short() { t.Skip("<why it is long>") }`, in the test function
  itself. The `backend` check runs `go test -race -short ./...`; the
  "Long tests" workflow runs those tests on `main` after each merge that
  changes Go code (and by hand from the Actions tab), found by
  `.github/scripts/long-tests.sh` (`LIST=1` prints them). Before opening a
  pull request that touches a long test or the code it covers, run it on
  your machine: `make test` runs everything.
- In `internal/api`, `newEnv` copies a database migrated once per package run
  (`migratedDB` in `testdb_test.go`) instead of migrating each time.

## The changelog

`CHANGELOG.md` is written for the people who run Orrby, not for developers,
and the GitHub release of a version shows its section as it is
(`.github/scripts/release-notes.sh`; a tag without a section is not released).

- A pull request that changes something a person can see adds one line under
  `## [Unreleased]`, in `### New`, `### Improved`, `### Fixed`, `### Security`
  or `### Upgrading`: what they can do now, or what was wrong and is fixed.
- Plain words: no API route, schema number, table, package or variable name,
  and no pull request number. Only `### Upgrading` names a file or a command
  to run. The details belong in `docs/` and in the pull request.
- One or two sentences per line, starting with the thing in bold:
  `- **Quick search** (Ctrl+K): find a file or a folder by name ...`.
- A version starts with one sentence that sums it up.

## The JavaScript budget

The JavaScript the app loads when it opens must stay under **200 KiB gzip**
(204,800 bytes), and what it fetches by itself once the first screen is idle
under **32 KiB gzip** (32,768 bytes). The `frontend` CI job checks both after
`npm run build` and fails the pull request above either limit.

What counts is what a signed-in user's browser runs before the first screen
(`/`): the three client entries that `200.html` loads, the root layout, the
`(app)` layout and the home page, each with all of its static imports.
Anything reached only through `import()` is lazy and does not count. A chunk
the app fetches by itself at every opening, once the first screen is drawn and
the browser is idle (the tus upload engine, preloaded with
`requestIdleCallback`), does not delay the opening but is still downloaded:
it is measured apart, against the 32 KiB idle budget. Those chunks are listed
in `IDLE_IMPORTS` in `web/scripts/js-budget.mjs`; a test reads the sources and
fails when a preload at idle is not declared there, so a new one is not
forgotten.

Run it locally:

```sh
cd web
npm run build
npm run budget
```

Read the output like this:

```
  ...      the gzip size of each file loaded, largest first
76 files, 195323 bytes gzip (190.7 KiB) at opening
budget 204800 bytes (200.0 KiB), 9477 bytes (9.3 KiB) left

Fetched by the app once the first screen is idle (IDLE_IMPORTS):
  ...
1 files, 16594 bytes gzip (16.2 KiB) when idle
idle budget 32768 bytes (32.0 KiB), 16174 bytes (15.8 KiB) left
```

The `budget` and `idle budget` lines are the margins your change has to respect. To see what a change
costs, run the command on `main` and on your branch and compare the totals;
the largest files at the top of the list are the first place to look.
`npm run budget -- --limit <bytes>` (or `--idle-limit <bytes>`) tries another
limit (a `--limit 1024` run must fail, which shows the check is alive).

### Keeping new code out of the opening

- A new screen is a route: SvelteKit already loads each route lazily, so a
  new page under `src/routes` costs nothing at opening. Do not import a
  page's components from a layout or from the home page.
- A heavy library (a viewer, a highlighter, an editor) is loaded with
  `await import('...')` at the moment it is needed, not imported at the top
  of a file the layouts or the home page use. A component only one screen
  uses is imported by that screen's own files.
- A big dependency imported by a shared module (`src/lib/index.ts`, the
  shell, the API client) ends up in the opening for every screen: import it
  where it is used.
- Check the effect with `npm run budget` before you open the pull request,
  and write the new total in its description when the change touches the web.

If a feature cannot fit, raise it in the issue instead of raising the limit:
the budget is changed by a decision, not by a pull request that needs room.

## How fast the interface answers

A change that touches a screen must not make it slower to answer. `npm run measure` (in `web/`) drives a running Orrby with Chromium, the CPU slowed 4 times, and gives for ten key interactions the time to the first visible answer and the INP, at 1440 x 900 and on a phone; the header of `web/scripts/measure-interactions.mjs` explains the method and `web/scripts/measure-tree.mjs` makes the 10,000-file tree it needs. Put the numbers before and after in the pull request when a change touches one of those interactions.
