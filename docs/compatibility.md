# Compatibility

Last checked: 2026-11-29, against `main` at 9ce2cfe (schema 36). The tests named below were run that day and pass; the update, the roll back and the refusal of a newer database were tried on images (see [Upgrade and roll back](upgrade.md)). The parts held by review only are listed at the end.

Last checked: 2026-12-11 for the commands of the list below that 1.8.0 adds or names (`orrby admin reset-address`, `orrby backup` with `--no-passphrase` and `check`): against the pull request #106 at 02706e83 (schema 40). The fixed list of the API routes (`internal/api/testdata/api-v1.txt`) only gains routes and fields in that pull request, and 1.8.0 adds no migration. The rest of the page was not run again.

From 1.0, an update of Orrby never breaks your data, your scripts, your setup or the links you have sent. This page says what is kept from one version to the next, what is not, and which tests hold the promise.

## What is kept

### Your database

- Every 1.x version opens and updates the database of any older 1.x version, and of any version since 0.1.0. You can skip versions: Orrby runs the migrations it has not run yet, in order, at start.
- Migrations only add: tables, columns, indexes, triggers, and rows (a new column may be filled from the data already there). They never drop, rename or overwrite a table, a column, an index or rows. The migrations of the components follow the same rule.
- A migration that a version has shipped never changes afterwards: a fix goes into a new migration.
- Before it migrates its schema, Orrby copies the database to `backups/` in the data folder (`orrby-<old schema>-to-<new schema>-<date>.db`). An update that does not change the schema takes no copy.
- The same holds for the components: before a component already added migrates its tables at start, Orrby copies the database once per update (`orrby-before-component-update-<date>.db`, the newest three kept). When a migration fails, the next starts of the same version take no other copy until the update succeeds: they reuse that one, which holds every component as it was before the update, and never remove it before then. Another version that starts in between (a newer one, or the older one started again without putting the copy back) ends that update, and the next one takes a new copy; a component removed during the update no longer holds it open. When the core migrates at the same start, the components use the core's copy instead of taking a second one. Without that copy (no space left, a folder it cannot write), the component is not migrated and stays in error with the reason (Administration, Components); the others start. Adding a component from Administration or with `orrby install` copies the database first too (`orrby-before-addons-<date>.db`), and its migrations run after that copy; while an update of the components has not finished, adding a component installed earlier joins that update and reuses its copy. A component added for the first time takes no copy of its own.
- An older Orrby refuses a database from a newer one and changes nothing (exit code 1, `database schema N comes from a newer version of Orrby`).

Proof: `TestV02MigrationFrom010` (`internal/db/v02schema_test.go`) migrates a database of 0.1.0 (schema 14) with its files to the latest schema in one run; each later step has a test of its own (`TestV02bMigrationFrom019`, `TestHistoryUpgradeFrom020`, `TestTasksUpgradeFrom27`, `TestShareLinksUpgradeFrom29`, `TestDirectoryUpgradeFrom33`, `TestIdentityNameUpgradeFrom34`). `TestMigrateCopiesBeforeApplying`, `TestMigrateKeepsTheLastThreeCopies` and `TestMigrateRefusesANewerSchema` (`internal/db/migrate_test.go`) hold the copy, its count and the refusal. For the components, the tests of `internal/addonhost/update_copy_test.go`, `update_chain_test.go` and `update_chain_life_test.go` hold the copy at start, the one copy reused until a failed update succeeds (one for all of them, holding the older schema), the new copy after another version started, the update a removed component no longer holds open, the core's copy used at the same start, the refusal without a copy, and the copy that `orrby install` and Administration take.

### The API

Everything under `/api/v1`, the routes of the components (`/api/v1/addons/<id>/...`) included, only adds:

- a field is never removed or renamed, and never changes its JSON type (a number stays a number, a field that is never `null` does not become `null`, a field always sent does not become optional);
- a route is never removed;
- the error code of a case never changes (the body of an error is always `{"error": {"code": "...", "message": "..."}}`).

