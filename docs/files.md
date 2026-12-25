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

## Encryption

Last checked: 2026-12-18, by reading the code of this version (`internal/filecrypt`, `internal/control/fileskey_cli.go`, `internal/storage`, the messages of the screens), and the lost `secret.key` case on a MinIO bucket in a trial of the built binary and the AWS documentation for the two `aws s3api` commands; the commands below were not run on a real provider. The encryption itself was tried by the tests and on MinIO in Docker (see "Not tried" at the end of this section).

Since 1.12.0, when the files are in an S3 bucket, an administrator can have Orrby encrypt each one before it is sent. **Administration** > **Storage** > **Encryption of the files** turns it on and off; the setup wizard offers it on the S3 step ("Encrypt the files in the bucket"). It is for an S3 bucket only: on the local disk **Administration** > **Storage** has no encryption section (checked on 2026-12-18 on the images), and a restore to the local disk turns it off ([Back up and restore](backup-restore.md#restore-to-the-local-disk-instead)).

### What it protects, and what it does not

It protects against:

- **the provider of the bucket**, and anyone who reads it: each object is encrypted (the age format, ChaCha20-Poly1305, one block per 64 KiB), and the key is not at the provider;
- **a copy of the bucket** (a snapshot, a replica, a download of the whole thing) taken without `secret.key`;
- **a changed, cut or damaged object**: every block is authenticated, so Orrby refuses it (`500 file_damaged`, and the journal names the key) instead of serving it.

It does **not** protect against:

- **the administrator of the server**, and anything that runs with Orrby's rights: Orrby holds the key and decrypts to serve;
- **whoever has the whole `/data` volume**: `secret.key` is in it, so a stolen disk that holds the whole volume reads as before;
- **the database**: file names, the tree, sizes, SHA-256, notes, the calendar, reminders and the journal stay in `orrby.db`;
- **what the provider still sees**: how many objects there are, the exact size of each (plus a fixed overhead, see below), when they are written and read, and which files have a thumbnail;
- **a provider that swaps two objects**: it reads nothing, but one file could be served under the name of another (the header does not name the file, so that a copy made by the provider itself keeps working);
- the files of [mounted spaces](spaces.md) (read in place on their disk), uploads in progress in `/data/uploads`, backups made without a passphrase, and exports once downloaded.

SSE-S3, SSE-KMS and SSE-C of the provider are another thing: the provider encrypts at rest and still holds the key, or gets it with every request. They do not replace this, and Orrby does not set them.

### Turning it on

1. Open **Administration** > **Storage**, **Turn on**. The window asks you to **download the recovery key** first and to keep it somewhere other than this server, then to tick that you stored it. **Start the encryption** stays grey until both are done.
2. The window may show warnings about the bucket (below). When it does, a second box must be ticked: "I understand that copies in the clear stay at the provider".
3. The files already in the bucket are encrypted in the background, and Orrby stays usable meanwhile. Files sent, copied or changed during that time are written encrypted from the start.

In the setup wizard the box is ticked by default on the S3 step, and **nothing is encrypted until the last screen**: the key is made at the setup, then the screen of the summary asks for the recovery key and the box, and **Encrypt and go to Orrby** starts the encryption. **Encrypt later** leaves the files in the clear: **Administration** > **Storage** then says "The encryption was prepared but not started yet" with **Finish turning on**, and the checkup of the server shows the same. With no file in the bucket yet, the encryption is on at once, with nothing to rewrite.

### The recovery key

The recovery key is the files key itself, in text: `ORRBY-FILES-KEY-1-` and base32 with a check sum, in a file named `orrby-files-key-<date>.txt` that begins with a few comment lines (the key id, the date). The key is also in the vault of Orrby, protected by `secret.key`, which is why a restart never waits for anyone.

**Keep it away from the server**, as you keep the passphrase of a backup: without both the recovery key and `secret.key`, the encrypted files are lost, and the provider cannot help. The page shows the date it was last downloaded, and **Download the recovery key again** is always there. It gives the same key.

From a terminal (they talk to the running Orrby, so with Docker add `docker exec orrby`):

```sh
docker exec orrby orrby files-key export --out - > orrby-files-key.txt
```

`--out -` writes the key on the standard output, so the file lands on the host and not in the container; the message "Wrote the recovery key (id …) to -. Keep it away from this server." goes to the errors. `--out <file>` writes a new file with mode 0600 and refuses one that exists. `orrby files-key import --in <file>` (or `--in -`) gives the key back to a server whose vault was reset: it is refused when the key is not the one in use (`recovery_key_mismatch`) or is mistyped (`recovery_key_invalid`).

To read one object without Orrby, offline (no server, no database), take it from the bucket as it is, then:

```sh
orrby files-key decrypt --key orrby-files-key.txt --in object-from-the-bucket --out report.pdf
```

`--in` and `--out` take `-` for the standard input and output. The output is written to `report.pdf.part` and renamed only once the whole object has been read and authenticated: on a damaged object, or another key, nothing is left under the name `report.pdf` ("This object was not encrypted with this key, or it is damaged. Nothing was written.") and the command exits 1. With `--out -` a failure at the end leaves what was already written, and the message says so. An existing `--out` file is refused. The objects are named by an identifier at the provider, not by the name of the file: the database says which is which.

If `secret.key` is lost, the recovery key brings everything back: see [If secret.key is lost](backup-restore.md#if-secretkey-is-lost). The keys of the bucket are in the same vault as the files key, so with `secret.key` missing Orrby cannot even open the bucket: every read and every upload answers `503 storage_unavailable`, and **Administration** > **Storage** says "Blocked: vault locked". `503 files_key_locked` only appears when the bucket opens but the files key cannot be read from the vault (the requests of the encryption page that read the key, and `orrby files-key export`, do not need the bucket: they answer it as soon as `secret.key` is missing). Either way the fix is the same: put `secret.key` back and restart, or reset the vault with the recovery key, then enter the S3 keys again in **Administration** > **Storage**.

### The pass over the existing files

The files, their old versions, the trash, the thumbnails and the files of the components are all rewritten, one at a time: Orrby reads the object, sends the encrypted copy to a temporary key, reads it back to compare, then copies it onto the original key on the provider's side. So each file costs **one read, one send, one read again and one copy** at the provider, and so the same number of requests: count them if your provider bills them. The estimate for 100 GB at 20 MB/s is 3 to 4.5 hours. The page shows the progress and the time left.

- **Pause and Resume** stop it after the object in hand. Orrby also pauses by itself, and says why: the bucket does not answer, or the files key is locked (it resumes by itself once the key is back), or files could not be handled.
- **A restart, or a crash**, resumes where it stopped, without losing or doubling a file. When the access key may remove a version (see [Old versions at the provider](#old-versions-at-the-provider)), the pass leaves no temporary object at the provider when it ends. In a bucket with versioning, when the key may not, each temporary copy (`.orrby-crypt-…`) stays at the provider behind a delete marker: it is encrypted, so nothing leaks, but together they take as much room as the files. Remove the old versions at the provider, or give the bucket a lifecycle rule (below).
- **A backup comes first.** A backup that starts during the pass makes the pass wait ("Waiting for the backup to end"), and the pass resumes alone afterwards. A pass in pause for days never blocks the backup of the night.
- **Files that could not be handled** (missing from the bucket, damaged, encrypted with another key, a check after the rewrite that failed, unreadable) are listed with their reason. The original stays as it was. **Try again** runs them again. **Turn off** or **Encrypt again** are the other ways out.
- **A change of storage, a restore and the end of a pass** exclude each other: a change of storage is refused while the pass is open, and the encryption is refused during a change of storage (`storage_move_running`), a restore, or while files are being sent (`writes_running`: try again in a moment).

### What it costs

- **Size**: +203 bytes per file, then +16 bytes per 64 KiB. A 1 GiB file grows by 262,331 bytes (0.024 %). The space used and the quotas count the size in the clear, as before.
- **Speed**: ChaCha20-Poly1305 measured at about 1.5 GB/s on one core of an amd64 machine; the disk or the network is slower. On a small arm64 board without AES instructions it is estimated at 150 to 300 MB/s: not tried.
- **Memory**: about 128 KiB per file being read, and about 70 MiB at most during the pass (estimated).
- **Video and large files** still jump to any point: Orrby asks the bucket for the part it needs, aligned on the block.

### Old versions at the provider

If **versioning** is on at the bucket, rewriting a file keeps the old version, in the clear. Orrby handles it so:

- **It removes what it replaces**, version by version, when the keys it holds are allowed to: the permission `s3:DeleteObjectVersion` (AWS name; other providers have their own) must be given to the access key. At the turn on, Orrby tries this on a test object and says in the window if it cannot. That test object, `<folder>.orrby-probe-<random>` (5 bytes, written twice), is then deleted version by version; when the keys may not delete versions, it stays as two old versions with a delete marker, and the log says so (a `WARN` line). The test of the connection leaves the same kind of leftover in that case: a 64 KiB object under `<folder>.orrby-test/`. In a bucket whose versioning was turned on and then suspended, that test object leaves nothing, but the test of the connection and the measure of the speed before a change of storage each leave an empty delete marker under the name of their object (`<folder>.orrby-test/<random>`, `<folder>.orrby-probe-<random>`; 0 bytes, no data): they hold nothing and can stay or be deleted by hand. (This item: checked 2026-12-25, against `TestBucketGuards`, `TestS3MinioVersionedLeavesNothing` on MinIO with versioning on, and a trial on MinIO with versioning suspended; not on a public provider.) Neither holds a file: you can delete them by hand.
- **Without that permission**, or when the removal is refused (Object Lock), the pass goes on and counts the versions it kept (the page says how many old versions in the clear it removed and how many it kept at the provider, and the checkup of the server warns about the ones that stay). The files are encrypted, but the old copies in the clear stay at the provider until you remove them, and so does an encrypted copy of each file made during the pass. Both take room: remove the old versions at the provider, or use a lifecycle rule (below).
- **What Orrby never touches**: the versions written **before** the encryption, the ones of deleted files included. They stay in the clear until you remove them at the provider. The window says so.
- **Object Lock and replication**: locked versions stay until their retention ends, and a replica keeps the copies it already made. Orrby warns when the bucket has one, or when it cannot find out.

To see the old versions of a folder (with the AWS command line; replace the bucket and the folder):

```sh
aws s3api list-object-versions --bucket my-bucket --prefix orrby/
```

To have the provider remove the old versions on its own after a delay, a lifecycle rule (30 days here; applied to the folder of Orrby only):

```sh
aws s3api put-bucket-lifecycle-configuration --bucket my-bucket --lifecycle-configuration '{"Rules":[{"ID":"orrby-files","Status":"Enabled","Filter":{"Prefix":"orrby/"},"NoncurrentVersionExpiration":{"NoncurrentDays":30},"AbortIncompleteMultipartUpload":{"DaysAfterInitiation":7}}]}'
```

This rule removes the previous version of every object under that folder after the delay, so use it only when you do not need the history of the bucket. The versioning advised in [Back up and restore](backup-restore.md#good-habits) is for the bucket of the off-site copy, not for the one of the files.

### The old storage

After a [change of storage](#change-storage) the old S3 bucket is kept until you erase or forget it, and the pass does not touch it: it keeps **copies in the clear** of every file from before the change. The window warns about it. Erase it in **Old storage** so that none are left. Conversely, when the old storage is an encrypted S3 bucket you keep, **keep the recovery key** until it is erased: the window of **Turn off** says so. A change from an encrypted S3 to the local disk is refused: turn the encryption off first (`move_refusal_files_encrypted`). From one S3 to another, the new bucket is encrypted with the same key; from the local disk to S3 it starts in the clear, and the end of the change offers to encrypt.

### Turning it off

**Turn off** decrypts every file back, the same way. The recovery key is then of no use. Files that cannot be decrypted (damaged, another key) stop it: they are listed, and **Turn off anyway** serves them as they are stored, unreadable.

### Back up, restore, go back

A server backup holds the files **in the clear** and `secret.key`; see [Back up and restore](backup-restore.md#encrypted-files-and-backups). Going back to 1.11.1 is [described here](upgrade.md#from-1111-to-1120).

### Not tried

A real provider (AWS, OVH, Scaleway, Backblaze): the encryption was tried on MinIO in Docker only, and the AWS commands above are written from the documentation of AWS, not run. Also not tried: Object Lock, replication, arm64, a bucket of 100,000 objects, Safari and iOS, and a power cut in the middle of a copy at the provider.

## Quota and full disk

A copy is refused beyond the quota of the space: "This copy would go over the space’s quota. Free some room, then try again." (`413 quota_exceeded`). When the disk of the server itself is full, the answer is `413 disk_full`: "There is not enough room left on the server’s disk.", for an upload as for a copy. The visitor of a drop link still reads `quota_exceeded`.

## Not tried

Safari, macOS (the Cmd key) and the copy of files from the Windows File Explorer were not tried. Pasting a screenshot was seen in Chromium with an image put on the clipboard by the browser itself; a screenshot taken by a system tool, and files copied in a desktop file manager, were not tried.
