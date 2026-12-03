import type { UploadItem } from '#lib/upload/contract.ts';

/*
 * What a drop onto the explorer carries, as the upload queue wants it: the
 * files, each with its path inside a dropped folder ("Holidays/2026/a.jpg"),
 * or just its name for a single file.
 */

/** The part of the browser's FileSystemEntry that is used here. */
export interface FsEntry {
	isFile: boolean;
	isDirectory: boolean;
	fullPath: string;
	file?(success: (file: File) => void, failure?: (error: unknown) => void): void;
	createReader?(): {
		readEntries(
			success: (entries: FsEntry[]) => void,
			failure?: (error: unknown) => void
		): void;
	};
}

/** True when the drag carries files from outside the page (not a row of the explorer). */
export function isFileDrag(types: readonly string[]): boolean {
	return types.includes('Files');
}

const relative = (path: string) => path.replace(/^\/+/, '');

/** What a drop carries: the files, and the folders that hold no file (they are created all the same). */
export interface DropContents {
	items: UploadItem[];
	/** Paths of the dropped folders that hold nothing ("Holidays/Empty"). */
	folders: string[];
}

async function collect(entry: FsEntry, into: DropContents): Promise<void> {
	if (entry.isFile && entry.file) {
		const read = entry.file.bind(entry);
		const file = await new Promise<File>((resolve, reject) => read(resolve, reject));
		into.items.push({ file, relativePath: relative(entry.fullPath) || file.name });
	} else if (entry.isDirectory && entry.createReader) {
		const reader = entry.createReader();
		let empty = true;
		// A directory is read in batches: keep asking until one comes back empty.
		for (;;) {
			const batch = await new Promise<FsEntry[]>((resolve, reject) =>
				reader.readEntries(resolve, reject)
			);
			if (batch.length === 0) break;
			empty = false;
			for (const child of batch) await collect(child, into);
		}
		const path = relative(entry.fullPath);
		if (empty && path !== '') into.folders.push(path);
	}
}

/** The files under dropped entries, in order, and the empty folders. Rejects when the browser cannot read them. */
export async function itemsFromEntries(entries: readonly FsEntry[]): Promise<DropContents> {
	const contents: DropContents = { items: [], folders: [] };
	for (const entry of entries) await collect(entry, contents);
	return contents;
}

/** Files picked with a file input: their name, or their path when a folder was picked. */
export function itemsFromFiles(files: ArrayLike<File>): UploadItem[] {
	return Array.from(files, (file) => ({
		file,
		relativePath: file.webkitRelativePath || file.name
	}));
}

/**
 * The items of a drop. Call it straight from the drop handler: the browser
 * empties the drop data once the handler has returned, so the entries are
 * taken before the first wait.
 */
export function itemsFromDataTransfer(
	data: Pick<DataTransfer, 'items' | 'files'>
): Promise<DropContents> {
	const entries: FsEntry[] = [];
	for (const item of Array.from(data.items ?? [])) {
		if (item.kind !== 'file') continue;
		const entry = item.webkitGetAsEntry?.() as FsEntry | null | undefined;
		if (entry) entries.push(entry);
	}
	if (entries.length === 0)
		return Promise.resolve({ items: itemsFromFiles(data.files), folders: [] });
	return itemsFromEntries(entries);
}
