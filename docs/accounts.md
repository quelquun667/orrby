# Accounts and sign-in

Last checked: 2026-12-03, on the image built from `main` at 78a74148 (Docker, schema 37, on a new database, Alex as administrator, Sam as a user), by the API with `curl` and a small script that computes the 6-digit codes. Tried: turning two-step sign-in on (and that it signs out the other sessions), signing in with a code and with a recovery code, new recovery codes, `orrby 2fa reset`, the pause after wrong codes, changing a password, and all of [Confirm it is you](#confirm-it-is-you) except the provider (single sign-on) part, which is read from the code and the tests only (no provider here). Not tried: the window in a browser, **Turn off** with a code, the restore of an old backup. `orrby admin reset-password` and `orrby secrets reset --yes` answered "not available" on this build (a defect since 0.7.0, fixed by #378); they were then tried on a binary built with that fix: the temporary password signs in and the old one is refused, an unknown name changes nothing, and the secrets reset takes its copy of the database first.

## Two-step sign-in

With two-step sign-in, Orrby asks for a 6-digit code from an app on your
phone after your password. Someone who learns your password still cannot
sign in. Any authenticator app works: Google Authenticator, Microsoft
Authenticator, Aegis, 2FAS, a password manager that shows codes...

Each person turns it on for their own account. An administrator cannot
turn it on for someone else, and never sees the key behind the codes.

### Turn it on

1. Open the menu with your name (bottom left, or the top bar on a phone),
   then **My account**.
2. Under **Two-step sign-in**, choose **Turn on** and enter your password.
3. Scan the QR code with the app on your phone. If you cannot scan it, type
   the key shown under it into the app.
4. Enter the 6-digit code the app shows, then **Turn on**.
5. Orrby shows **10 recovery codes**. Copy them or write them down, and keep
   them somewhere safe, away from your phone: they are shown only this once.

Turning it on signs out your other sessions (other browsers, other devices).
The session you are using stays open.

### Sign in

1. Enter your username and password as usual.
2. Enter the 6-digit code the app shows now. A code works once, and only
   for about a minute and a half around the time it is shown: check that
   your phone's clock is set automatically.

If you lost your phone, enter one of your recovery codes instead of the
6-digit code. Each recovery code works once.

After 5 wrong codes, Orrby asks for the password again. After more wrong
codes (5 in 15 minutes, 20 in a day), the code step pauses for a while. A
browser or network you completed a sign-in from in the last 60 days keeps
its own count, so wrong codes typed elsewhere do not lock you out of it.

### New recovery codes

**My account** > **Make new recovery codes**, then your password and a code
from the app (or one of your recovery codes): Orrby shows 10 new codes, and
the old ones stop working. The page says how many
unused codes you have left.

### Turn it off

**My account** > **Turn off**, then your password and a code from the app
(or a recovery code). Your other sessions are signed out.

### Lost phone and recovery codes

An administrator removes your two-step sign-in: **Administration** >
**Users**, the phone button on your row (**Remove two-step sign-in**), then
**Save**. All your sessions end; you sign in with your password, and can
turn it on again from **My account**.

When the person who lost their phone is the last administrator, run this
command on the server:

```sh
docker exec orrby orrby 2fa reset <username>
```

Without Docker, run `orrby 2fa reset <username>` as the user Orrby runs as
(or as root), with the same `ORRBY_DATA_DIR`. Orrby must be running: the
command asks it through its local socket (`<data>/run/orrby.sock`).

### Locked out: a temporary password

When no administrator can sign in any more (password forgotten, the
directory or the single sign-on down), give a local account a temporary
password from the server:

```sh
docker exec orrby orrby admin reset-password <username>
```

The command prints the temporary password once; the person changes it at
their next sign-in. Their sessions, API tokens and known places end. An
account an administrator disabled is refused ("Nothing was changed"):
add `--enable` to enable it again with the temporary password
(`orrby admin reset-password --enable <username>`). It works for local
accounts only: a directory or single sign-on account changes its password
in the directory or at the provider. Like `2fa reset`, it only runs on the
server, through the local socket, with Orrby running.

Orrby always keeps at least one local administrator with a password (the
rescue administrator): it cannot be disabled, demoted, deleted or linked to
the directory, so it can sign in when the directory does not answer.

### `secret.key` lost: reset the secrets

Without `secret.key` and with no copy of it, the saved secrets (S3 keys,
the directory's service account, the single sign-on secret) cannot be read.
Administration > Storage can reset them; when that page cannot be reached,
from the server:

```sh
docker exec -it orrby orrby secrets reset
```

It asks you to type `reset` (or add `--yes` without a terminal), copies the
database to `<data>/backups/` first, then erases every secret and makes a
new key. Enter the secrets again in Administration afterwards.

### The key and `secret.key`

The key behind your codes is kept encrypted with `secret.key` (see
[Back up and restore](backup-restore.md)). If `secret.key` is lost, or an
administrator resets the secrets vault, the app's codes can no longer be
checked: sign in with a recovery code, then turn two-step sign-in off from
**My account**. Turning it on again needs the vault to work: while it is
locked (the key is missing or is not the right one), Orrby answers that the
vault is locked. Put the right `secret.key` back, or, with no copy of it,
reset the vault first (**Administration** > **Storage**; the reset lists the
two-step keys it erases). Then turn two-step sign-in on again and scan the
new QR code: the old key of the app is gone and cannot be typed in again.
Without recovery codes, an administrator removes it as above.

### After restoring an older backup

A restore brings back the two-step sign-in of the day of the backup. Recovery
codes replaced since then become valid again, and two-step sign-in turned off
since then is on again. After a restore, ask the people who use it to
generate new recovery codes (**My account** > **Two-step sign-in** >
**Make new recovery codes**), which cancels the old ones, and turn it off and on
again for anyone who had turned it off on purpose.

## The password of an account

Wherever an account's password is set (the setup wizard, a new user and a reset on the **Users** page, a change in **My account**), it follows the [password rules](teams.md#password-rules) of the accounts, and Orrby also refuses:

- a password that contains the username, in upper or lower case: "The password must not contain the username." A username of 3 characters counts like any other (as in Active Directory): the account `eve` cannot have `never-forever-42`, which holds "eve", (a username has at least 3 characters);
- a password with fewer than 5 different characters (`aaaaaaaaaa`, `abababababab`): "Use at least 5 different characters.";
- one of the most used passwords, compared in lower case (`azertyuiop`, `motdepasse`, `1234567890`): "This password is one of the most used. Choose another one."

The three refusals look at the password as you see it: spaces at either end and invisible characters (zero-width spaces and joiners, the byte order mark and the like: the Unicode "format" characters) do not count, so `azertyuiop ` and `azerty` + an invisible character + `uiop` are refused as `azertyuiop` is. The password saved is still the one you typed.

The list of the most used passwords holds only passwords of 8 characters or more (a shorter one is already refused by the length rule): the entries of 8 characters or more of the 100,000 most used passwords published by the UK's National Cyber Security Centre (from SecLists) and of the 20,000 most used French passwords (Richelieu): 48,540 passwords, built into Orrby, so nothing is sent anywhere to check a password. `NOTICE.md` gives the sources, their licenses and how to build the list again. The browser checks the first two refusals as you type; the list is checked by the server when you save.

A password already set keeps working: Orrby does not ask anyone to change a password because of these refusals, and does not mark it at sign-in. Share link passwords keep their own rule. Tests: `TestCheckAccountPassword`, `TestAccountPasswordSetupRefusesWeak`, `TestAccountPasswordAdminRefusesWeak`, `TestAccountPasswordOwnChangeRefusesWeak` and `TestAccountPasswordAlreadySetKeepsWorking`.

## Change your password

**My account** > **Password**: type the current password, then the new one twice. Your other sessions and all your API tokens stop working; the session you are using goes on ([Password rules](teams.md#password-rules) says what a password needs). The change counts as a confirmation for this session: see [Confirm it is you](#confirm-it-is-you).

### Check your share links

Changing your password does not turn off your [share links](links.md). A link someone else created with your session stays active, so Orrby shows you what to check. Right after the change, **My account** shows a box titled "Check your share links":

- It lists the links this account created in the last 30 days (a link made exactly 30 days ago is still listed), the newest first. Each line gives the name of the item, "Created on" and the date, and the state of the link (for example "Active", "Expired", "Disabled" or "Suspended"). Disabled links are listed too.
- The name leads to the **Shared** page, scrolled to that link. Disable it there if you do not know it: the question "Disable the link of “name”?", then **Disable**. A disabled link cannot be enabled again.
- The list reads at most 20 pages of 100 links. If there are more, the box says "This list stops at the most recent links: there are more. Check them all in Shared." with a button **Open Shared**.
- If the links cannot be read, the box says "Your links could not be loaded. Check them in Shared." and leads to the same page.
- With no link made in the last 30 days, there is no box.

The box appears on the page you changed the password on, once the change is done. Open **Shared** to see all your links at any time. Tests: `TestOwnPasswordChangeKeepsLinks` (the links stay active after the change), `recent.test.ts` (the 30 days, both edges) and `recent-links.dom.test.ts` (the box).

## Export and import your data

**My account** > **My data** exports everything you own in one archive (with a passphrase if you want) and brings it back: see [Export and import your data](export-import.md).

The archive keeps the part of a component that an administrator closed to you ([Who can use a component](addons.md#who-can-use-a-component)): you can still take that data out. An import does not fill a closed component: its part of the archive is answered `not_added`, as for a component that is not there, and the other parts go on (checked on 2026-12-07 with `curl` on a binary of the source of this change: Notes closed to the person, the archive imported back with `POST /api/v1/account/import`, `notes` `not_added`, the calendar and the reminders imported).

### Calendars and lists in your data

Since 1.9.0 you can own several calendars and several lists of reminders and share them with other people. Your archive holds each calendar and list you own, one file each, and **not** the ones shared with you ([what is inside](export-import.md#what-is-inside)). If your account is deleted, what you shared is deleted with it, and the people it was shared with lose it: an administrator is warned of how many calendars and lists, and how many people, before confirming ([Sharing a calendar or a list](teams.md#sharing-a-calendar-or-a-list)). Export your calendars first if you want to keep them.

## Confirm it is you

Some actions are sensitive: they make a way in that outlives your session, or change who can sign in. When the last sign-in or confirmation of your session is **more than 10 minutes old**, Orrby asks you again for your password before doing one of them (and for a code of two-step sign-in, if it is on). So someone who finds a browser you left open cannot make a token or change an account in it. The window is 10 minutes from the sign-in or the confirmation (the 10 minutes included): doing things in between does not make it longer.

### Which actions ask

Reading never asks. These actions do (`needsConfirm` and `addonNeedsConfirm` in `internal/api/confirm.go`):

- creating an API token (**My account** > **API tokens**): `POST /account/tokens`;
- every change under **Administration** > **Users** (an account, its role, its quota, its groups) and under **Administration** > **Directory** (link, rename, apply a held sync, ignore): `/admin/users` and `/admin/directory`, every write. Only an administrator reaches them; anyone else gets the usual refusal;
- the settings of the directory component (`ldap`) and of the single sign-on component (`sso`): `PUT /admin/addons/{id}/settings`, and the two credentials Orrby uses with them, the directory's password (`PUT /addons/ldap/password`) and the provider's client secret (`PUT /addons/sso/secret`). The settings of the other components do not ask;
- resetting the secrets vault (`POST /admin/storage/vault/reset`) and changing the S3 keys (`PUT /admin/storage/s3/keys`);
- erasing the data of a component (**Administration** > **Components**: **Remove** with **Erase the data**, or **Erase the data** of a removed component): `POST /admin/addons/apply` when one of its changes has `"data": "erase"`. The whole save is refused before the copy of the database and before anything changes (`addonChangesErase` in `internal/api/addons_admin.go`; `TestApplyAddonsEraseAsksAConfirmation`, `TestAdminApplyEraseAsksAConfirmation`). Adding a component and removing it with its data kept do not ask: adding it again brings everything back. `orrby uninstall --erase`, run on the server, does not ask either.

The test `TestConfirmCoversTheRouter` walks every write of the router under `/admin`, `/account` and `/auth`, and requires either this guard or a written reason. The reasons: turning two-step sign-in on or off, new recovery codes, the password, linking or unlinking single sign-on already ask the password themselves; sign-in, sign-out and the confirmation cannot ask it; revoking a token or a session only removes an access; the other administration screens (groups, spaces, mounts, quotas, file types, settings, password rules) are not guarded. `orrby admin` and `orrby addon` run on the server, without a session, and never ask.

### What counts as a confirmation

- a sign-in with the password (and the code, when it is asked);
- a sign-in through single sign-on, when you also typed the code of two-step sign-in in Orrby, or when the provider says it signed you in less than 10 minutes ago (its `auth_time`). A sign-in the provider did silently, because it remembered you, proves nothing: that session starts unconfirmed (`TestSilentSSOSignInDoesNotConfirm`, `TestSSOSignInConfirmedAt`);
- changing your password, and turning two-step sign-in off, in the session that did it;
- turning two-step sign-in on, only when you typed your password for it in the same session less than 10 minutes before (`TestSetupConfirmedAt`, `TestLateEnableDoesNotConfirm`);
- the window below.

A session that was already open when Orrby was updated to this version counts as unconfirmed.

### What you see

The window **Confirm it is you** opens over the screen: "This action is sensitive: for your safety, Orrby asks for your password again when your last sign-in is more than 10 minutes old." Type your **Password** (a directory account types its directory password) and, with two-step sign-in on, the **Verification code (app or recovery code)**, then **Confirm**. The action you asked for goes on by itself: Orrby sends the same request again, nothing is typed twice, and nothing was changed before. **Cancel** closes the window and shows "Confirmation cancelled: nothing was changed."

The window says "Wrong password." or "Wrong code.". Wrong passwords count with the others of the session: 5 wrong ones in 15 minutes sign the session out (`401`), and wrong codes use the same 5 tries (`TestConfirmWrongCodesCloseTheSession`). Then sign in again.

### Accounts without a password: confirm at the provider

An account without a password in Orrby (one the single sign-on created) cannot type one. The same goes for an account linked to the provider when an administrator turned on [Linked accounts without a password](sso.md#linked-accounts-without-a-password) (`TestConfirmMethodFollowsTheSignIn`); the rescue administrator keeps its password. Its window reads "...asks you to sign in again with *provider*..." and has the button **Continue with** the provider's name. With two-step sign-in on, it asks the code first (a wrong code counts as above), then sends you to the provider with `prompt=login` and `max_age=0`: the provider asks you to sign in again, even if you are signed in there. A sign-in older than 10 minutes at the provider does not count.

The provider brings you back to the same page. The page is **reloaded** (the window warns: "The page will reload: changes you have not saved will be lost."), and the action does **not** go on by itself: a message says "Identity confirmed for 10 minutes: do the action again." Do it again. The confirmation must end in the same session, with the account enabled and its password unchanged, and the person who signs in at the provider must be the one linked to the account. When it fails, the message tells why (for example "The confirmation failed: the provider signed in another identity than the one linked to your account.") and the journal keeps a refusal with a reason such as "confirmation refused, another identity signed in". A provider that ignores `max_age` and sends no `auth_time` is accepted on its page alone, and Orrby's log says "sso confirm: the token has no auth_time, the fresh sign-in is not checked" (the same as for [linking](sso.md#link-your-account-to-sso)).

### For a script or a client of the API

An API token never confirms, and never reaches these routes at all: they are refused with `403` `token_not_allowed` ("An API token cannot be used here."; tried on `POST /account/tokens`, `POST /admin/groups` and `PATCH /admin/users/{id}`). The guard has its own lock behind that (`TestConfirmRefusesAToken`). A session's request that needs a confirmation it does not have gets `403` `confirm_required` and writes nothing. The body tells how to confirm:

```json
{"error": {"code": "confirm_required", "message": "Confirm it is you to do this.",
           "confirm": {"method": "password", "needsCode": false}}}
```

- `method: "password"`: `POST /api/v1/auth/confirm` with `{"password": "...", "code": "..."}` (`code` only when `needsCode` is true). `204`: the session is confirmed for 10 minutes; send the refused request again. Refusals: `403 wrong_password`, `403 invalid_code`, `429`, `503`, `401` when the session ended.
- `method: "sso"`: `POST /api/v1/auth/confirm/sso` with `{"return": "/some/page", "code": "..."}`; `return` is a page of Orrby, never another site. The answer is `{"url": "..."}`: the provider's page. The browser comes back to `return` with `?confirm=ok` (or another value that tells why it failed). A call of the wrong kind gets `403 confirm_by_sso` or `403 confirm_by_password`.
- `GET /api/v1/auth/me` has `confirm: {method, needsCode, until}`: `until` is the end of the current confirmation (ISO date), or `null` when there is none. It is a hint: the `403` decides.

### What it does not do

A session someone steals within 10 minutes after you confirmed passes the same actions: the window shortens the time, it does not remove it.
