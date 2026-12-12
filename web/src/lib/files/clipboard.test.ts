import { describe, expect, it } from 'vitest';
import { clipboard } from './clipboard.svelte.ts';
import {
	COPY_BATCH,
	copyBatches,
	namesText,
	pasteAction,
	pastedFiles,
	pasteSource,
	screenshotName,
	type Clip,
	type ClipItem,
	type PasteItem
} from './clipboard.ts';

const item = (id: string, over: Partial<ClipItem> = {}): ClipItem => ({
	id,
	name: `${id}.txt`,
	kind: 'doc',
	spaceId: 1,
	parentId: 'src',
	bytes: 10,
	...over
});

const clip = (mode: Clip['mode'], ...items: ClipItem[]): Clip => ({ mode, items });

describe('pasteSource', () => {
	const held = clip('copy', item('a'));

	it('files copied on the computer win over what Orrby holds', () => {
		expect(pasteSource(true, held)).toBe('files');
		expect(pasteSource(true, null)).toBe('files');
	});

	it("falls back to Orrby's items, then to nothing", () => {
		expect(pasteSource(false, held)).toBe('items');
		expect(pasteSource(false, null)).toBe('none');
		expect(pasteSource(false, clip('cut'))).toBe('none');
	});
});

describe('pastedFiles', () => {
	const file = (name: string, size = 5, type = 'text/plain') =>
		new File([new Uint8Array(size)], name, { type });
	const entryOf = (f: File, directory = false): PasteItem => ({
		kind: 'file',
		getAsFile: () => f,
		webkitGetAsEntry: () => ({ isDirectory: directory })
	});

	it('keeps the files', () => {
		const a = file('a.txt');
		expect(pastedFiles([entryOf(a)])).toEqual({ files: [a], folders: 0 });
	});

	it('leaves a folder out and counts it, never sending it as an empty file', () => {
		const dir = file('Photos', 0, '');
		const result = pastedFiles([entryOf(dir, true), entryOf(file('b.txt'))]);
		expect(result.folders).toBe(1);
		expect(result.files.map((f) => f.name)).toEqual(['b.txt']);
	});

	it('trusts the entry: a folder is left out even when its file looks like a file', () => {
		const odd = file('Archive.2026', 5, 'text/plain');
		expect(pastedFiles([entryOf(odd, true)])).toEqual({ files: [], folders: 1 });
	});

	it('takes an empty file without a type or an extension for a folder, but not an empty text file', () => {
		const dir = file('Photos', 0, '');
		const empty = file('vide.txt', 0, 'text/plain');
		const noEntry = (f: File): PasteItem => ({ kind: 'file', getAsFile: () => f });
		const result = pastedFiles([noEntry(dir), noEntry(empty)]);
		expect(result.folders).toBe(1);
		expect(result.files).toEqual([empty]);
	});

	it('ignores what is not a file (text)', () => {
		const text: PasteItem = { kind: 'string', getAsFile: () => null };
		expect(pastedFiles([text])).toEqual({ files: [], folders: 0 });
	});
});

describe('screenshotName', () => {
	const now = new Date(2026, 11, 11, 14, 5, 33);

	it('renames the generic image.png in the language, with no colon', () => {
		expect(screenshotName({ name: 'image.png' }, now, 'fr')).toBe(
			'Capture 2026-12-11 14-05-33.png'
		);
		expect(screenshotName({ name: 'image.png' }, now, 'en')).toBe(
			'Screenshot 2026-12-11 14-05-33.png'
		);
	});

	it('keeps any other name', () => {
		expect(screenshotName({ name: 'plan.png' }, now, 'fr')).toBe('plan.png');
		expect(screenshotName({ name: 'rapport.pdf' }, now, 'fr')).toBe('rapport.pdf');
	});
});

describe('copyBatches', () => {
	it('cuts 300 ids into requests of 80 at most, in order', () => {
		const ids = Array.from({ length: 300 }, (_, index) => `n${index}`);
		const batches = copyBatches(ids);
		expect(batches.map((batch) => batch.length)).toEqual([80, 80, 80, 60]);
		expect(batches.flat()).toEqual(ids);
		expect(COPY_BATCH).toBe(80);
	});

	it('gives no request for nothing, and one for 80', () => {
		expect(copyBatches([])).toEqual([]);
		expect(copyBatches(Array.from({ length: 80 }, (_, i) => i))).toHaveLength(1);
	});
});

describe('pasteAction', () => {
	const target = { spaceId: 1, parentId: 'dst' };

	it('a copy copies, wherever it goes', () => {
		expect(pasteAction(clip('copy', item('a')), target)).toBe('copy');
		expect(pasteAction(clip('copy', item('a', { parentId: 'dst' })), target)).toBe('copy');
		expect(pasteAction(clip('copy', item('a', { spaceId: 2 })), target)).toBe('copy');
	});

	it('a cut moves', () => {
		expect(pasteAction(clip('cut', item('a')), target)).toBe('move');
	});

	it('a cut pasted where it came from moves nothing', () => {
		expect(pasteAction(clip('cut', item('a', { parentId: 'dst' })), target)).toBe('none');
		expect(
			pasteAction(clip('cut', item('a', { parentId: null })), { spaceId: 1, parentId: null })
		).toBe('none');
	});

	it('a cut from another space is refused, with a copy offered', () => {
		expect(pasteAction(clip('cut', item('a', { spaceId: 2 })), target)).toBe('other_space');
	});

	it('holds nothing: nothing', () => {
		expect(pasteAction(clip('cut'), target)).toBe('none');
	});
});

describe('namesText', () => {
	it('writes one name per line', () => {
		expect(namesText([{ name: 'a.txt' }, { name: 'b.txt' }])).toBe('a.txt\nb.txt');
	});
});

describe('the clipboard', () => {
	const entry = (id: string, over: Partial<ClipItem> = {}) => item(id, over);

	it('a copy replaces a cut, and the other way round', () => {
		clipboard.cut([entry('a')]);
		expect(clipboard.isCut('a')).toBe(true);
		clipboard.copy([entry('b')]);
		expect(clipboard.mode).toBe('copy');
		expect(clipboard.isCut('a')).toBe(false);
		expect(clipboard.isCut('b')).toBe(false);
		clipboard.clear();
		expect(clipboard.isEmpty).toBe(true);
		expect(clipboard.clip).toBeNull();
	});

	it('only a cut item is drawn faded; a folder holds no size', () => {
		clipboard.cut([entry('a'), entry('f', { kind: 'folder', bytes: 99 })]);
		expect(clipboard.isCut('a')).toBe(true);
		expect(clipboard.items[1].bytes).toBe(0);
		clipboard.clear();
	});

	it('takes items out one by one and keeps the others', () => {
		clipboard.cut([entry('a'), entry('b'), entry('c')]);
		clipboard.remove(['a', 'c']);
		expect(clipboard.items.map((i) => i.id)).toEqual(['b']);
		clipboard.clear();
	});
});
