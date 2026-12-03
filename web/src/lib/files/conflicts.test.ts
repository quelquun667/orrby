import { describe, expect, it } from 'vitest';
import type { UploadItem } from '#lib/upload/contract.ts';
import {
	collectAnswers,
	findConflicts,
	resolve,
	topLevel,
	type Answer,
	type Choice,
	type Existing
} from './conflicts.ts';

function item(relativePath: string, size = 10): UploadItem {
	const name = relativePath.split('/').at(-1) as string;
	return { file: new File([new Uint8Array(size)], name), relativePath };
}

const existing = (id: string, name: string, isDir = false, size = 5): Existing => ({
	id,
	name,
	isDir,
	size
});

describe('topLevel', () => {
	it('takes the file name, or the top folder of a dropped folder', () => {
		const result = topLevel([
			item('notes.txt'),
			item('Holidays/2026/a.jpg', 100),
			item('Holidays/b.jpg', 50)
		]);
		expect(result).toEqual([
			{ name: 'notes.txt', isDir: false, size: 10 },
			{ name: 'Holidays', isDir: true, size: 150 }
		]);
	});

	it('counts the dropped folders that hold no file', () => {
		expect(topLevel([], ['Empty', 'Other/Inner'])).toEqual([
			{ name: 'Empty', isDir: true, size: 0 },
			{ name: 'Other', isDir: true, size: 0 }
		]);
	});
});

describe('findConflicts', () => {
	it('finds the names already used, exactly', () => {
		const incoming = topLevel([item('a.txt'), item('b.txt'), item('Holidays/x.jpg')]);
		const conflicts = findConflicts(incoming, [
			existing('1', 'a.txt'),
			existing('2', 'B.TXT'),
			existing('3', 'Holidays', true)
		]);
		expect(conflicts.map((c) => c.incoming.name)).toEqual(['a.txt', 'Holidays']);
		expect(conflicts[1].existing.id).toBe('3');
	});

	it('finds nothing in an empty folder', () => {
		expect(findConflicts(topLevel([item('a.txt')]), [])).toEqual([]);
	});
});

describe('resolve', () => {
	const items = [item('a.txt'), item('b.txt'), item('Holidays/x.jpg'), item('Holidays/y/z.jpg')];
	const folders = ['Holidays/Empty', 'Other'];
	const conflicts = findConflicts(topLevel(items, folders), [
		existing('1', 'a.txt'),
		existing('2', 'b.txt'),
		existing('3', 'Holidays', true)
	]);

	it('skips an item and everything under it', () => {
		const answers = new Map<string, Choice>([
			['a.txt', 'skip'],
			['b.txt', 'keep'],
			['Holidays', 'skip']
		]);
		const result = resolve(items, folders, conflicts, answers);
		expect(result.items.map((i) => i.relativePath)).toEqual(['b.txt']);
		expect(result.folders).toEqual(['Other']);
		expect(result.skipped).toEqual(['a.txt', 'Holidays']);
	});

	it('lists the existing items to trash for "replace" and keeps what is sent', () => {
		const answers = new Map<string, Choice>([
			['a.txt', 'replace'],
			['b.txt', 'keep'],
			['Holidays', 'replace']
		]);
		const result = resolve(items, folders, conflicts, answers);
		expect(result.replaced.map((e) => e.id)).toEqual(['1', '3']);
		expect(result.items).toHaveLength(4);
	});

	it('changes nothing for "keep both"', () => {
		const answers = new Map<string, Choice>(conflicts.map((c) => [c.incoming.name, 'keep']));
		const result = resolve(items, folders, conflicts, answers);
		expect(result).toMatchObject({ items, folders, replaced: [], skipped: [] });
	});
});

describe('collectAnswers', () => {
	const conflicts = findConflicts(topLevel([item('a.txt'), item('b.txt'), item('c.txt')]), [
		existing('1', 'a.txt'),
		existing('2', 'b.txt'),
		existing('3', 'c.txt')
	]);

	it('asks one at a time, in order, saying how many come after', async () => {
		const asked: [string, number][] = [];
		const replies: Answer[] = [
			{ choice: 'replace', all: false },
			{ choice: 'skip', all: false },
			{ choice: 'keep', all: false }
		];
		const answers = await collectAnswers(conflicts, async (c, remaining) => {
			asked.push([c.incoming.name, remaining]);
			return replies.shift() as Answer;
		});
		expect(asked).toEqual([
			['a.txt', 2],
			['b.txt', 1],
			['c.txt', 0]
		]);
		expect([...answers]).toEqual([
			['a.txt', 'replace'],
			['b.txt', 'skip'],
			['c.txt', 'keep']
		]);
	});

	it('stops asking after "apply to all"', async () => {
		let asks = 0;
		const answers = await collectAnswers(conflicts, async () => {
			asks++;
			return { choice: 'skip', all: true };
		});
		expect(asks).toBe(1);
		expect([...answers.values()]).toEqual(['skip', 'skip', 'skip']);
	});
});
