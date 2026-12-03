import { describe, expect, it } from 'vitest';
import { ApiError } from '#lib/api/client.ts';
import type { FileNode } from '#lib/api/types.ts';
import { inOverlay, shortcutFor, type KeyLike } from '#lib/shell/keys.ts';
import { dropKind } from './drag.svelte.ts';
import {
	isFileDrag,
	itemsFromDataTransfer,
	itemsFromEntries,
	itemsFromFiles,
	type FsEntry
} from './drop.ts';
import { fileErrorMessage, loadFailure, nameMessage } from './errors.ts';
import { canChange, canUpload, sameTarget } from './explorer.svelte.ts';
import {
	formatOf,
	fromNode,
	kindOf,
	moveBlock,
	neighbourAfterRemoval,
	type FileEntry
} from './model.ts';
import { createMockFiles } from '#lib/mock/files.ts';

const node = (patch: Partial<FileNode> = {}): FileNode => ({
	id: 'n1',
	spaceId: 4,
	parentId: null,
	name: 'IMG_4821.heic',
	isDir: false,
	size: 3_000_000,
	mime: 'image/heic',
	thumbnail: 'none',
	createdAt: '2026-11-10T08:00:00Z',
	modifiedAt: '2026-11-12T09:30:00Z',
	...patch
});

describe('fromNode', () => {
	it('maps a file to the kind, format, size and dates the views show', () => {
		const entry = fromNode(node());
		expect(entry).toMatchObject({
			id: 'n1',
			spaceId: 4,
			parentId: null,
			kind: 'image',
			format: 'HEIC',
			bytes: 3_000_000,
			name: 'IMG_4821.heic'
		});
		expect(entry.modifiedAt?.toISOString()).toBe('2026-11-12T09:30:00.000Z');
		expect(entry.createdAt?.toISOString()).toBe('2026-11-10T08:00:00.000Z');
		expect(entry.itemCount).toBeUndefined();
	});

	it('maps a folder: no size, no format, its live item count', () => {
		expect(
			fromNode(node({ name: 'Photos', isDir: true, size: 0, mime: '', childCount: 3 }))
		).toMatchObject({
			kind: 'folder',
			bytes: 0,
			format: '',
			itemCount: 3
		});
		expect(fromNode(node({ isDir: true, mime: '' })).itemCount).toBe(0);
	});

	it('knows the kind by extension first, then by media type, and falls back to a document', () => {
		expect(kindOf('a.PDF', '')).toBe('pdf');
		expect(kindOf('a.go', 'text/plain')).toBe('code');
		expect(kindOf('a.xlsx', '')).toBe('sheet');
		expect(kindOf('a.zip', '')).toBe('archive');
		expect(kindOf('movie', 'video/mp4')).toBe('video');
		expect(kindOf('scan', 'image/png')).toBe('image');
		expect(kindOf('Makefile', '')).toBe('doc');
		expect(kindOf('.bashrc', '')).toBe('doc');
		expect(formatOf('notes.md')).toBe('Markdown');
		expect(formatOf('a.tar.gz')).toBe('GZ');
		expect(formatOf('.bashrc')).toBe('');
	});
});

describe('moveBlock', () => {
	const entry = { id: 'a', spaceId: 1, parentId: 'p' };
	const target = (id: string | null, path: string[], spaceId = 1) => ({
		id,
		spaceId,
		path: path.map((p) => ({ id: p, name: p }))
	});

	it('lets a node go into another folder or to the root', () => {
		expect(moveBlock(entry, target('x', ['x']))).toBeNull();
		expect(moveBlock(entry, target(null, []))).toBeNull();
	});

	it('refuses the folder it is already in', () => {
		expect(moveBlock(entry, target('p', ['p']))).toBe('same_place');
		expect(moveBlock({ ...entry, parentId: null }, target(null, []))).toBe('same_place');
	});

	it('refuses itself and its own subfolders', () => {
		expect(moveBlock(entry, target('a', ['a']))).toBe('itself');
		expect(moveBlock(entry, target('c', ['a', 'b', 'c']))).toBe('inside_itself');
	});

	it('refuses another space', () => {
		expect(moveBlock(entry, target('x', ['x'], 2))).toBe('other_space');
	});
});

/* ---- Dropping files ---- */

const file = (name: string) => new File(['x'], name);

function fileEntry(path: string): FsEntry {
	const name = path.split('/').at(-1)!;
	return { isFile: true, isDirectory: false, fullPath: path, file: (ok) => ok(file(name)) };
}

/** A directory that gives its children `batchSize` at a time, as browsers do. */
function dirEntry(path: string, children: FsEntry[], batchSize = 2): FsEntry {
	return {
		isFile: false,
		isDirectory: true,
		fullPath: path,
		createReader() {
			let at = 0;
			return {
				readEntries(ok) {
					ok(children.slice(at, at + batchSize));
					at += batchSize;
				}
			};
		}
	};
}

