/**
 * The file explorer's data model and its pure logic: sorting, filtering,
 * removing and restoring. No state and no UI in here, so it is unit-tested.
 */

import type { FileNode, PassageNode, PathItem, ThumbnailState } from '#lib/api/types.ts';

export type FileKind =
	| 'folder'
	| 'pdf'
	| 'doc'
	| 'image'
	| 'video'
	| 'code'
	| 'sheet'
	| 'archive'
	| 'model';

export interface FileEntry {
	id: string;
	spaceId: number;
	/** The folder it is in; null at the space root. */
	parentId: string | null;
	/** The media type, "" for a folder or when unknown. */
	mime: string;
	/** Whether a thumbnail can be fetched (`ready`); "none" for a folder. */
	thumbnail: ThumbnailState;
	kind: FileKind;
	name: string;
	/** Size in bytes; 0 for a folder. */
	bytes: number;
	/** The file format as people call it ("PDF", "HEIC", "Go"); empty for a folder. */
	format: string;
	/** Null for a passage, whose dates are not shown (the views show "—"). */
	modifiedAt: Date | null;
	createdAt: Date | null;
	/**
	 * A closed folder the person only passes through on the way to one open to
	 * them (#321): never a target to move or send to.
	 */
	passage?: boolean;
	/** Number of items inside, for a folder. */
	itemCount?: number;
	starred?: boolean;
	/** The caller linked one of their own addon objects to it (a badge, never a count). */
	linkedByMe?: boolean;
	shared?: boolean;
}

export type SortKey = 'name' | 'size' | 'date';
export type SortDirection = 'asc' | 'desc';

export function isFolder(entry: FileEntry): boolean {
	return entry.kind === 'folder';
}

/** The direction a column starts with: names A to Z, sizes and dates biggest and newest first. */
export function defaultDirection(key: SortKey): SortDirection {
	return key === 'name' ? 'asc' : 'desc';
}

/** What a click on a column header does: flip the direction, or switch column. */
export function nextSort(
	current: { key: SortKey; direction: SortDirection },
	key: SortKey
): { key: SortKey; direction: SortDirection } {
	if (current.key === key) {
		return { key, direction: current.direction === 'asc' ? 'desc' : 'asc' };
	}
	return { key, direction: defaultDirection(key) };
}

/** One collator per locale: building one is the slow part of `localeCompare`, so it is done once. */
const collators = new Map<string, Intl.Collator>();

function collatorFor(locale: string): Intl.Collator {
	let collator = collators.get(locale);
	if (!collator) {
		collator = new Intl.Collator(locale, { numeric: true, sensitivity: 'base' });
		collators.set(locale, collator);
	}
	return collator;
}

/**
 * A sorted copy. Folders always come first, whatever the column and the
 * direction; ties fall back to the name, which keeps the order stable.
 */
export function sortEntries(
	entries: readonly FileEntry[],
	key: SortKey,
	direction: SortDirection,
	locale: string
): FileEntry[] {
	const sign = direction === 'asc' ? 1 : -1;
	const collator = collatorFor(locale);
	const byName = (a: FileEntry, b: FileEntry) => collator.compare(a.name, b.name);
	return entries.toSorted((a, b) => {
		if (isFolder(a) !== isFolder(b)) return isFolder(a) ? -1 : 1;
		if (key === 'name') return byName(a, b) * sign;
		// Folders have no size: they stay sorted by name, A to Z.
		if (isFolder(a))
			return key === 'date' ? dateOrder(a, b, sign) || byName(a, b) : byName(a, b);
		if (key === 'size') return (a.bytes - b.bytes) * sign || byName(a, b);
		return dateOrder(a, b, sign) || byName(a, b);
	});
}

function dateOrder(a: FileEntry, b: FileEntry, sign: number): number {
	// A passage has no date: it sorts as the oldest.
	return ((a.modifiedAt?.getTime() ?? 0) - (b.modifiedAt?.getTime() ?? 0)) * sign;
}

/** Lower case without accents, so "ete" finds "Été". */
export function fold(text: string): string {
	return text
		.toLowerCase()
		.normalize('NFD')
		.replace(/\p{Diacritic}/gu, '');
}

/**
 * The folded name of an entry, worked out once per entry object: typing in
 * the search box filters the same 10,000 entries again for each key, and an
 * entry is replaced by a new object when its name changes.
 */
const folded = new WeakMap<FileEntry, string>();

