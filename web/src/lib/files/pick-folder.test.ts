import { describe, expect, it } from 'vitest';
import { findConflicts, topLevel } from './conflicts.ts';
import { itemsFromFiles } from './drop.ts';
import { planUpload } from '#lib/upload/plan.ts';

/*
 * "Upload a folder": a folder picked with the browser's picker (files carrying
 * `webkitRelativePath`) becomes the same list of items and the same folder
 * tree as the same folder dropped, and a name already used is asked about.
 */
function picked(path: string, content = 'x'): File {
	const file = new File([content], path.split('/').at(-1) ?? path);
	Object.defineProperty(file, 'webkitRelativePath', { value: path });
	return file;
}

const plan = (files: File[], folders: string[] = []) => {
	const items = itemsFromFiles(files);
	return planUpload(
		items.map((item) => item.relativePath ?? item.file.name),
		items.map((item) => item.file.name),
		folders
	);
};

describe('the tree of a picked folder', () => {
	it('recreates each folder once, parents first, and puts each file in its own', () => {
		const result = plan([
			picked('Holidays/a.jpg'),
			picked('Holidays/2026/b.jpg'),
			picked('Holidays/2026/July/c.jpg'),
			picked('Holidays/2026/d.jpg')
		]);
		expect(result.folders.map((f) => [f.key, f.parentKey])).toEqual([
			['Holidays', ''],
			['Holidays/2026', 'Holidays'],
			['Holidays/2026/July', 'Holidays/2026']
		]);
		expect(result.files.map((f) => [f.name, f.folderKey])).toEqual([
			['a.jpg', 'Holidays'],
			['b.jpg', 'Holidays/2026'],
			['c.jpg', 'Holidays/2026/July'],
			['d.jpg', 'Holidays/2026']
		]);
	});

	it('only the top folder is renamed on a clash, the folders under it never are', () => {
		const result = plan([picked('Holidays/2026/b.jpg')]);
		expect(result.folders.map((f) => f.onConflict)).toEqual(['rename', 'error']);
	});

	it('a file picked alone stays in the target folder', () => {
		const items = itemsFromFiles([new File(['x'], 'a.txt')]);
		expect(items.map((item) => item.relativePath)).toEqual(['a.txt']);
		expect(plan([new File(['x'], 'a.txt')]).folders).toEqual([]);
	});

	it('keeps the empty folders it is given (a dropped folder with nothing in it)', () => {
		const result = plan([picked('Holidays/a.jpg')], ['Holidays/Empty']);
		expect(result.folders.map((f) => f.key)).toEqual(['Holidays', 'Holidays/Empty']);
	});
});

describe('a picked folder whose name is used', () => {
	it('is one conflict on the top folder, however many files it holds', () => {
		const items = itemsFromFiles([
			picked('Holidays/a.jpg'),
			picked('Holidays/2026/b.jpg'),
			picked('Notes/c.txt')
		]);
		const top = topLevel(items, []);
		expect(top.map((t) => t.name).sort()).toEqual(['Holidays', 'Notes']);
		const conflicts = findConflicts(top, [
			{ id: 'n1', name: 'Holidays', isDir: true, size: 0 }
		]);
		expect(conflicts.map((c) => c.incoming.name)).toEqual(['Holidays']);
	});
});
