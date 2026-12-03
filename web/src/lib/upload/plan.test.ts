import { describe, expect, it } from 'vitest';
import { isWithin, planUpload, splitPath } from './plan.ts';

describe('splitPath', () => {
	it('drops empty and "." segments', () => {
		expect(splitPath('a//b/./c')).toEqual(['a', 'b', 'c']);
		expect(splitPath('')).toEqual([]);
	});
});

describe('planUpload', () => {
	it('plans no folder for single files', () => {
		const plan = planUpload(['a.txt', 'b.txt'], ['a.txt', 'b.txt']);
		expect(plan.folders).toEqual([]);
		expect(plan.files).toEqual([
			{ index: 0, name: 'a.txt', folderKey: '' },
			{ index: 1, name: 'b.txt', folderKey: '' }
		]);
	});

	it('creates each folder once, parents first, in order of first use', () => {
		const plan = planUpload(
			[
				'Holidays/2026/beach.jpg',
				'Holidays/2026/sun.jpg',
				'Holidays/notes.txt',
				'Holidays/2025/a.jpg'
			],
			[]
		);
		expect(plan.folders.map((folder) => folder.key)).toEqual([
			'Holidays',
			'Holidays/2026',
			'Holidays/2025'
		]);
		expect(plan.folders[1]).toMatchObject({ name: '2026', parentKey: 'Holidays' });
	});

	it('renames on a clash only the top folder of a drop', () => {
		const plan = planUpload(['Holidays/2026/a.jpg', 'Work/b.txt'], []);
		expect(plan.folders.map((folder) => [folder.key, folder.onConflict])).toEqual([
			['Holidays', 'rename'],
			['Holidays/2026', 'error'],
			['Work', 'rename']
		]);
	});

	it('maps each file to its own folder and keeps the order of the list', () => {
		const plan = planUpload(['A/x.txt', 'top.txt', 'A/B/y.txt'], []);
		expect(plan.files).toEqual([
			{ index: 0, name: 'x.txt', folderKey: 'A' },
			{ index: 1, name: 'top.txt', folderKey: '' },
			{ index: 2, name: 'y.txt', folderKey: 'A/B' }
		]);
	});

	it('keeps two folders of the same name apart by their path', () => {
		const plan = planUpload(['A/img/1.jpg', 'B/img/2.jpg'], []);
		expect(plan.folders.map((folder) => folder.key)).toEqual(['A', 'A/img', 'B', 'B/img']);
		expect(plan.files.map((file) => file.folderKey)).toEqual(['A/img', 'B/img']);
	});

	it('falls back to the file name when the path is empty', () => {
		expect(planUpload([''], ['photo.jpg']).files).toEqual([
			{ index: 0, name: 'photo.jpg', folderKey: '' }
		]);
	});
});

describe('planUpload with empty folders', () => {
	it('plans a folder with no file, and the parents it needs', () => {
		const plan = planUpload([], [], ['Trip/Empty']);
		expect(plan.files).toEqual([]);
		expect(plan.folders.map((f) => [f.key, f.parentKey, f.onConflict])).toEqual([
			['Trip', '', 'rename'],
			['Trip/Empty', 'Trip', 'error']
		]);
	});

	it('shares the folders of the files with the empty ones', () => {
		const plan = planUpload(['Trip/a.jpg'], ['a.jpg'], ['Trip/Empty']);
		expect(plan.folders.map((f) => f.key)).toEqual(['Trip', 'Trip/Empty']);
	});
});

describe('isWithin', () => {
	it('matches a folder and what is inside it, not a sibling with the same prefix', () => {
		expect(isWithin('A/B', 'A')).toBe(true);
		expect(isWithin('A', 'A')).toBe(true);
		expect(isWithin('AB', 'A')).toBe(false);
	});
});