function foldedName(entry: FileEntry): string {
	let name = folded.get(entry);
	if (name === undefined) {
		name = fold(entry.name);
		folded.set(entry, name);
	}
	return name;
}

/** The entries whose name contains the query; an empty query keeps them all. */
export function filterEntries(entries: readonly FileEntry[], query: string): FileEntry[] {
	const needle = fold(query.trim());
	if (!needle) return [...entries];
	return entries.filter((entry) => foldedName(entry).includes(needle));
}

export function countByType(entries: readonly FileEntry[]): { folders: number; files: number } {
	const folders = entries.filter(isFolder).length;
	return { folders, files: entries.length - folders };
}

/** An entry taken out of a list, with the place it had, so it can go back. */
export interface RemovedEntry {
	entry: FileEntry;
	index: number;
}

export function removeEntry(
	entries: readonly FileEntry[],
	id: string
): { entries: FileEntry[]; removed: RemovedEntry } | null {
	const index = entries.findIndex((entry) => entry.id === id);
	if (index < 0) return null;
	return {
		entries: entries.filter((_, i) => i !== index),
		removed: { entry: entries[index], index }
	};
}

/** Puts a removed entry back where it was (or at the end if the list got shorter). */
export function restoreEntry(entries: readonly FileEntry[], removed: RemovedEntry): FileEntry[] {
	if (entries.some((entry) => entry.id === removed.entry.id)) return [...entries];
	const copy = [...entries];
	copy.splice(Math.min(removed.index, copy.length), 0, removed.entry);
	return copy;
}

/** The selection after a removal: the same, unless the selected entry is the one that left. */
export function selectionAfterRemoval(selectedId: string | null, removedId: string): string | null {
	return selectedId === removedId ? null : selectedId;
}

/** The row to give focus to when `id` leaves the list: the next one, or the previous at the end. */
export function neighbourAfterRemoval(ids: readonly string[], id: string): string | null {
	const at = ids.indexOf(id);
	if (at === -1) return null;
	return ids[at + 1] ?? ids[at - 1] ?? null;
}

/* ---- Changing a list without rebuilding it ---- */

/**
 * The list with one entry replaced by `change(entry)`; the same array when no
 * entry has that id or `change` returned the same entry, so a caller can tell
 * that nothing happened.
 */
export function changeEntry(
	entries: FileEntry[],
	id: string,
	change: (entry: FileEntry) => FileEntry
): FileEntry[] {
	const index = entries.findIndex((entry) => entry.id === id);
	if (index < 0) return entries;
	const next = change(entries[index]);
	if (next === entries[index]) return entries;
	const copy = [...entries];
	copy[index] = next;
	return copy;
}

/**
 * True when both lists show the same thing: the same entries in the same
 * order, none of them changed in a way the screen shows. A refresh that finds
 * nothing new then leaves the list as it is.
 */
export function sameEntries(a: readonly FileEntry[], b: readonly FileEntry[]): boolean {
	if (a.length !== b.length) return false;
	for (let i = 0; i < a.length; i++) {
		const x = a[i];
		const y = b[i];
		if (
			x.id !== y.id ||
			x.name !== y.name ||
			x.kind !== y.kind ||
			x.bytes !== y.bytes ||
			x.parentId !== y.parentId ||
			x.mime !== y.mime ||
			x.thumbnail !== y.thumbnail ||
			x.itemCount !== y.itemCount ||
			x.starred !== y.starred ||
			x.linkedByMe !== y.linkedByMe ||
			x.shared !== y.shared ||
			x.passage !== y.passage ||
			x.modifiedAt?.getTime() !== y.modifiedAt?.getTime()
		) {
			return false;
		}
	}
	return true;
}

/** The kind and the format a file name gives (a folder has none: it keeps its own). */
export function renamedEntry(entry: FileEntry, name: string): FileEntry {
	if (isFolder(entry)) return { ...entry, name };
	return { ...entry, name, kind: kindOf(name, entry.mime), format: formatOf(name) };
}

/* ---- From the API to what the views show ---- */

