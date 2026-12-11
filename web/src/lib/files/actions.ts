import { goto } from '$app/navigation';
import { resolve } from '$app/paths';
import { toast } from 'svelte-sonner';
import {
	action_rename,
	action_retry,
	action_undo,
	conflict_replace_failed,
	conflict_replaced,
	conflict_replaced_many,
	conflict_open_trash,
	err_zip_busy,
	err_zip_too_many,
	favorites_added,
	favorites_removed,
	toast_coming_soon,
	toast_trashed,
	toast_trashed_many,
	upload_folder_empty,
	upload_folder_flat
} from '#lib/paraglide/messages.js';
import { ApiError } from '#lib/api/client.ts';
import { viewer } from '#lib/preview/viewer.svelte.ts';
import { shell } from '#lib/shell/shell.svelte.ts';
import { uploadQueue, type UploadItem, type UploadTarget } from '#lib/upload/index.ts';
import { conflictPrompt } from './conflict.svelte.ts';
import {
	collectAnswers,
	findConflicts,
	keepsVersions,
	markInPlace,
	resolve as resolveConflicts,
	topLevel,
	type Existing
} from './conflicts.ts';
import { itemsFromFiles } from './drop.ts';
import { fileErrorMessage, nameMessage } from './errors.ts';
import { explorer, files, isProvisional } from './explorer.svelte.ts';
import { openFileHref } from './nav.ts';
import { LEAVE_MS } from './files.svelte.ts';
import { spaces } from './spaces.svelte.ts';
import { isFolder, neighbourAfterRemoval, type FileEntry } from './model.ts';
import { validateName } from './names.ts';
import { moveEntries, type MoveOptions, type MovingEntry } from './move.ts';

/** How long the "moved to trash" toast waits for an Undo. */
export const UNDO_MS = 5000;

/** How long the "replaced" toast waits for a click on "See the trash". */
export const REPLACED_MS = 8000;

/**
 * A click on a row: select it. Ctrl or Cmd adds it to the picked rows, Shift
 * picks a range. On a phone a folder is entered, and a file opens its bottom sheet.
 */
export function pick(
	id: string,
	event?: Pick<MouseEvent, 'ctrlKey' | 'metaKey' | 'shiftKey'>
): void {
	if (event?.shiftKey) return files.checkRange(id);
	if (event?.ctrlKey || event?.metaKey) return files.toggleChecked(id);
	files.select(id);
	if (!shell.isPhone) return;
	const entry = files.entries.find((e) => e.id === id);
	if (entry?.kind === 'folder') openEntry(entry);
	else shell.sheetOpen = true;
}

/** Show the details of an entry, whichever form they take on this screen. */
export function showDetails(id: string): void {
	files.select(id);
	if (shell.isPhone) shell.sheetOpen = true;
	else shell.detailsOpen = true;
}

/** Open: a folder is entered (its address changes), a file opens in the viewer. */
export function openEntry(entry: FileEntry): void {
	// A new folder the server has not made yet has no page to open.
	if (isProvisional(entry.id)) return;
	if (entry.kind === 'folder') {
		shell.sheetOpen = false;
		void goto(resolve('/(app)/files/[id]', { id: entry.id }));
	} else {
		shell.sheetOpen = false;
		viewer.open(entry.id);
	}
}

/**
 * Stars the entries, or unstars them when all of them are starred already
 * (the menu, the details and the selection bar say which).
 */
export async function toggleFavorite(entries: readonly FileEntry[]): Promise<void> {
	if (entries.length === 0) return;
	const on = !entries.every((entry) => entry.starred);
	const count = entries.length;
	try {
		await explorer.setFavorite(
			entries.map((entry) => entry.id),
			on
		);
		toast((on ? favorites_added : favorites_removed)({ count }));
	} catch (error) {
		toast.error(fileErrorMessage(error));
	}
}

/** From a collection: the folder an entry is in, with the entry picked (or a file opened). */
export function showInFolder(entry: FileEntry): void {
	const place = explorer.places[entry.id];
	if (!place) return;
	shell.sheetOpen = false;
	// openFileHref builds the address with resolve() (nav.ts), then adds ?open=.
	// eslint-disable-next-line svelte/no-navigation-without-resolve
	void goto(openFileHref({ id: entry.spaceId, kind: place.spaceKind }, entry));
}

/**
 * The row that left took the focus with it: once it is gone, the next row has
 * it (the previous one at the end), unless the focus went somewhere else.
 */