describe('dropping files', () => {
	it('gives a single file its name as the relative path', async () => {
		const { items } = await itemsFromEntries([fileEntry('/report.pdf')]);
		expect(items.map((i) => i.relativePath)).toEqual(['report.pdf']);
		expect(items[0].file.name).toBe('report.pdf');
	});

	it('gives the files of a dropped folder their path inside it, all levels and all batches', async () => {
		const holidays = dirEntry('/Holidays', [
			fileEntry('/Holidays/a.jpg'),
			fileEntry('/Holidays/b.jpg'),
			fileEntry('/Holidays/c.jpg'),
			dirEntry('/Holidays/2026', [fileEntry('/Holidays/2026/beach.jpg')])
		]);
		const { items } = await itemsFromEntries([holidays, fileEntry('/notes.txt')]);
		expect(items.map((i) => i.relativePath)).toEqual([
			'Holidays/a.jpg',
			'Holidays/b.jpg',
			'Holidays/c.jpg',
			'Holidays/2026/beach.jpg',
			'notes.txt'
		]);
	});

	it('gives an empty folder as a folder, with no file', async () => {
		expect(await itemsFromEntries([dirEntry('/Empty', [])])).toEqual({
			items: [],
			folders: ['Empty']
		});
	});

	it('lists an empty subfolder but not the folder that holds it', async () => {
		const trip = dirEntry('/Trip', [
			fileEntry('/Trip/a.jpg'),
			dirEntry('/Trip/Empty', []),
			dirEntry('/Trip/Only', [dirEntry('/Trip/Only/Deep', [])])
		]);
		const { items, folders } = await itemsFromEntries([trip]);
		expect(items.map((i) => i.relativePath)).toEqual(['Trip/a.jpg']);
		expect(folders).toEqual(['Trip/Empty', 'Trip/Only/Deep']);
	});

	it('rejects when the browser cannot read a folder', async () => {
		const broken = {
			isFile: false,
			isDirectory: true,
			fullPath: '/Broken',
			createReader: () => ({
				readEntries: (_ok: unknown, fail?: (error: unknown) => void) =>
					fail?.(new Error('x'))
			})
		};
		await expect(itemsFromEntries([broken])).rejects.toThrow();
	});

	it('takes the entries of a drop before waiting, and falls back to the plain files', async () => {
		const withEntries = {
			items: [
				{ kind: 'file', webkitGetAsEntry: () => dirEntry('/D', [fileEntry('/D/x.txt')]) },
				{ kind: 'string', webkitGetAsEntry: () => null }
			],
			files: [file('ignored')]
		} as unknown as DataTransfer;
		expect((await itemsFromDataTransfer(withEntries)).items.map((i) => i.relativePath)).toEqual(
			['D/x.txt']
		);

		const noEntries = {
			items: [{ kind: 'file', webkitGetAsEntry: () => null }],
			files: [file('plain.txt')]
		} as unknown as DataTransfer;
		expect((await itemsFromDataTransfer(noEntries)).items.map((i) => i.relativePath)).toEqual([
			'plain.txt'
		]);
	});

	it('uses the path of a file picked inside a folder, else its name', () => {
		const inFolder = Object.assign(file('a.jpg'), { webkitRelativePath: 'Trip/a.jpg' });
		expect(itemsFromFiles([inFolder, file('b.jpg')]).map((i) => i.relativePath)).toEqual([
			'Trip/a.jpg',
			'b.jpg'
		]);
	});

	it('tells files from outside apart from a row of the explorer', () => {
		expect(isFileDrag(['Files'])).toBe(true);
		expect(isFileDrag(['application/x-orrby-node', 'text/plain'])).toBe(false);
	});
});

describe('what a drop zone does', () => {
	const entry: FileEntry = createMockFiles(new Date())[3];
	const row = { ...entry, id: 'a', spaceId: 1, parentId: 'p' };
	const folderZone = {
		move: { id: 'x', spaceId: 1, path: [{ id: 'x', name: 'x' }] },
		upload: { spaceId: 1, parentId: 'x' }
	};

	it('moves a dragged row into another folder, but not where it already is', () => {
		expect(dropKind(folderZone, { entry: row, types: [] })).toBe('move');
		expect(
			dropKind(
				{ ...folderZone, move: { id: 'p', spaceId: 1, path: [{ id: 'p', name: 'p' }] } },
				{ entry: row, types: [] }
			)
		).toBeNull();
		expect(dropKind({ ...folderZone, move: null }, { entry: row, types: [] })).toBeNull();
	});

	it('sends dragged files, and ignores them where nothing can be sent', () => {
		expect(dropKind(folderZone, { entry: null, types: ['Files'] })).toBe('upload');
		expect(
			dropKind({ ...folderZone, upload: null }, { entry: null, types: ['Files'] })
		).toBeNull();
		expect(dropKind(folderZone, { entry: null, types: ['text/plain'] })).toBeNull();
	});

	it('compares upload targets', () => {
		expect(sameTarget({ spaceId: 1, parentId: null }, { spaceId: 1, parentId: null })).toBe(
			true
		);
		expect(sameTarget({ spaceId: 1, parentId: 'a' }, { spaceId: 1, parentId: null })).toBe(
			false
		);
		expect(sameTarget({ spaceId: 1, parentId: null }, { spaceId: 2, parentId: null })).toBe(
			false
		);
	});
});

