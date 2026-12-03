/**
 * The tree of an archive listing (GET /nodes/{id}/archive), for the viewer.
 * Pure, so it is unit-tested. The names come escaped from the server and are
 * only ever shown as text: they are split on "/" to make folders, never used
 * as paths.
 */
import type { ArchiveEntry } from '#lib/api/types.ts';

/** A folder of the archive, with what it holds at any depth. */
export interface ArchiveFolder {
	kind: 'folder';
	/** Unique in the tree: the key of its row and of its open state. */
	id: string;
	name: string;
	folders: ArchiveFolder[];
	files: ArchiveFile[];
	/** Bytes of the files inside, at any depth, once extracted. */
	size: number;
	/** Files inside, at any depth. */
	fileCount: number;
	/** Folders inside, at any depth. */
	folderCount: number;
	modifiedAt: string | null;
}

/** A file of the archive (a link or a device too: the archive says what). */
export interface ArchiveFile {
	kind: 'file';
	id: string;
	name: string;
	size: number;
	modifiedAt: string | null;
	encrypted: boolean;
}

/** One line of the tree on screen. */
export interface ArchiveRow {
	node: ArchiveFolder | ArchiveFile;
	/** 0 for what sits at the archive's root. */
	depth: number;
	open: boolean;
}

/**
 * The folders and the name of an entry: "/" separates them; empty and "."
 * parts (a leading "/", "./" from `tar -C dir .`) say nothing and are
 * dropped. ".." stays, shown as a folder named "..": the archive holds it.
 */
export function segments(name: string): string[] {
	return name.split('/').filter((part) => part !== '' && part !== '.');
}

function folder(id: string, name: string): ArchiveFolder {
	return {
		kind: 'folder',
		id,
		name,
		folders: [],
		files: [],
		size: 0,
		fileCount: 0,
		folderCount: 0,
		modifiedAt: null
	};
}

/**
 * The most folders the tree makes from the entries' paths: past it, the
 * rest of a path stays in one row, "/" included (one folder for a folder
 * entry, the name of a file). A hostile archive within the 4 MiB of names,
 * a thousand names of 2,000 nested folders, took 36 s and 900 MiB to build.
 */
export const MAX_FOLDERS = 50_000;

/**
 * The tree of a listing: the folders the entries name (listed or not), the
 * files in them, folders first then files, each sorted by name as the
 * collator says. The totals of a folder count everything below it.
 */
export function buildTree(
	entries: readonly ArchiveEntry[],
	collator: Intl.Collator = new Intl.Collator(undefined, { numeric: true })
): ArchiveFolder {
	const root = folder('d:', '');
	// Every folder, in order of creation, and the subfolders of each by
	// name: a path is never used as a key, so a deep one costs no more
	// than its length.
	const all: ArchiveFolder[] = [root];
	const children = new Map<ArchiveFolder, Map<string, ArchiveFolder>>();

	/** The subfolder of parent named part, made when missing and there is room. */
	function subfolder(
		parent: ArchiveFolder,
		part: string,
		room: boolean
	): ArchiveFolder | undefined {
		let byName = children.get(parent);
		const found = byName?.get(part);
		if (found || !room) return found;
		if (!byName) {
			byName = new Map();
			children.set(parent, byName);
		}
		const made = folder(parent === root ? `d:${part}` : `${parent.id}/${part}`, part);
		byName.set(part, made);
		all.push(made);
		parent.folders.push(made);
		return made;
	}

	/**
	 * The folder at parts, made with its parents when missing; past
	 * MAX_FOLDERS, the deepest one there is, with how many parts it takes.
	 */
	function folderAt(parts: readonly string[]): [ArchiveFolder, number] {
		let current = root;
		for (let i = 0; i < parts.length; i++) {
			const next = subfolder(current, parts[i], all.length <= MAX_FOLDERS);
			if (!next) return [current, i];
			current = next;
		}
		return [current, parts.length];
	}

	entries.forEach((entry, index) => {
		const parts = segments(entry.name);
		if (parts.length === 0) return;
		const path = entry.isDir ? parts : parts.slice(0, -1);
		const [parent, taken] = folderAt(path);
		// What folderAt could not make: one folder, or the file's name.
		const rest = parts.slice(taken).join('/');
		if (entry.isDir) {
			const f = taken === parts.length ? parent : subfolder(parent, rest, true);
			if (f) f.modifiedAt = entry.modifiedAt;
			return;
		}
		parent.files.push({
			kind: 'file',
			id: `f:${index}`,
			name: rest,
			size: entry.size,
			modifiedAt: entry.modifiedAt,
			encrypted: entry.encrypted
		});
	});

	// Totals and order, children before parents: the folders in reverse
	// order of creation, which never puts a parent before its child. No
	// recursion: a name can nest thousands of folders deep.
	for (let i = all.length - 1; i >= 0; i--) {
		const f = all[i];
		f.folders.sort((a, b) => collator.compare(a.name, b.name));
		f.files.sort((a, b) => collator.compare(a.name, b.name));
		f.size = f.files.reduce((sum, file) => sum + file.size, 0);
		f.fileCount = f.files.length;
		f.folderCount = f.folders.length;
		for (const child of f.folders) {
			f.size += child.size;
			f.fileCount += child.fileCount;
			f.folderCount += child.folderCount;
		}
	}
	return root;
}

/**
 * The folders open at first: a root that holds only one folder opens it,
 * and so on down, a few levels at most (an archive made of one folder,
 * "projet/", shows what is in it).
 */
export function initialOpen(root: ArchiveFolder, levels = 3): Set<string> {
	const open = new Set<string>();
	let current = root;
	for (let i = 0; i < levels && current.folders.length === 1 && current.files.length === 0; i++) {
		current = current.folders[0];
		open.add(current.id);
	}
	return open;
}

/**
 * The rows on screen, in order: each folder then, when open, what it holds.
 * At most `limit` rows; `more` says some were left out.
 */
export function visibleRows(
	root: ArchiveFolder,
	open: ReadonlySet<string>,
	limit: number
): { rows: ArchiveRow[]; more: boolean } {
	const rows: ArchiveRow[] = [];
	// A stack of what is left to show, last first.
	const stack: { node: ArchiveFolder | ArchiveFile; depth: number }[] = [];
	const pushChildren = (f: ArchiveFolder, depth: number) => {
		for (let i = f.files.length - 1; i >= 0; i--) stack.push({ node: f.files[i], depth });
		for (let i = f.folders.length - 1; i >= 0; i--) stack.push({ node: f.folders[i], depth });
	};
	pushChildren(root, 0);
	for (let item = stack.pop(); item; item = stack.pop()) {
		if (rows.length >= limit) return { rows, more: true };
		const { node, depth } = item;
		const isOpen = node.kind === 'folder' && open.has(node.id);
		rows.push({ node, depth, open: isOpen });
		if (isOpen) pushChildren(node as ArchiveFolder, depth + 1);
	}
	return { rows, more: false };
}
