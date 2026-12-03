import { describe, expect, it } from 'vitest';
import type { ArchiveEntry } from '#lib/api/types.ts';
import { buildTree, MAX_FOLDERS, type ArchiveFolder } from './archive.ts';

function file(name: string): ArchiveEntry {
	return { name, size: 1, isDir: false, modifiedAt: null, encrypted: false };
}

function dir(name: string): ArchiveEntry {
	return { name, size: 0, isDir: true, modifiedAt: '2025-06-14T09:30:00Z', encrypted: false };
}

/** The deepest folder, following the first subfolder. */
function deepest(root: ArchiveFolder): ArchiveFolder {
	let f = root;
	while (f.folders.length > 0) f = f.folders[0];
	return f;
}

describe('buildTree on hostile names', () => {
	it('makes at most MAX_FOLDERS folders, and keeps the rest of a path in one row', () => {
		const name = `${'a/'.repeat(MAX_FOLDERS + 5_000)}secret.txt`;
		const root = buildTree([file(name), file('b/top.txt'), dir('c/d/e')]);
		expect(root.folderCount).toBe(MAX_FOLDERS + 1);
		expect(root.fileCount).toBe(2);
		expect(deepest(root).files.map((f) => f.name)).toEqual([`${'a/'.repeat(5_000)}secret.txt`]);
		// No room for "b" and "c": the file and the folder sit at the root.
		expect(root.files.map((f) => f.name)).toEqual(['b/top.txt']);
		expect(root.folders.map((f) => [f.name, f.modifiedAt])).toEqual([
			['a', null],
			['c/d/e', '2025-06-14T09:30:00Z']
		]);
	});

	it('builds a thousand names of 2,000 nested folders quickly', () => {
		const entries = Array.from({ length: 1_000 }, (_, i) =>
			file(`${i}/${'a/'.repeat(2_000)}f`)
		);
		const start = performance.now();
		const root = buildTree(entries);
		expect(root.fileCount).toBe(1_000);
		expect(root.folderCount).toBeLessThanOrEqual(MAX_FOLDERS);
		// 36 s and 900 MiB before the limit; well under a second after.
		expect(performance.now() - start).toBeLessThan(5_000);
	});
});