function focusRowAfterLeave(id: string | null): void {
	if (id === null || typeof document === 'undefined') return;
	setTimeout(() => {
		const active = document.activeElement;
		if (active && active !== document.body && active.isConnected) return;
		document.querySelector<HTMLElement>(`[data-entry-id="${CSS.escape(id)}"]`)?.focus();
	}, LEAVE_MS + 50);
}

/** Delete: the row slides out, a toast offers to put it back. */
export async function trash(id: string): Promise<void> {
	shell.sheetOpen = false;
	const next = neighbourAfterRemoval(
		files.visible.map((entry) => entry.id),
		id
	);
	try {
		const undo = await explorer.trash(id);
		if (!undo) return;
		focusRowAfterLeave(next);
		toast(toast_trashed(), {
			duration: UNDO_MS,
			action: {
				label: action_undo(),
				onClick: () => void undo().catch((error) => toast.error(fileErrorMessage(error)))
			}
		});
	} catch (error) {
		toast.error(fileErrorMessage(error));
	}
}

/**
 * Trashes the picked rows. One row is the plain delete; several make one
 * toast with one Undo that puts them all back. A refusal for one row
 * puts that row back and is told in a toast; the others stay trashed.
 */
export async function trashMany(ids: readonly string[]): Promise<void> {
	if (ids.length === 1) return trash(ids[0]);
	shell.sheetOpen = false;
	files.clearChecked();
	// All the rows slide out at once; each is answered on its own.
	const undos: (() => Promise<void>)[] = [];
	const outcomes = await Promise.allSettled(ids.map((id) => explorer.trash(id)));
	for (const outcome of outcomes) {
		if (outcome.status === 'rejected') toast.error(fileErrorMessage(outcome.reason));
		else if (outcome.value) undos.push(outcome.value);
	}
	if (undos.length === 0) return;
	toast(toast_trashed_many({ count: undos.length }), {
		duration: UNDO_MS,
		action: {
			label: action_undo(),
			onClick: () =>
				void Promise.all(undos.map((undo) => undo())).catch((error) =>
					toast.error(fileErrorMessage(error))
				)
		}
	});
}

export function startRename(id: string): void {
	if (isProvisional(id)) return;
	shell.sheetOpen = false;
	shell.dialog = { kind: 'rename', id };
}

export function startCreateFolder(): void {
	shell.dialog = { kind: 'create' };
}

export function startMove(id: string, ids: readonly string[] = [id]): void {
	if (isProvisional(id)) return;
	shell.sheetOpen = false;
	const active = typeof document === 'undefined' ? null : document.activeElement;
	shell.moving = {
		id,
		ids: ids.filter((other) => !isProvisional(other)),
		opener: active instanceof HTMLElement && active !== document.body ? active : null
	};
}

/**
 * True when the folder the entries are listed from already holds `name` for
 * another entry. The server compares names exactly (the same bytes, case
 * included, internal/files and the sibling indexes), so this does too.
 */
function nameTakenHere(
	name: string,
	place: { spaceId: number; parentId: string | null },
	exceptId?: string
): boolean {
	return files.entries.some(
		(entry) =>
			entry.id !== exceptId &&
			// A row sliding to the trash no longer holds its name.
			!files.isLeaving(entry.id) &&
			entry.name === name &&
			entry.spaceId === place.spaceId &&
			entry.parentId === place.parentId
	);
}

/**
 * Creates the folder or renames the entry the name dialog is about. The
 * dialog closes at once and the row changes at once. Returns the reason in
 * words when the name is refused here (a rule it breaks, a name the folder
 * already shows), for the dialog to show next to the field, and stays open;
 * null when it went on. If the server refuses afterwards, the row goes back
 * and a toast says why, with an action that reopens the dialog with the
 * name typed and the reason under the field.
 */
