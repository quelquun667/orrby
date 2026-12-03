import { describe, expect, it } from 'vitest';
import type { ArchiveEntry } from '#lib/api/types.ts';
import { buildTree, initialOpen, segments, visibleRows } from './archive.ts';

function file(name: string, size = 1, extra: Partial<ArchiveEntry> = {}): ArchiveEntry {
	return { name, size, isDir: false, modifiedAt: null, encrypted: false, ...extra };
}

function dir(name: string, modifiedAt: string | null = null): ArchiveEntry {
	return { name, size: 0, isDir: true, modifiedAt, encrypted: false };
}

const collator = new Intl.Collator('en', { numeric: true });

describe('segments', () => {
	it('splits on "/" and drops the parts that say nothing', () => {
		expect(segments('Photos 2025/Janvier/IMG_0001.jpg')).toEqual([
			'Photos 2025',
			'Janvier',
			'IMG_0001.jpg'
		]);
		expect(segments('./site/index.html')).toEqual(['site', 'index.html']);
		expect(segments('/etc//passwd')).toEqual(['etc', 'passwd']);
		expect(segments('.')).toEqual([]);
		// ".." is what the archive holds: it is shown, never followed.
		expect(segments('../../etc/passwd')).toEqual(['..', '..', 'etc', 'passwd']);
		// A backslash is a character of the name, as the server sends it.
		expect(segments('C:\\Windows\\evil.dll')).toEqual(['C:\\Windows\\evil.dll']);
	});
});

describe('buildTree', () => {
	it('makes the folders the names imply, folders first, sorted, with their totals', () => {
		const root = buildTree(
			[
				file('README.txt', 2048),
				dir('Photos 2025', '2025-03-01T10:00:00Z'),
				file('Photos 2025/IMG_10.jpg', 300),
				file('Photos 2025/IMG_9.jpg', 200),
				file('Documents/2024/facture.pdf', 50, { encrypted: true }),
				file('Documents/a.txt', 5)
			],
			collator
		);
		expect(root.folders.map((f) => f.name)).toEqual(['Documents', 'Photos 2025']);
		expect(root.files.map((f) => f.name)).toEqual(['README.txt']);
		expect(root).toMatchObject({ size: 2603, fileCount: 5, folderCount: 3 });
		const [documents, photos] = root.folders;
		expect(documents).toMatchObject({
			size: 55,
			fileCount: 2,
			folderCount: 1,
			modifiedAt: null
		});
		expect(documents.folders[0]).toMatchObject({ name: '2024', size: 50, fileCount: 1 });
		expect(documents.folders[0].files[0].encrypted).toBe(true);
		// Numbers in names sort as numbers.
		expect(photos.files.map((f) => f.name)).toEqual(['IMG_9.jpg', 'IMG_10.jpg']);
		expect(photos.modifiedAt).toBe('2025-03-01T10:00:00Z');
	});

	it('keeps a file and a folder of the same name apart, and every duplicate', () => {
		const root = buildTree([file('a'), file('a/b'), file('c'), file('c')], collator);
		expect(root.folders.map((f) => f.name)).toEqual(['a']);
		expect(root.files.map((f) => f.name)).toEqual(['a', 'c', 'c']);
		expect(new Set(root.files.map((f) => f.id)).size).toBe(3);
	});

	it('skips entries without a name, and nests deep names without recursion', () => {
		const deep = Array.from({ length: 20000 }, (_, i) => `d${i}`).join('/') + '/leaf';
		const root = buildTree([dir('.'), dir('/'), file(deep, 7)], collator);
		expect(root.fileCount).toBe(1);
		expect(root.folderCount).toBe(20000);
		expect(root.folders[0].size).toBe(7);
	});

	it('is empty for an empty archive', () => {
		expect(buildTree([], collator)).toMatchObject({ size: 0, fileCount: 0, folderCount: 0 });
	});
});

describe('initialOpen and visibleRows', () => {
	const root = buildTree(
		[
			file('projet/src/main.go', 10),
			file('projet/src/util.go', 20),
			file('projet/README.md', 5)
		],
		collator
	);

	it('opens a lone top folder, and stops where there is a choice', () => {
		expect([...initialOpen(root)]).toEqual(['d:projet']);
		const flat = buildTree([file('a.txt'), file('b/c.txt')], collator);
		expect(initialOpen(flat).size).toBe(0);
		const chain = buildTree([file('a/b/c/d/e/f.txt')], collator);
		expect([...initialOpen(chain)]).toEqual(['d:a', 'd:a/b', 'd:a/b/c']);
	});

	it('lists each folder then, when open, what it holds', () => {
		const shown = (open: string[], limit = 100) =>
			visibleRows(root, new Set(open), limit).rows.map(
				(r) => `${'  '.repeat(r.depth)}${r.node.name}${r.open ? ' (open)' : ''}`
			);
		expect(shown([])).toEqual(['projet']);
		expect(shown(['d:projet'])).toEqual(['projet (open)', '  src', '  README.md']);
		expect(shown(['d:projet', 'd:projet/src'])).toEqual([
			'projet (open)',
			'  src (open)',
			'    main.go',
			'    util.go',
			'  README.md'
		]);
		// A folder open below a closed one stays hidden.
		expect(shown(['d:projet/src'])).toEqual(['projet']);
	});

	it('stops at the limit and says more are left', () => {
		const many = buildTree(
			Array.from({ length: 50 }, (_, i) => file(`f${i}`)),
			collator
		);
		const { rows, more } = visibleRows(many, new Set(), 20);
		expect(rows).toHaveLength(20);
		expect(more).toBe(true);
		expect(visibleRows(many, new Set(), 50).more).toBe(false);
	});
});
