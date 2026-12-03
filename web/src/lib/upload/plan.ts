/*
 * Folder planning: which folders a list of relative paths needs, and which
 * folder each file goes into. Pure, so the queue and the tests share it.
 */

/** A folder to create. `key` is its path from the drop ("Holidays/2026"). */
export interface PlannedFolder {
	key: string;
	name: string;
	/** The key of the folder it goes into; '' is the folder the files were dropped on. */
	parentKey: string;
	/** The top folder of a drop takes "name (2)" when the name is used; the others never clash. */
	onConflict: 'rename' | 'error';
}

/** A file and the folder it goes into. */
export interface PlannedFile {
	/** Its position in the list given to `planUpload`. */
	index: number;
	/** The file name, the last segment of its path. */
	name: string;
	/** The key of its folder; '' is the drop target itself. */
	folderKey: string;
}

export interface UploadPlan {
	/** Parents always come before their children. */
	folders: PlannedFolder[];
	files: PlannedFile[];
}

/** The segments of a path, without empty or "." parts ("a//b/./c" gives a, b, c). */
export function splitPath(path: string): string[] {
	return path.split('/').filter((part) => part !== '' && part !== '.');
}

/**
 * `paths[i]` is the relative path of the i-th file; `fallbackNames[i]` is its
 * own name, used when the path has no usable segment. Each folder appears once,
 * in order of first use, and only the top level ones are renamed on a clash.
 */
export function planUpload(
	paths: readonly string[],
	fallbackNames: readonly string[],
	folderPaths: readonly string[] = []
): UploadPlan {
	const folders = new Map<string, PlannedFolder>();
	const files: PlannedFile[] = [];
	/** Plans the folders of a path, parents first; returns the key of the last one ('' for none). */
	const plan = (segments: string[]): string => {
		let parentKey = '';
		for (const segment of segments) {
			const key = parentKey === '' ? segment : `${parentKey}/${segment}`;
			if (!folders.has(key)) {
				folders.set(key, {
					key,
					name: segment,
					parentKey,
					onConflict: parentKey === '' ? 'rename' : 'error'
				});
			}
			parentKey = key;
		}
		return parentKey;
	};
	paths.forEach((path, index) => {
		const segments = splitPath(path);
		if (segments.length === 0) segments.push(fallbackNames[index] ?? '');
		const name = segments.pop() as string;
		const parentKey = plan(segments);
		files.push({ index, name, folderKey: parentKey });
	});
	// Folders with no file in them, after the files' own so those keep their order.
	for (const path of folderPaths) plan(splitPath(path));
	return { folders: [...folders.values()], files };
}

/** True when `key` is `ancestor` or lies inside it. */
export function isWithin(key: string, ancestor: string): boolean {
	return key === ancestor || key.startsWith(`${ancestor}/`);
}