export function submitName(name: string): string | null {
	const dialog = shell.dialog;
	if (!dialog) return null;
	const trimmed = name.trim();
	const code = validateName(trimmed);
	if (code) return nameMessage(code);
	if (dialog.kind === 'create') {
		const target = explorer.target;
		if (target && nameTakenHere(trimmed, target)) return nameMessage('taken');
		shell.dialog = null;
		explorer.createFolder(trimmed).catch((error) =>
			toastNameRefused(
				error,
				action_retry(),
				() => target !== null && explorer.isShowing(target),
				() => {
					shell.dialog = {
						kind: 'create',
						draft: { name: trimmed, error: fileErrorMessage(error) }
					};
				}
			)
		);
		return null;
	}
	const { id } = dialog;
	const current = files.entries.find((entry) => entry.id === id);
	if (current?.name === trimmed) {
		shell.dialog = null;
		return null;
	}
	if (current && nameTakenHere(trimmed, current, id)) return nameMessage('taken');
	shell.dialog = null;
	explorer.rename(id, trimmed).catch((error) =>
		toastNameRefused(
			error,
			action_rename(),
			() => files.entries.some((entry) => entry.id === id),
			() => {
				shell.dialog = {
					kind: 'rename',
					id,
					draft: { name: trimmed, error: fileErrorMessage(error) }
				};
			}
		)
	);
	return null;
}

/**
 * The server refused a name after the dialog had closed: the reason in a
 * toast, with the action that reopens the dialog while what it was about is
 * still on screen (the folder was not left, the row is not gone).
 */
function toastNameRefused(
	error: unknown,
	label: string,
	stillHere: () => boolean,
	reopen: () => void
): void {
	const message = fileErrorMessage(error);
	if (!stillHere()) return void toast.error(message);
	toast.error(message, {
		action: { label, onClick: () => stillHere() && reopen() }
	});
}

/**
 * Moves entries into a folder (`id: null` is the space root) and says so in
 * a toast with an Undo; a name taken there asks "Replace, Keep both or Skip"
 * (move.ts, `onAsk` is called before the first question). Returns the reason
 * in words when a move fails.
 */
export async function moveTo(
	entries: MovingEntry | readonly MovingEntry[],
	target: { id: string | null; name: string },
	options?: MoveOptions
): Promise<string | null> {
	return moveEntries(
		Array.isArray(entries) ? entries : [entries as MovingEntry],
		target,
		options
	);
}

/** Starts the download of a file: the browser follows the link, nothing is read into memory. */
export function download(id: string): void {
	const link = document.createElement('a');
	link.href = explorer.api.downloadUrl(id);
	link.download = '';
	link.click();
}

/** The most items one zip may be asked for, as the server allows. */
export const MAX_ZIP_ITEMS = 1000;

/**
 * Downloads several items, or a folder, as one zip that the server makes
 * while it is sent (issue #230). A link cannot show a refusal (too large,
 * nothing left to read), so the server plans it first and gives a token;
 * then the browser follows the link of that plan, nothing is read into
 * memory. Over MAX_ZIP_ITEMS nothing is asked.
 */
export async function downloadZip(ids: string[]): Promise<void> {
	if (ids.length > MAX_ZIP_ITEMS) {
		toast.error(err_zip_too_many());
		return;
	}
	let token: string;
	try {
		({ token } = await explorer.api.prepareZip(ids));
	} catch (error) {
		// 503 busy: as many zips as the server makes at once are being made.
		const busy = error instanceof ApiError && error.code === 'busy';
		toast.error(busy ? err_zip_busy() : fileErrorMessage(error));
		return;
	}
	const link = document.createElement('a');
	link.href = explorer.api.zipUrl(token);
	link.download = '';
	link.click();
}

/**
 * The live names of the target folder, to look for conflicts: those of the
 * explorer when it shows that folder, else the folder is listed. Null when
 * they cannot be known: the upload then goes on and the server numbers a
 * name already used ("name (2).ext"), so nothing is lost.
 */
async function liveNames(target: UploadTarget): Promise<Existing[] | null> {
	if (explorer.isShowing(target) && explorer.status === 'ready') {
		return files.entries.map((entry) => ({
			id: entry.id,
			name: entry.name,
			isDir: isFolder(entry),
			size: entry.bytes
		}));
	}
	try {
		const listing =
			target.parentId === null
				? await explorer.api.listRoot(target.spaceId)
				: await explorer.api.listFolder(target.parentId);
		return listing.children.map((node) => ({
			id: node.id,
			name: node.name,
			isDir: node.isDir,
			size: node.size
		}));
	} catch {
		return null;
	}
}

/**
 * Sends the old items to the trash, one by one. Returns the ones that went and the names that could not.
 * No `spaces.changed()` here on purpose: the trash counts in the space used, so the gauge only moves
 * when the new file arrives (`watchUploads`).
 */
async function trashReplaced(
	old: readonly Existing[]
): Promise<{ trashed: Existing[]; failed: string[] }> {
	const trashed: Existing[] = [];
	const failed: string[] = [];
	for (const item of old) {
		try {
			await explorer.api.trashNode(item.id);
			trashed.push(item);
		} catch {
			failed.push(item.name);
			toast.error(conflict_replace_failed({ name: item.name }));
		}
	}
	return { trashed, failed };
}

