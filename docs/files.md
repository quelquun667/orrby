# Files: copy, cut and paste

Last checked: 2026-12-11, on the binary built from the `feat/copy` branch (Chromium in French and in English, a personal space, a team space, a mounted space and an S3 space on MinIO; a copy of 2,500 files and 72 MiB, cut and restarted halfway). The screens are named after `web/messages/en.json`.

In the explorer, **Copy**, **Cut** and **Paste** work on files and folders the way they do on a computer, and also between Orrby and the computer.

## Keys

They work in the file list, never while you type in a field, never while a window or a menu is open, and never while text is selected on the page (the browser then copies the text).

- **Ctrl+C** copies the selected items. **Ctrl+X** cuts them.
- **Ctrl+V** pastes into the open folder. **Cut** then **Paste** moves; **Copy** then **Paste** makes a real copy, with all a folder holds. After a copy you can paste again, somewhere else. After a cut that worked, the clipboard is empty.
- The **Menu** key and **Shift+F10** open the menu of the focused item, or the menu of the empty space of the list.
- **Esc** drops a cut that nothing is selected for. A cut item is shown faded.

The clipboard of Orrby lives in the page: it is emptied when you reload the page or sign out, and it follows you from folder to folder and from space to space. In Recent, Favorites, a search or the trash there is no open folder: **Paste** is missing there, and Ctrl+V says "Open a folder to paste into it."

## Right click

A right click on an item opens its menu, with **Copy** and **Cut** after **Move to…** (and **Paste into this folder** on a folder, when the clipboard holds something). A right click on the empty space of the list opens another menu: **New folder**, **Upload files**, **Upload a folder**, **Paste** (grayed while the clipboard is empty), **Select all** and **Refresh**. Without the right to write in the folder, only **Select all** and **Refresh** are there. Inside a text field, the right click stays the browser's.

**Copy** needs the right to download; **Cut** needs the right to move.

## On a phone

A long press on an item opens its menu, with the same **Copy** and **Cut**. With something on the clipboard and a folder open, a bar at the bottom says "“report.pdf” to paste" (or the count) with **Paste here** and **Clear**. The bar gives way to the selection bar while you select. There is no menu for the empty space.

## Paste from the computer

Files copied in the file manager of the computer, and screenshots, go into the open folder with Ctrl+V, through the upload queue (so the question on a name already taken is the one of an upload). A screenshot is named "Screenshot 2026-12-11 14-05-33.png" (in French, "Capture ..."), at your local time.

Folders do not paste from the computer: the page says "Folders cannot be pasted. Drag them into the window, or use Upload a folder." If you copy in Orrby after copying on the computer, the last copy wins; a browser that refuses Orrby the right to write to the system clipboard keeps the earlier screenshot first.

## Small and large copies

A copy of up to 100 files and 128 MiB is made at once, and the page says "Copied to {folder}". A larger one runs as a task in **Activity**, with its progress, and can be cancelled. A copy with too many items is refused ("This copy is too large"): copy it in several times.

The copy counts in the used space. A copy never changes the original: its links, its favorites and its permissions stay with the original, and the copy has none.

## Cancel, fail, restart

Past 2,000 items, a copy goes on in visible batches. A copy that is cancelled or fails keeps what it already copied, and **Activity** says how many out of how many, and where: "1,900 files of 2,500 copied, kept in “Big (2)”". Cancel acts between two files, without waiting for the end of the batch under way. A copy cancelled before its first batch says "Cancelled, nothing was copied". The task is named after what it copies and where: "Copy of “Big” to “My files”".

When Orrby restarts in the middle of a copy made of several batches, the task stops and says what it kept: "Interrupted by a restart of Orrby: 1,900 files of 2,500 copied, kept in “Big (2)”. “Retry” makes a whole copy again." **Retry** copies everything again, from the start, next to what was kept. A copy that had not started, or that was a single batch, starts again by itself.

Temporary files of copies (`copy-*` and `put-*`) older than 24 hours are erased when Orrby starts. After an outage of the storage, the objects left behind are erased 5 minutes later.

## A name already there

