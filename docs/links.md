# Share links and drop links

A **share link** shows a file or a folder to anyone who has the link, without an account. A **drop link** lets anyone who has the link send files into one of your folders, without an account and without seeing what the folder holds. Both are made from the **Share** dialog of an item, need `write` on it and the permission "Create links", and are listed, changed and disabled from the same place.

A link of either kind may have a password. By default it has 8 characters at least, with an upper-case letter, a lower-case letter, a digit and a special character: anything that is neither a letter nor a digit, a space included. An administrator changes this rule in Administration > Security ([Password rules](teams.md#password-rules)). Accented letters count as upper-case or lower-case letters. The visitor types it once: that browser then keeps the link open for 24 hours, or until you change the password. Wrong passwords are limited in 15 minutes: 10 per address, 10 per network on one link (an IPv6 address counts as its whole /48), and 1000 per link from everywhere. So one person, even with many addresses of one home connection, cannot close the link to those who know the password; it would take a hundred networks at once.

Last checked: 2026-12-03, on the image built from `main` at 78a74148 (Docker, new database, Sam as the creator in a group that allows links, Alex as administrator), with `curl` on `/api/v1/public/<token>` and a small script for the owner's routes. Tried: a share link with and without a password, its download limit, the zip, the wrong and the right password, a drop link with a limit of files and of file size, the name "(2)", and the whole section "A link whose creator lost the right to share" through the API. The screens (**Shared**, the link window) are named after `web/messages/en.json` and were not opened in a browser for this check.

## Share links

Make one on a file or a folder. Its options:

- **Expires**: in 7 days by default; in 1 day, in 30 days, on a date, or never.
- **Password**: none by default. A visitor who has the link but not the password sees only that a password is asked; the list of the folder answers `401` until it is given.
- **Limit the number of downloads**: after this many downloads the link stops and answers "This link does not work any more." (the **Shared** page says "Limit reached"). Raise the limit to bring it back.

What the visitor sees: the name of the file or the folder, and for a folder its content (it cannot go above the shared folder). The page is `/s/<token>`; its data is at `/api/v1/public/<token>`. A file is downloaded by itself; a folder is downloaded as a zip named after it (`Projet.zip`). A link that does not exist, or has stopped, answers `404` `link_unavailable`, the same for both.

## Drop links

Make one on a folder. Its options:

- **Expiration**: 7 days by default; 1 day, 30 days, a date, or never.
- **Password**: none by default. With one, the visitor types it before sending.
- **Limit of files**: once the folder has received this many files through the link, the link stops.
- **Limit per file**: a larger file is refused before any byte is sent.

What the visitor sees: the folder's name, the limit per file, the number of files the link may still receive, and its expiration. Never the folder's content, nor what others sent. The number of files the link may still receive (`filesLeft`) is shown on purpose, as "N files left": it goes down by one each time anyone sends a file, so a visitor who reloads can tell that others sent files, and when; they learn neither what, nor how big (see the quota below). When the limit is reached, the link answers like any link that stopped, which tells the same. The visitor may type their name; it is kept with each file (80 characters at most) and shown to you, never written in the server's logs.

What arrives:

- each file lands in the folder. A name already used gets "name (2).ext": nothing is replaced;
- the files count in the quota of the space's owner, as if the owner had uploaded them, or in the quota of the team space when the folder is in one ([Quotas](teams.md#quotas)). A file that does not fit is refused at once (the visitor reads "does not fit"), and checked again when its last byte arrives. For a visitor, the room left in the quota is rounded down to 64 MiB before the comparison, so that the refusals do not tell the room to the byte (nor when others send files): with less than 64 MiB left, a link takes no file. The quota of signed-in users is not rounded;
- the list of the files a link received (who sent what, and when) is in the link's details, to its creator only. A file you deleted for good, or that you no longer see, stays in the list without its name.

When the link stops working: disabled, expired, at its limit of files, its folder in the trash, or its creator without `write` on the folder or without the permission "Create links". It stops at once, uploads in progress included: their next request is refused. The hourly cleanup deletes what was sent of them once the link is disabled, expired, deleted, or its creator lost the right to use it; at its limit of files or with its folder in the trash, the link may come back, so they stay for the usual 24 hours. A visitor whose last file was taken just as the link reached its limit of files is still told that this file arrived.

Limits that protect the server:

- 300 uploads accepted per link and per hour, 60 started per address and per link, 120 per address for all links (then the visitor waits, the answer says how long). For the 60 per link, an IPv6 address counts as its whole /48, which one home connection commonly holds. A refused upload counts for the address, never for the link: one visitor cannot close a link to the others by sending files it refuses;
- 10 uploads in progress at once per link: an 11th waits for one of them to end, or to sit idle for an hour;
- the uploads in progress of one link hold at most half of the disk's free space;
- an upload in progress holds its room (the disk, the owner's quota, a place under the limit of files) only while it is active: created, or receiving bytes, within the last hour. Idle longer, it holds nothing more, and when it continues it takes its room back first; if the room went to someone else meanwhile, it is refused before any byte is sent. An upload that received no byte in its first hour is deleted by the hourly cleanup; one that received some stays 24 hours, as for signed-in users. The uploads of signed-in users hold their room by the same rule (without the limits of a link listed above), and their file is checked against the quota again when its last byte arrives.

What a visitor's requests answer is cut to what a tus client needs: the server's own keys (the folder's, the space's, the creator's ids) never come back in a header. A name the folder refuses (a hidden name in a mounted space, a reserved one) reads as any invalid name, and a mounted space that is off line or gone reads as a link that does not work. A request that is malformed (a bad name, a missing length) counts nowhere; a refusal for room, quota or too many uploads counts in the address's 60 and 120, not in the link's 300.

A large file resumes where it stopped after a network cut or a restart of Orrby, as uploads of signed-in users do.

The link's address holds its token: anyone who has it may send files. The token is never written in the server's logs (`/public/[redacted]/...`).

## A link whose creator lost the right to share

A link is changed by the account that created it, from the **Shared** page or from the window of the item. That account may change the options of a link (expiration, password, limits of downloads, of files, of file size) only while it could create the link again now: its account is enabled, it has the permission "Create links", and it has write access to the item, which is not in the trash (and is a folder, for a drop link). This is `CanCreateNow` and `MayEditLink` in `internal/sharing/edit.go`, tested without a database in `TestCanCreateNow` and `TestMayEditLink`. The reason: an option changed by someone who may no longer share could make the link weaker (no password, a later end) while it keeps working for those who have it, and bring it back that way when the right returns.

When the creator has lost that right:

- `PATCH /api/v1/links/{id}` answers `403` `link_options_locked` ("You can no longer share this item. You can still turn this link off.") and writes nothing, whatever the option. A request whose fields are invalid answers `422` first. The right is read again in the transaction that writes, so a right lost while the password was being hashed still refuses the change (`TestLinkOptionsLockedRightLostWhileHashing`). The tests that the options stay as they were: `TestLinkOptionsLockedOutOfGroup` (the person left the group that allowed link creation), `TestLinkOptionsLockedLevelRead` (the level on the folder went down to read), `TestLinkOptionsLockedUnderInheritanceCut` and `TestLinkOptionsLockedItemInTrash`;
- the link JSON has `optionsLocked: true`. On the **Shared** page the row says "Its options can no longer be changed: you can only turn it off." The window of the link shows its fields read only, with the message "You can no longer share this item. You can still turn this link off.", and the buttons **Close** and **Disable**. **Disable** asks the same question as the button of the row ("Disable the link of “name”?"), then does the same;
- the link can still be disabled: by its creator (`POST /api/v1/links/{id}/disable`, which never depends on the right) and by an administrator (`POST /api/v1/admin/links/{id}/disable`). A disabled link cannot be enabled again. Orrby has no way to delete one link: it stays in the list as "Disabled". While the creator has lost the right to create links, or write access to a live item, the link is also "Suspended" (`Usable` in `internal/sharing/sharing.go`): visitors are refused, and the **Shared** page says "You may no longer share this item (write access, or the permission to create links). The link works again if you get it back.";
- an administrator cannot change the options of another person's link either: the route only reaches the links of the account that signs in.

When the right comes back (the person is put back in the group, the level goes back to write, the item leaves the trash), `optionsLocked` is false again and the options change as before: `TestLinkOptionsLockedOutOfGroup` checks it, and the same test checks that a link disabled in between stays disabled.

Changing your own password does not touch share links: see [Check your share links](accounts.md#check-your-share-links).