async function send(items: UploadItem[], target: UploadTarget, folders: string[]): Promise<void> {
	let toSend = { items, folders };
	let trashed: Existing[] = [];
	const existing = await liveNames(target);
	// A file replacing a file gets a new version where the space keeps them;
	// anything else replaced goes to the trash first.
	const versions = keepsVersions(spaces.list.find((space) => space.id === target.spaceId));
	const conflicts = existing
		? markInPlace(findConflicts(topLevel(items, folders), existing), versions)
		: [];
	if (conflicts.length > 0) {
		const answers = await collectAnswers(conflicts, (conflict, remaining) =>
			conflictPrompt.ask(conflict, remaining)
		);
		// "Replace" trashes the old item first; when that fails, that item is not sent.
		const outcome = await trashReplaced(
			resolveConflicts(items, folders, conflicts, answers).replaced
		);
		trashed = outcome.trashed;
		for (const name of outcome.failed) answers.set(name, 'skip');
		const { items: kept, folders: keptFolders } = resolveConflicts(
			items,
			folders,
			conflicts,
			answers
		);
		toSend = { items: kept, folders: keptFolders };
		if (trashed.length > 0) {
			if (explorer.isShowing(target)) void explorer.reload();
			else explorer.invalidate(target);
		}
	}
	if (toSend.items.length === 0 && toSend.folders.length === 0) return;
	uploadQueue.enqueue(toSend.items, target, toSend.folders);
	if (trashed.length > 0) {
		toast(
			trashed.length === 1
				? conflict_replaced({ name: trashed[0].name })
				: conflict_replaced_many({ count: trashed.length }),
			{
				duration: REPLACED_MS,
				// No undo: the upload starts at once, so the old item is restored from the trash.
				action: {
					label: conflict_open_trash(),
					onClick: () => void goto(resolve('/(app)/trash'))
				}
			}
		);
	}
}

// One drop at a time: a second one waits for the questions of the first.
let sending: Promise<void> = Promise.resolve();

/**
 * Hands files to the upload queue, for the folder on screen unless another
 * target is given. A name already used in the folder is asked about first
 * (replace, keep both or skip). Resolves once the items are queued.
 */
export function sendFiles(
	items: UploadItem[],
	target: UploadTarget | null = explorer.target,
	folders: string[] = []
): Promise<void> {
	if ((items.length === 0 && folders.length === 0) || !target) return Promise.resolve();
	const run = sending.then(() => send(items, target, folders));
	sending = run.catch(() => {});
	return run;
}

/**
 * The browser's file picker, then the queue: into `target`, or the folder on
 * screen when none is given.
 */
export function pickFilesTo(target?: UploadTarget | null): void {
	const input = document.createElement('input');
	input.type = 'file';
	input.multiple = true;
	input.onchange = () => void sendFiles(itemsFromFiles(input.files ?? []), target);
	input.click();
}

/** The "Upload" button of the explorer: the folder on screen. */
export function pickFiles(): void {
	pickFilesTo();
}

/**
 * The browser's folder picker, then the queue: the folder is recreated inside
 * `target` (or the folder on screen) with everything under it, by the same path
 * as a dropped folder, so a name already used is asked about the same way.
 * The picker lists files only: a folder with nothing under it comes back as an
 * empty list, which is told rather than ignored. A browser without a folder
 * picker (some phones) opens a file picker instead: what comes back has no
 * folder in its paths. The files chosen are still sent, and the person is
 * told their folder was not.
 */
export function pickFolderTo(target?: UploadTarget | null): void {
	const input = document.createElement('input');
	input.type = 'file';
	input.webkitdirectory = true;
	input.onchange = () => {
		const picked = itemsFromFiles(input.files ?? []);
		if (picked.length === 0) {
			toast.message(upload_folder_empty());
			return;
		}
		if (!picked.some((item) => item.relativePath.includes('/'))) {
			toast.message(upload_folder_flat());
		}
		void sendFiles(picked, target);
	};
	input.click();
}

/** The "Upload a folder" entry of the explorer: the folder on screen. */
export function pickFolder(): void {
	pickFolderTo();
}

/** Actions with no backend yet (settings) only say so. */
export function comingSoon(): void {
	toast(toast_coming_soon());
}