Like a move or an upload, a copy into a folder where the name exists asks: **Replace** (the old item goes to the trash), **Keep both** ("name (2)") or **Skip**, with **Apply to all**. Pasting in the folder the items came from asks the same question, and **Keep both** makes the copy beside the original.

Cut and paste into another space is refused: "An item cannot move to another space." The message has a **Copy here** button that copies the same items instead; a folder can hold subfolders you do not see, so the original is never erased for you.

## Drop folders

In a folder where you may only drop files ([Drop only](teams.md#permissions-per-folder)), a copy says no name: a name already taken gives "name (2)" without asking, and **Replace** is refused. **Copy** is grayed there, and for a share link, because it needs the right to download.

## Mounted spaces and S3

A mounted space gets each copied folder whole, in one step, on the disk. With S3, the service copies the objects itself (a large object is composed server-side) and Orrby downloads nothing. If the storage goes away in the middle of a copy, the task fails once the storage client has given up its own retries; what the copy had already written is deleted 5 minutes later, or at the next start of Orrby.

## Change storage

Since 1.10.0 an administrator can move all the files of the server to another storage after the installation, in **Administration** > **Storage** > **Change storage…**: from the local disk to S3, from S3 back to the local disk, or from one S3 to another one. Orrby keeps working during the copy. The spaces mounted from a folder of the machine do not move, nor their thumbnails.

**Which choices appear.** **Local storage** appears only when Orrby uses S3: from the local disk to the local disk is refused (`same_storage`). A new S3 storage asks for the endpoint, the bucket, the keys and a **folder in the bucket** (`orrby/` is proposed), which is required: Orrby needs the folder to check that it is empty and, if you cancel, to clean it.

**The steps.**

1. **Test the connection.** Orrby checks that the new storage answers, that the folder is empty (`target_not_empty` otherwise), that it has room (the size of the files, plus a tenth, plus 1 GiB, plus what the uploads in progress hold: a disk with less free space is refused here, `no_space`, and nothing is written) and that no file is too large for S3 (5 TB), and shows the number and size of the files and, for S3, the time at the measured speed.
2. **Confirm.** The window asks you to make a server backup first and says when the last one was made. The cap of the old versions (the [version history](addons.md)) depends on the storage when the settings do not fix one: 10% of the disk on the local disk, 50 GB on S3. When the move changes it, the window says so, and when old versions will be erased, you must tick **I understand**. The cap holds for all the spaces without a quota together.
3. **Copy.** Orrby copies every file, old version, thumbnail and component file, four at a time, then compares them with what the database records. Each object is tried three times.
4. **Catch up.** What people added during the copy is copied in further passes.
5. **Switch.** Orrby holds the writes for a few seconds, copies the last files, checks that nothing is missing and starts using the new storage. Measured with a million files: the writes wait 2.6 s, and the whole freeze lasts 3.5 s. The tables of the check take about 90 MB of memory per million files; a copy of a 500 MiB file takes 34 MiB of memory towards S3.

**What people see.** Nothing, except a write (an upload, a new file) that waits during the switch: at most about a minute and a half. Reading never waits. A server that is stopped during a copy starts again on the old storage and goes on.

**Pause, cancel, failure.** **Pause** stops the copy where it is, and **Resume** goes on. Orrby pauses by itself when the storage stops answering, the disk fills up during the copy (`disk_full`, `no_space`), long uploads keep the switch from happening (`freeze_timeout`, after ten tries; **Resume** gives ten new ones), or the vault is locked (`vault_locked`). Uploads that end during the switch wait for it, then go to the new storage: a steady flow of short uploads does not keep it from happening. It stops with an error when the new storage refuses a file (`target_refused`), keeps a file short (`target_mismatch`) or when the current storage refused to read a file three times (`source_refused`); **Retry** tries again. **Cancel** keeps Orrby on the old storage and erases the copies made on the new one, only those. Until the switch, nothing is lost: Orrby uses the old storage.

**Files to check.** A file that is missing from the old storage, or whose size or content differs from what the database recorded, is listed (up to 1,000 on the page; all are kept). The move then waits for your answer: **Switch anyway**, or cancel. What the answer means: a missing file stays missing, as it already was; a file that differs is copied as it is, without correction. Once you have answered, up to 10 more problems found while the last files are copied are accepted without asking again; beyond that the move asks again. A problem on the new storage is never accepted. A file that the current storage refuses to read three times is not listed: the move stops with `source_refused`, and only **Retry** or **Cancel** remain.

**The old storage.** After the switch it is kept, with its size and its date, until you decide:

- **Erase the old storage…** erases only the files Orrby had copied from it, key by key, and nothing else. What was already there before (leftovers that no database named) stays. It is refused while the current storage does not answer (`storage_unavailable`: the old one may be the only copy), when a file is missing from the current storage (`current_incomplete`), and when something was written to the old storage after the switch, the marker Orrby wrote there at the switch is gone, or the sweep marker there names another installation (`old_in_use`: Orrby stops erasing there). Orrby compares what it finds with the marker it wrote there at the switch, on the same service, so a clock that is slow or fast changes nothing; a restart or an upgrade of Orrby between the switch and the erase changes nothing either. For an S3 storage without a folder, the whole bucket is read for this check (read only; only the files Orrby copied are ever erased). The writer can be another Orrby installation, or another application in the same bucket. Check what the old storage holds, then choose **Forget the old storage…** and empty it yourself.
- **Forget the old storage…** lets it go without erasing anything: use it when it no longer answers (`old_unreachable`, `erase_failed`). The files stay there, and you empty it by hand to get the space back.
- **A copy of Orrby restored elsewhere** from a backup made before the change still names the old storage. Erasing it makes that copy stop working, and the confirmation window says so. Forgetting it, or keeping it, does not.
- **Remind me in 30 days** keeps it and shows a banner after 30 days. The band is shown to administrators only: the app asks the server for it once when it opens, then every minute only while a change is open or the reminder is due. A change started from another browser shows at the next load of the page.

Another change of storage is refused while an old storage is kept (`old_storage_kept`). After the erase, going back to a version before 1.10.0 is no longer possible ([Upgrade and roll back](upgrade.md#from-190-to-1100)).

**Other refusals.** A change is refused during a server backup (`409`, `backup_running`), and a backup, a download of one or an off-site copy during a change that has not switched yet (`409`, `storage_move_running`): the scheduled backup waits one hour and tries again ([Back up and restore](backup-restore.md#back-up-and-a-change-of-storage)). One change at a time (`move_running`). A folder that overlaps the old storage's or the backup copy's is refused (`prefix_overlap`, `offsite_overlaps`).

**From one S3 to another.** The files go through Orrby, which reads them from one and writes them to the other. The provider of the first one can charge for the data that leaves it: check its prices before a large move.

**From a terminal.** `orrby storage status` prints where the move stands, `orrby storage cancel` cancels it (only before the switch). They talk to the running Orrby, so `docker exec orrby orrby storage status` with Docker. Example during a copy:

```
Storage move: copying
From: local disk
To: S3 (orrby-files)
Files: 12,400 / 48,213
Data: 31 / 112 GB
Time left: about 18 min
```

Without a move: `Storage move: no storage move`. Once the switch is done: `Storage move: done on 2026-12-14; old storage kept (112 GB)`. It never prints a key, an endpoint or a folder. `orrby storage cancel` asks `[y/N]` in a terminal; without one, it needs `--yes`: `orrby storage cancel --yes`. Exit codes: **0** it worked, **1** refused or failed (a cancel after the switch, no move to cancel, an answer other than yes), **2** wrong arguments (or `cancel` without `--yes` and without a terminal), **3** Orrby is not running.

## Quota and full disk

A copy is refused beyond the quota of the space: "This copy would go over the space’s quota. Free some room, then try again." (`413 quota_exceeded`). When the disk of the server itself is full, the answer is `413 disk_full`: "There is not enough room left on the server’s disk.", for an upload as for a copy. The visitor of a drop link still reads `quota_exceeded`.

## Not tried

Safari, macOS (the Cmd key) and the copy of files from the Windows File Explorer were not tried. Pasting a screenshot was seen in Chromium with an image put on the clipboard by the browser itself; a screenshot taken by a system tool, and files copied in a desktop file manager, were not tried.