const KIND_BY_EXTENSION: Record<string, FileKind> = {
	pdf: 'pdf',
	doc: 'doc',
	docx: 'doc',
	odt: 'doc',
	rtf: 'doc',
	txt: 'doc',
	md: 'doc',
	jpg: 'image',
	jpeg: 'image',
	png: 'image',
	gif: 'image',
	webp: 'image',
	avif: 'image',
	heic: 'image',
	heif: 'image',
	svg: 'image',
	bmp: 'image',
	tif: 'image',
	tiff: 'image',
	mp4: 'video',
	mov: 'video',
	mkv: 'video',
	avi: 'video',
	webm: 'video',
	m4v: 'video',
	go: 'code',
	js: 'code',
	ts: 'code',
	py: 'code',
	rs: 'code',
	c: 'code',
	h: 'code',
	cpp: 'code',
	java: 'code',
	sh: 'code',
	json: 'code',
	html: 'code',
	css: 'code',
	svelte: 'code',
	yaml: 'code',
	yml: 'code',
	toml: 'code',
	sql: 'code',
	xlsx: 'sheet',
	xls: 'sheet',
	csv: 'sheet',
	ods: 'sheet',
	zip: 'archive',
	tar: 'archive',
	gz: 'archive',
	tgz: 'archive',
	'7z': 'archive',
	rar: 'archive',
	stl: 'model',
	obj: 'model',
	'3mf': 'model',
	gltf: 'model',
	glb: 'model'
};

/** Names of formats people do not write in capitals. */
const FORMAT_NAMES: Record<string, string> = { md: 'Markdown', go: 'Go', txt: 'Text', gltf: 'glTF' };

/** The lower-case extension of a file name; "" when there is none ("Makefile", ".bashrc"). */
export function extensionOf(name: string): string {
	const dot = name.lastIndexOf('.');
	return dot > 0 ? name.slice(dot + 1).toLowerCase() : '';
}

/** The kind of icon for a file: by extension first, then by media type. */
export function kindOf(name: string, mime: string): FileKind {
	const byExtension = KIND_BY_EXTENSION[extensionOf(name)];
	if (byExtension) return byExtension;
	if (mime === 'application/pdf') return 'pdf';
	if (mime.startsWith('image/')) return 'image';
	if (mime.startsWith('video/')) return 'video';
	if (mime.startsWith('model/')) return 'model';
	return 'doc';
}

/** The format as people call it ("PDF", "HEIC", "Go"); "" when the name says nothing. */
export function formatOf(name: string): string {
	const extension = extensionOf(name);
	return FORMAT_NAMES[extension] ?? extension.toUpperCase();
}

/** What the views show of a node of the API. */
export function fromNode(node: FileNode | PassageNode): FileEntry {
	const base = {
		id: node.id,
		spaceId: node.spaceId,
		parentId: node.parentId,
		mime: node.mime,
		thumbnail: node.thumbnail,
		name: node.name,
		modifiedAt: node.modifiedAt ? new Date(node.modifiedAt) : null,
		createdAt: node.createdAt ? new Date(node.createdAt) : null,
		...('passage' in node && node.passage ? { passage: true } : {}),
		...(node.favorite ? { starred: true } : {}),
		...(node.linkedByMe ? { linkedByMe: true } : {}),
		...(node.shared ? { shared: true } : {})
	};
	if (node.isDir) {
		return { ...base, kind: 'folder', bytes: 0, format: '', itemCount: node.childCount ?? 0 };
	}
	return {
		...base,
		kind: kindOf(node.name, node.mime),
		bytes: node.size,
		format: formatOf(node.name)
	};
}

/* ---- Moving ---- */

/** Where a node would go: a folder (or the space root, `id: null`) and the path down to it, itself included. */
export interface MoveTarget {
	id: string | null;
	spaceId: number;
	path: readonly PathItem[];
	/**
	 * Nothing can go there (#321): a space root closed to the person, or a
	 * passage on the way down from it to a folder open to them.
	 */
	closed?: boolean;
}

/**
 * Why a node cannot go into a folder, or null when it can: `closed` (a root
 * or a passage the person only passes through, #321), `other_space` (a
 * move stays inside one space), `itself` and `inside_itself` (a folder cannot
 * go into itself or one of its subfolders), `same_place` (it is already there).
 */
export type MoveBlock = 'closed' | 'other_space' | 'itself' | 'inside_itself' | 'same_place';

export function moveBlock(
	entry: Pick<FileEntry, 'id' | 'spaceId' | 'parentId'>,
	target: MoveTarget
): MoveBlock | null {
	if (target.closed) return 'closed';
	if (target.spaceId !== entry.spaceId) return 'other_space';
	if (target.id === entry.id) return 'itself';
	if (target.path.some((item) => item.id === entry.id)) return 'inside_itself';
	if (target.id === entry.parentId) return 'same_place';
	return null;
}