One thing depends on a setting: `GET /api/v1/auth/me` lists only the components the account may use ([Who can use a component](addons.md#who-can-use-a-component)), and the routes of a component answer `404` `addon_not_found` to an account left out, as for a component that is not added. While every component is on **Everyone**, the default after an update, no answer changes, byte for byte, except the two fields that `GET /api/v1/admin/addons` gains (`audience` and `access`): those are additions.

New fields, new routes, new error codes for new cases and new values of an existing field can come in any 1.x version. A change that would break a client waits for an `/api/v2`, and `/api/v1` stays served at least until the next major version.

What this asks of a client:

- ignore the fields you do not know;
- send only the fields of the version you talk to: Orrby refuses a request body with a field it does not know (`400 bad_request`), so a request that uses a field added in 1.3 needs Orrby 1.3 or later;
- treat an error code you do not know by its HTTP status.

### Your links

A share or drop link keeps its address, `/s/<token>`, from one 1.x version to the next: a link you sent before an update opens the same file or folder after it, until it expires, reaches its limit, or is turned off or deleted. The visitor's routes behind it (`/api/v1/public/<token>/...`) are kept like the rest of `/api/v1`.

### Settings, variables, commands and the Compose file

The same rule, only add, holds for:

- the settings of the components (the JSON of Administration > Components, and of `orrby install <name> --config <file>`): a setting is never removed or renamed, and an older settings file keeps working;
- the variables `ORRBY_*` of [configuration.md](configuration.md): a variable keeps its name, its meaning and its default;
- the commands `orrby list`, `orrby install`, `orrby uninstall`, `orrby 2fa reset`, `orrby admin reset-password`, `orrby admin reset-address`, `orrby secrets reset` and `orrby backup` (with `--out`, `--in`, `--passphrase-file`, `--no-passphrase` and `check`): their names, options and exit codes;
- the Compose files of `deploy/`: the services `orrby` and `orrby-tools`, the container name `orrby`, and the volumes `data` (`orrby_data`) and `tools-secret` keep their names, so your `docker-compose.override.yml` and your data volume keep working.

## Going back to an older version

Only by putting back the copy of the database that the update took, as in [Upgrade and roll back](upgrade.md#roll-back). An older Orrby refuses the newer database, and what was done since the update is lost.

Which copy: the one dated just before the update. When the update migrated the core's schema, it is `orrby-<old schema>-to-<new schema>-<date>.db`; when it migrated only components (the core's schema did not change), it is `orrby-before-component-update-<date>.db`, the only one that update took, even after starts that failed (their errors name it); for a component migrated by adding it again, `orrby-before-addons-<date>.db`. When it did both, put back the core's copy: the components took none of their own at that start, and their errors name the core's. The copy the components' errors name always takes you back to the version that ran just before; the older copies stay in `backups/` for a while (the newest three of each kind). A copy removed by hand is replaced at the next start by a copy of the database as it is then, which the older version refuses for the components that did migrate. Without the right copy, the older version starts but keeps the updated components in error (`schema version N is newer than this build's N-1`).

## What is not kept

- The format of the logs: their messages and fields can change in any version. Search the logs, but do not build on their exact wording.
- The HTML of the web app.

## The tests that hold the promise

- `TestMigrationsOnlyAdd` (`internal/db/migrate_test.go`) fails on `DROP`, `DELETE`, a rename and the like in the Up section of a migration of the core. `addon.Validate` refuses `DROP COLUMN`, and `DROP TABLE` but of a scratch table the same file made, in the migrations of a component (see [CONTRIBUTING.md](../CONTRIBUTING.md#the-manifest)). Neither sees an `UPDATE` that overwrites a column: the review looks for that one.
- `TestMigrationsNeverChange` (`internal/db/released_migrations_test.go`) keeps the SHA-256 of every migration of the core and of the shipped components in `internal/db/testdata/migrations.sha256`. It fails when one changes or is removed, and when a new one is not listed yet: list it with

  ```bash
  go test ./internal/db -run TestMigrationsNeverChange -update
  ```

  which adds the new files and never rewrites a line already there. A migration no release has shipped yet may still be fixed: change its line by hand, in the same pull request.
- `TestAPIV1Compat` (`internal/api/compat_v1_test.go`) keeps the shapes of `/api/v1` in `internal/api/testdata/api-v1.txt`, one fact per line: each route, each JSON field of each request and response with its type, the keys of the answers written as maps, and each error code. A line that disappears fails the test; a new one passes, and is recorded with

  ```bash
  go test ./internal/api -run TestAPIV1Compat -update
  ```

  The shapes come from the Go types that `apiV1Routes` (in the same file) lists for each route; `TestAPIV1RoutesAreListed` fails when a route is missing from that list. The test sees the routes of the core, and the routes of the components only as `/api/v1/addons/{id}/*`: their own fields are kept by review.
- `TestLinkAddressesKept` (`internal/api/compat_links_test.go`) keeps a token of the 1.0 form (22 characters) and the key 1.0 stores for it, written once and never recomputed: the link must still open with that token, at `/api/v1/public/<token>` and on the page `/s/<token>`. It fails when the form of the token or the stored key changes.

## What no test holds

These promises are kept by review of each pull request, not by a test. If one breaks, nothing fails:

- The settings of the components and the older settings files that keep working. The tests of each component read its own settings, but none freezes the list of names.
- The names, the meaning and the defaults of the `ORRBY_*` variables. The tests of `internal/config` check each variable, but they would follow a rename.
- The names, options and exit codes of the `orrby` commands. `internal/control` tests them as they are today, and would follow a change made on purpose.
- The Compose files of `deploy/`: the services, the container name and the volumes. No test reads them.
- That `/api/v1` stays served until the next major version, and the rule that a field only grows (a value that is new in an existing field): `TestAPIV1Compat` sees types and names, not values.