/* ---- Errors in the UI's words ---- */

describe('error messages', () => {
	const validation = (fields: Record<string, string>) =>
		new ApiError(422, 'validation', '', { fields: fields as never });

	it('says why a name was refused', () => {
		expect(fileErrorMessage(validation({ name: 'taken' }))).toBe(nameMessage('taken'));
		expect(nameMessage('taken')).toMatch(/already used/);
		expect(nameMessage('invalid')).toMatch(/“\/”/);
		expect(nameMessage('required')).not.toBe(nameMessage('too_long'));
	});

	it('tells the status apart', () => {
		const seen = new Set([
			fileErrorMessage(validation({ parentId: 'invalid' })),
			fileErrorMessage(new ApiError(404, 'not_found', '')),
			fileErrorMessage(new ApiError(403, 'forbidden', '')),
			fileErrorMessage(new ApiError(413, 'quota_exceeded', '')),
			fileErrorMessage(new ApiError(0, 'network', '')),
			fileErrorMessage(new ApiError(500, 'internal', ''))
		]);
		expect(seen.size).toBe(6);
		expect(fileErrorMessage(new Error('boom'))).toBe(
			fileErrorMessage(new ApiError(500, 'internal', ''))
		);
	});

	it('says a mounted space is read-only for a 501, in words of its own', () => {
		const text = fileErrorMessage(new ApiError(501, 'not_implemented', ''));
		expect(text).toMatch(/read-only/);
		expect(text).not.toBe(fileErrorMessage(new ApiError(500, 'internal', '')));
	});

	it('offers no change and no upload in a mounted space, whatever the access', () => {
		expect(canChange('full', 'mounted')).toBe(false);
		expect(canUpload('full', 'mounted')).toBe(false);
		expect(canChange('write', 'personal')).toBe(true);
		expect(canChange('read', 'shared')).toBe(false);
		expect(canUpload('write', 'shared')).toBe(true);
		expect(canUpload('read', 'personal')).toBe(false);
	});

	it('sorts a failed load into missing, forbidden or other', () => {
		expect(loadFailure(new ApiError(404, 'not_found', ''))).toBe('not_found');
		expect(loadFailure(new ApiError(403, 'forbidden', ''))).toBe('forbidden');
		expect(loadFailure(new ApiError(0, 'network', ''))).toBe('other');
		expect(loadFailure(new Error('x'))).toBe('other');
	});
});

describe('neighbourAfterRemoval', () => {
	it('gives the next row, the previous one at the end, nothing when alone or unknown', () => {
		expect(neighbourAfterRemoval(['a', 'b', 'c'], 'a')).toBe('b');
		expect(neighbourAfterRemoval(['a', 'b', 'c'], 'b')).toBe('c');
		expect(neighbourAfterRemoval(['a', 'b', 'c'], 'c')).toBe('b');
		expect(neighbourAfterRemoval(['a'], 'a')).toBeNull();
		expect(neighbourAfterRemoval(['a'], 'z')).toBeNull();
	});
});

/* ---- F2 and Delete ---- */

describe('F2 and Delete', () => {
	function press(key: string, init: Partial<KeyLike> = {}) {
		return shortcutFor({
			key,
			ctrlKey: false,
			metaKey: false,
			altKey: false,
			shiftKey: false,
			target: { tagName: 'BODY' },
			...init
		});
	}

	it('F2 renames and Delete trashes', () => {
		expect(press('F2')).toBe('rename');
		expect(press('Delete')).toBe('trash');
	});

	it('leaves them to a text field, a menu or a dialog', () => {
		expect(press('Delete', { target: { tagName: 'INPUT' } })).toBeNull();
		expect(press('F2', { target: { tagName: 'TEXTAREA' } })).toBeNull();
		const inDialog = { tagName: 'BUTTON', closest: () => ({}) } as unknown as KeyLike['target'];
		expect(inOverlay(inDialog)).toBe(true);
		expect(press('Delete', { target: inDialog })).toBeNull();
		expect(
			inOverlay({ tagName: 'BUTTON', closest: () => null } as unknown as KeyLike['target'])
		).toBe(false);
	});

	it('acts from a row of the list, not from the sidebar or a sort header', () => {
		const row = {
			tagName: 'BUTTON',
			closest: (selector: string) => (selector.includes('data-file-row') ? {} : null)
		} as unknown as KeyLike['target'];
		const elsewhere = { tagName: 'A', closest: () => null } as unknown as KeyLike['target'];
		expect(press('Delete', { target: row })).toBe('trash');
		expect(press('F2', { target: row })).toBe('rename');
		expect(press('Delete', { target: elsewhere })).toBeNull();
		expect(press('F2', { target: elsewhere })).toBeNull();
		expect(press('Delete', { target: null })).toBe('trash');
	});

	it('ignores them with a modifier', () => {
		expect(press('Delete', { shiftKey: true })).toBeNull();
		expect(press('F2', { ctrlKey: true })).toBeNull();
	});
});
