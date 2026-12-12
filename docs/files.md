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

## Quota and full disk

A copy is refused beyond the quota of the space: "This copy would go over the space’s quota. Free some room, then try again." (`413 quota_exceeded`). When the disk of the server itself is full, the answer is `413 disk_full`: "There is not enough room left on the server’s disk.", for an upload as for a copy. The visitor of a drop link still reads `quota_exceeded`.

## Not tried

Safari, macOS (the Cmd key) and the copy of files from the Windows File Explorer were not tried. Pasting a screenshot was seen in Chromium with an image put on the clipboard by the browser itself; a screenshot taken by a system tool, and files copied in a desktop file manager, were not tried.
