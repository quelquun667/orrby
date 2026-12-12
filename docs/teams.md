# Teams

Last checked: 2026-12-11 for the copy into a drop folder; 2026-11-29 for the rest, on `main` at 2503570 (binary built by `make`, version v0.7.0-26-g2503570, on an instance set up with "For a team"): the screens of **Administration** were read one by one, and a group, a team space, a folder with its own permissions, a quota, a file type rule, both password rules, an API token and the deletion of an account were tried through the API and the drive. The update from 0.5.0 was last tried on 2026-11-26 ([From 0.5.0 to 0.6.0](upgrade.md#from-050-to-060)).

What Orrby offers to share a server between the people of a team: groups, team spaces, permissions per folder, quotas, file type rules, password rules, a journal, an overview and personal API tokens. Everything here is set by an administrator in **Administration**, except the permissions of a folder (whoever has full control of it) and the API tokens (each person, in **My account**). Administration opens on **Overview**, then **Users**, **Groups**, **Team spaces**, **Quotas and filtering**, **Security**, **Storage**, **Components**, **Journal** and **About**.

## Groups and team spaces

A **group** gathers people: give a permission or a quota to the group, and each member has it. In **Administration** > **Groups**, **New group** asks for a **Group name** (64 characters at most, not the same as another group's, capital letters or not), then you add its members, a quota and its "Create links" setting ([Share links and drop links](links.md)). Nothing is saved before **Save**. A group that comes from a company directory keeps its name and its members, and cannot be deleted from Orrby (Orrby answers `409 group_from_directory`: "A group of the directory keeps its name and members here."); its quota and its "Create links" setting can still be changed.

A **team space** is a space that belongs to no one: a space for a department (HR, accounting...) next to everyone's personal space. In **Administration** > **Team spaces**, an administrator creates it, names it (64 characters at most, no `/`, and not the name of another team space, capital letters or not), says who can open it and at what level (people and groups, with **Drop only**, **Read**, **Edit** or **Full control**, the levels of the next part), and gives it a quota. A team space with nobody in it says "Nobody yet: only administrators see it."

Groups also say who can use a component: in **Administration** > **Components**, a component that people use can be limited to chosen groups and people instead of everyone. A group counts as one entry of the list, whatever its members, and a group that is deleted leaves the lists it was in ([Who can use a component](addons.md#who-can-use-a-component)).

Deleting a team space asks you to type its name. It then disappears everywhere and counts in no quota, but it can be restored for 30 days, as it was (a restore is refused if another team space took the same name in between). After 30 days, Orrby erases it for good: its files, their earlier versions, the links to them and what components kept about them.

Administrators can open every team space and every mounted space with full control. A personal space is its owner's only: an administrator does not see into it.

## Permissions per folder

**Permissions…** in the menu of a file or a folder says who can reach it, people and groups, at one of four levels:

- **Drop only**: send files in, without seeing what is there; a copy into such a folder never shows a name already taken (it gives "name (2)" without asking, and **Replace** is refused; [Files: copy, cut and paste](files.md#drop-folders));
- **Read**: list, open and download (not send);
- **Edit**: also create, rename, move and delete;
- **Full control**: also change the permissions.

Permissions add up: a person gets the highest level among their own entries and those of their groups, on the item and on every folder above it. Nothing takes a level away, so **No access** is only what you see when nothing gives one. A click on a person shows the level they end up with, which entry gives it and from which folder.

A folder follows its parent's permissions until you untick **Follow the parent folder's permissions**. Orrby then asks what to keep: **Copy the inherited permissions** (each person and group keeps the highest level they had there, and you change them from that) or **Keep only its own permissions** (only what you give on this folder counts). Above it, nothing reaches it any more.

What is inside a folder you cannot open never shows: not in the listings, the search, Recent or links. The folder itself still shows in its parent, with its name, unless it is set to **Hide from people without access**: then its name leaves the listings and the search of those who cannot open it. Someone who may create files in the parent can still guess an exact name, by trying to use it.

Only someone with full control changes the permissions of a folder (Orrby answers anyone else `403 forbidden`, "You need full control to change the permissions."), and nothing changes before **Save** (leaving the page first asks what to do with the changes). In a personal space, permissions cannot be changed, by the owner or by anyone else: the owner who tries through the API gets the same `403 forbidden`, with the words "Permissions cannot be changed in a personal space." (anyone else cannot reach the folder at all: `404 not_found`). Share from a team space, or with a link.

## Quotas

**Administration** > **Quotas and filtering** sets:

- the **Default quota** of the server: **No default quota** unless you choose **Limit each person to** a number of GB;
- when to warn (**Alert at**): at 90 % of a quota, unless you choose another threshold (1 to 100 %);
- what happens when a quota is full (**When the quota is full**): **Block uploads** (the default: new files are refused, but the person can still read, download and delete) or **Only warn** (uploads go on, past the quota).

A person's quota is, in this order:

1. their own setting, a size or no limit at all (**Administration** > **Users**, **Quota of each person**: **Inherited**, **Limit** or **No limit**);
2. otherwise the quota of their groups: the most generous one (no limit, or the largest size). A group's quota is the default of each member, not a pool they share;
3. otherwise the server's default;
4. otherwise no quota.

A group, a person and a team space can also have their own threshold and their own full mode (**As the server** keeps the server's); otherwise they take the server's.

A **team space** has a quota of its own, set in **Administration** > **Team spaces**, and never takes the server's default: without one, it has no limit. A file sent to a team space counts in the space's quota, never in the quota of the person who sent it (a drop link into a team space too). A file of a mounted space counts in no quota. The trash counts, in a personal space as in a team space; the earlier versions kept by the Version history component do not.

A team space near its threshold, at its quota or past it says so at the top of its file list, for everyone who opens it: in **Block uploads** mode that new files are refused, in **Only warn** mode that uploads go on but an administrator should be told. Those who reach the whole space see the figures; those who reach only part of it are told in words, without the figures, which would give away the size of what they cannot see.

The **My quota** block of the Home page shows how much you use, where your quota comes from (your own setting, a group, the server's default, or no quota), and says when the threshold is reached, when uploads are refused, or when the quota is exceeded and uploads go on. The block is shown by default in the "Team" home template, hidden in the "Personal" one ("Customize" adds it). In a team space close to its quota or past it, the explorer shows the same warning.

## File type rules

The same tab, **File type filtering**, refuses kinds of files. A rule has an **Action** (**Deny** or **Allow**), a **Kind of rule** (**Extension**, such as `exe` or `tar.gz` without the dot, or **MIME type**, such as `application/pdf` or a family such as `video/*`), a **Pattern** and a place (**Where**). The type is found from the name, never from the content. The place is:

- **Whole server**: the rule applies everywhere, mounted spaces included, administrators too;
- **Group** *name*: it applies in the personal spaces of its members;
- **Space** *name*: it applies to whoever uploads in that team space.

A **Deny** of a group or a team space always refuses. A **Deny** of the server refuses too, unless the group or the team space has an **Allow** for **exactly** the same extension or type: a team space for video editing can take the `mov` files that the server refuses. In a mounted space, only the server's rules count.

A refused file is refused before any byte is sent, when it is uploaded, replaced, renamed, dropped through a link or written through the drive (the drive answers `415 Unsupported Media Type`), and the upload panel says "{name} was not sent: this type of file is not allowed here." A new rule does not touch the files already there.

## Password rules

**Administration** > **Security** sets two rules: one for the passwords of accounts, one for the passwords of share and drop links. Each says its **Minimum length** (8 to 128 characters) and which kinds of characters it needs: an upper-case letter, a lower-case letter, a digit, a special character (anything that is neither a letter nor a digit, a space included). By default, as before 0.6: 10 characters and no kind required for accounts, 8 characters with the four kinds for links.

Each rule can also ask for at least 1 to 4 kinds out of the four (**Kinds of character at least**; "At least 3 kinds out of 4" is the complexity rule of a Windows domain); this adds to the kinds required one by one. When the LDAP component is added, the case **Follow the directory's rule** makes the rule of local accounts the domain's: its minimum length (bounded to 8 to 128) and, when the domain asks for complexity, at least 3 kinds out of 4. The rule shown is then read-only, with the date it was read, and is updated at every sync; each change goes to the **Journal** (area `directory`). The passwords of directory accounts are judged by the directory itself, and the rule of links never follows it.

A rule applies when a password is set or changed. A password made before the rule is still accepted: when the option "Ask for a change of a password outside the rule" is on (the default), signing in with it marks it, a band at the top of every page says "Your password no longer follows the rules of this server." with a **Change it** button (it can be closed until the next sign-in), **My account** > **Password** says it too, and administrators see who is asked in **Users**. Nobody is locked out.

Anyone changes their own password from **My account** > **Password**, with the current one; every other session and every API token of the account then stop working, and the session that made the change goes on with a new cookie. Share links stay active; [My account lists the recent ones to check](accounts.md#check-your-share-links). An administrator changes their own password there too, not from **Users**. A session that types a wrong current password five times in 15 minutes is signed out (the fifth try answers `401`, "Too many wrong passwords: this session is closed, sign in again."), so that a stolen session cannot lock its owner out. Past 50 wrong passwords in an hour on one account, from any session, Orrby answers `429` ("Wait an hour, or ask an administrator to reset your password.").

## Sharing a calendar or a list

Since 1.9.0 each person can own several calendars and several lists of reminders ([Calendar](addons.md#calendar), [Reminders](addons.md#reminders)) and share each with accounts and groups, **to read** or **to edit**. Sharing is the owner's own act: an administrator cannot see or change what someone shares, and has no other right on a calendar than anyone. A person only needs the component to be open to them ([Who can use a component](addons.md#who-can-use-a-component)): a component closed to someone shows them nothing, shared or not.

- **Who can be chosen:** the share window looks people and groups up through `GET /api/v1/principals` (20 at most, groups first, active accounts only). It is open to an administrator, to a person with "Full control" on a folder, and, since 1.9.0, to a person who may use Calendar or Reminders (a component added, running, and open to them). Anyone else gets `403 forbidden`, "You cannot pick people." A token never reads it. Because it is open to everyone who has Calendar or Reminders, any of them can list the names of the accounts and groups by searching one prefix after the other: name your groups knowing that (owner's decision, 2026-12-12).
- **The count of people:** the window says "N people have access" **only to an administrator**; for anyone else the number is not given and `GET …/shares/preview` answers 404 like an unknown route. Otherwise the size of a group, or the membership of an account in a group, could be learned by comparing two counts.
- **A group or an account that is deleted** leaves the shares that name it at the same moment. A group created later that gets the same number inherits nothing.
- **The journal** writes one line `share.update` for each change of a share (who was added, changed or removed, with the level) and one line `share.forget` when a calendar or a list that was shared is deleted: the area is **share**.
- **Deleting an account** whose owner shares calendars or lists: the Users page says "{name} shares {n} calendars or lists with {p} people: they will be deleted for them too." before it asks to confirm. The same count is `GET /api/v1/admin/users/{id}/shares` (`{"objects": 3, "people": 5}`, administrators only, never an API token).
- **API tokens** never read or change who shares what: the routes `…/shares`, `…/shares/preview` and `…/export` answer `403 token_not_allowed` to any token, even one that can write.

## Journal

**Administration** > **Journal** tells who did what, for administrators only: sign-ins (and failed ones), sign-outs, password changes, two-step sign-in turned on or off; accounts, groups and team spaces created, changed, disabled, enabled or deleted, and their quotas; permissions of folders and team spaces; links made, changed or disabled; API tokens made or revoked; settings and file type rules; storage, mounted spaces and components; and the uploads refused, with the reason (quota or file type). Reading and writing files are not in it, and neither are passwords, secrets or contents. A line is never changed. The filters are **Person**, **Kind of action**, **Space**, **From** and **To**. The shares of calendars and lists (1.9.0) have their own area, **share**: `share.update` and `share.forget`, without any content of the calendar.

A change of who can use a component writes one line for each change, action `addon.access`, before and after: the mode (everyone, or chosen groups and people), then each group, then each person, named by their name. A save that changes nothing writes nothing, and deleting an account or a group writes its own line only (checked on 2026-12-07 on a binary of the source of this change, from `GET /api/v1/admin/audit?action=addon.access`: for example `{"kind":"group","group":"Accounting","old":null,"new":"allowed"}`).

Deleting an account writes two lines: "{admin} started deleting the account {name}", then "{admin} deleted the account {name}" once it is done. While a deletion runs, a change that would touch that account, or the account of the administrator who deletes, is refused with `409 user_deletion_running` ("This account, or yours, is being deleted. Try again once the deletion is done."): try again a moment later.

Lines are kept 180 days, unless you choose between 30 and 3,650 days (**Retention**, **Keep the journal for** a number of days); older lines are deleted every hour. A longer retention applies at once. A shorter one takes effect only 7 days later, and until then the old one stays: someone who took over an administrator account cannot erase the traces at once.

**Export as CSV** downloads the journal (100,000 lines at most). It opens safely in a spreadsheet: every field is quoted, and a field that starts with `=`, `+`, `-`, `@`, a tab or a carriage return gets an apostrophe in front, so that it is never read as a formula.

## Overview

**Administration** opens on the **Overview** of the server:

- the disk: its size, the free room and what was added in 30 days (the size and the free room are unknown with S3), and how the room splits between personal spaces, team spaces, and versions and trash;
- who takes the most room: the 10 people and the 10 groups (a group adds up the personal spaces of its members);
- what to watch: the people and team spaces past their alert threshold, full or past their quota, and what the storage check found;
- the uploads refused in 30 days, by quota and by file type;
- the team spaces.

## API tokens

**My account** > **API tokens** makes a token for a script or for the drive ([Mount Orrby as a drive](webdav.md)):

- **Read only** (it reads, lists and downloads) or **Read and write**;
- ending in 30, 90 (the default), 180 days or 1 year; a token never lasts forever;
- shown once, when it is made: copy it then. Orrby keeps only its SHA-256.

Making a token asks [for your password again](accounts.md#confirm-it-is-you) (and your code, with two-step sign-in) when you signed in or confirmed more than 10 minutes ago.

A token starts with `orrby_`. Send it as `Authorization: Bearer orrby_...` to the API, or as the password with your username on the drive's address (only there):

```sh
curl -H "Authorization: Bearer orrby_..." https://<your Orrby>/api/v1/spaces
```

A token acts as you, on the files you can reach, but it is never an administrator, even for an administrator's account, and some things it can never do: Administration, your account (password, two-step sign-in, tokens), making or changing a link (it can disable one), and reading or changing permissions. Orrby answers those with `403 token_not_allowed`.

Every token of an account is revoked when its owner changes their password, when an administrator resets it, and when an administrator disables the account. Administrators see and revoke everyone's tokens in **Administration** > **Security**. An account has 50 active tokens at most; a revoked or ended token stays listed 30 days, with the last time it was used.

## Import Windows rights

The component **Import Windows rights** brings the folder permissions of a Windows share into a team space or a mounted space. The steps, the preview and what is never imported are in [Import the rights of a Windows share](windows-rights.md).
