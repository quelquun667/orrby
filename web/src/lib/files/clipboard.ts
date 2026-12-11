import type { FileKind } from './model.ts';

/*
 * The rules of the explorer's clipboard (#98), without Svelte or the network:
 * what Ctrl+V pastes, how a paste of files from the computer is read, the
 * name given to a screenshot, and what a paste of cut or copied items does.
 */

export type ClipMode = 'copy' | 'cut';

/** One item held by the clipboard: what a copy, a move and their questions need. */
export interface ClipItem {
	id: string;
	name: string;
	kind: FileKind;
	spaceId: number;
	/** The folder it is in; null at the space root. */
	parentId: string | null;
	/** Bytes of a file (0 for a folder): the size shown when its name is taken. */
	bytes: number;
}

export interface Clip {
	mode: ClipMode;
	items: readonly ClipItem[];
}

/**
 * Whether the items can be copied: Copy needs the right to download them, as
 * the server's `403 forbidden` says. A passage (a closed folder the person
 * only goes through, #321) and a level without reading (`none`, `drop`) have
 * none.
 */
export function canCopyEntries(
	entries: readonly { passage?: boolean }[],
	access: string
): boolean {
	if (entries.length === 0 || access === 'none' || access === 'drop') return false;
	return entries.every((entry) => entry.passage !== true);
}

/** The most items one copy request takes (the server's limit). */
export const COPY_BATCH = 80;

/**
 * What Ctrl+V does: files copied on the computer (or a screenshot) win when
 * the paste carries some, else the items held by Orrby, else nothing. The
 * last thing copied wins because Orrby's own Copy also writes the names to
 * the computer's clipboard, which empties the files it held.
 */
export function pasteSource(hasFiles: boolean, clip: Clip | null): 'files' | 'items' | 'none' {
	if (hasFiles) return 'files';
	return clip !== null && clip.items.length > 0 ? 'items' : 'none';
}

/** The part of a `DataTransferItem` the paste reads. */
export interface PasteItem {
	kind: string;
	getAsFile(): File | null;
	webkitGetAsEntry?(): { isDirectory: boolean } | null;
}

/**
 * The files of a paste, and how many folders were left out: a browser gives
 * no content for a folder. A folder is an entry that says so, or a file of 0
 * bytes with no type and no extension (what some browsers make of a folder).
 */
export function pastedFiles(items: ArrayLike<PasteItem>): { files: File[]; folders: number } {
	const files: File[] = [];
	let folders = 0;
	for (const item of Array.from(items)) {
		if (item.kind !== 'file') continue;
		if (item.webkitGetAsEntry?.()?.isDirectory) {
			folders++;
			continue;
		}
		const file = item.getAsFile();
		if (!file) continue;
		if (file.size === 0 && file.type === '' && !file.name.includes('.')) folders++;
		else files.push(file);
	}
	return { files, folders };
}

/** True when the browser gave an image pasted under its generic name. */
function isGenericImageName(name: string): boolean {
	return /^image\.(png|jpe?g|gif|webp|bmp)$/i.test(name);
}

function two(value: number): string {
	return String(value).padStart(2, '0');
}

/**
 * The name of a pasted file. A screenshot arrives as "image.png": it becomes
 * "Capture 2026-12-11 14-05-33.png" (or "Screenshot ..."), in local time, with
 * no colon (Windows refuses it). Any other name is kept.
 */
export function screenshotName(file: Pick<File, 'name'>, now: Date, locale: string): string {
	if (!isGenericImageName(file.name)) return file.name;
	const extension = file.name.slice(file.name.lastIndexOf('.')).toLowerCase();
	const word = locale.toLowerCase().startsWith('fr') ? 'Capture' : 'Screenshot';
	const day = `${now.getFullYear()}-${two(now.getMonth() + 1)}-${two(now.getDate())}`;
	const time = `${two(now.getHours())}-${two(now.getMinutes())}-${two(now.getSeconds())}`;
	return `${word} ${day} ${time}${extension}`;
}

/** The ids cut into requests of at most `size`, in order. */
export function copyBatches<T>(ids: readonly T[], size: number = COPY_BATCH): T[][] {
	const batches: T[][] = [];
	for (let at = 0; at < ids.length; at += size) batches.push(ids.slice(at, at + size));
	return batches;
}

/**
 * What a paste into `target` does with `clip`: copies copy; a cut moves,
 * except when every item is already in that folder (nothing moves, the
 * clipboard is emptied) or one is in another space (a move never changes
 * space: the person is offered a copy).
 */
export function pasteAction(
	clip: Clip,
	target: { spaceId: number; parentId: string | null }
): 'move' | 'copy' | 'none' | 'other_space' {
	if (clip.items.length === 0) return 'none';
	if (clip.mode === 'copy') return 'copy';
	if (clip.items.some((item) => item.spaceId !== target.spaceId)) return 'other_space';
	if (clip.items.every((item) => item.parentId === target.parentId)) return 'none';
	return 'move';
}

/** The names, one per line: what Copy and Cut also write to the computer's clipboard. */
export function namesText(items: readonly Pick<ClipItem, 'name'>[]): string {
	return items.map((item) => item.name).join('\n');
}
