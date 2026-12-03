import { describe, expect, it } from 'vitest';
import * as m from '#lib/paraglide/messages.js';
import type { UploadItem } from '#lib/upload/contract.ts';
import { metadataOf } from '#lib/upload/tus-engine.ts';
import {
	findConflicts,
	keepsVersions,
	markInPlace,
	resolve,
	topLevel,
	type Choice,
	type Existing
} from './conflicts.ts';

/*
 * "Replace" when the space keeps old versions (owner's decision,
 * 2026-11-19): a file replacing a file is sent with the id of the old one,
 * which the server gives the new content; anything else replaced still goes
 * to the trash first.
 */

function item(relativePath: string, size = 10): UploadItem {
	const name = relativePath.split('/').at(-1) as string;
	return { file: new File([new Uint8Array(size)], name), relativePath };
}

const existing = (id: string, name: string, isDir = false): Existing => ({
	id,
	name,
	isDir,
	size: 5
});

describe('keepsVersions', () => {
	it('follows the history flag of the space, the one the server decides on', () => {
		expect(keepsVersions({ history: true })).toBe(true);
		expect(keepsVersions({ history: false })).toBe(false);
		expect(keepsVersions(undefined)).toBe(false);
		expect(keepsVersions(null)).toBe(false);
	});
});

describe('replace in place', () => {
	const items = [item('notes.txt'), item('Photos/a.jpg'), item('cv.pdf'), item('report.pdf')];
	const folder = [
		existing('n1', 'notes.txt'),
		existing('p1', 'Photos', true),
		existing('c1', 'cv.pdf', true), // a folder of that name
		existing('r1', 'report.pdf')
	];
	const all = (choice: Choice) =>
		new Map(['notes.txt', 'Photos', 'cv.pdf', 'report.pdf'].map((name) => [name, choice]));

	it('marks only a file replacing a file, and only when versions are kept', () => {
		const found = findConflicts(topLevel(items), folder);
		expect(markInPlace(found, true).map((c) => c.inPlace)).toEqual([true, false, false, true]);
		expect(markInPlace(found, false).map((c) => c.inPlace)).toEqual([
			false,
			false,
			false,
			false
		]);
	});

	it('names the old file in the item instead of trashing it', () => {
		const conflicts = markInPlace(findConflicts(topLevel(items), folder), true);
		const result = resolve(items, [], conflicts, all('replace'));
		expect(result.replaced.map((e) => e.id)).toEqual(['p1', 'c1']);
		expect(result.versioned.map((e) => e.id)).toEqual(['n1', 'r1']);
		expect(result.items.map((i) => [i.relativePath, i.replaceId])).toEqual([
			['notes.txt', 'n1'],
			['Photos/a.jpg', undefined],
			['cv.pdf', undefined],
			['report.pdf', 'r1']
		]);
	});

	it('trashes as before without versions', () => {
		const conflicts = markInPlace(findConflicts(topLevel(items), folder), false);
		const result = resolve(items, [], conflicts, all('replace'));
		expect(result.replaced.map((e) => e.id)).toEqual(['n1', 'p1', 'c1', 'r1']);
		expect(result.versioned).toEqual([]);
		expect(result.items.every((i) => i.replaceId === undefined)).toBe(true);
	});

	it('leaves "Keep both" and "Skip" as they were', () => {
		const conflicts = markInPlace(findConflicts(topLevel(items), folder), true);
		const keep = resolve(items, [], conflicts, all('keep'));
		expect(keep).toMatchObject({ replaced: [], versioned: [], skipped: [] });
		expect(keep.items.every((i) => i.replaceId === undefined)).toBe(true);
		const skip = resolve(items, [], conflicts, all('skip'));
		expect(skip.items).toEqual([]);
		expect(skip.versioned).toEqual([]);
	});

	it('sends the id in the tus metadata', () => {
		const job = {
			file: new File(['x'], 'a.txt'),
			filename: 'a.txt',
			spaceId: 3,
			parentId: null
		};
		expect(metadataOf({ ...job, replaceId: 'n1' })).toEqual({
			spaceId: '3',
			filename: 'a.txt',
			replaceId: 'n1'
		});
		expect(metadataOf(job)).not.toHaveProperty('replaceId');
	});
});

describe('the hint texts', () => {
	it('say where the old item goes, in French and English', () => {
		expect(m.conflict_replace_hint_version({}, { locale: 'fr' })).toContain('historique');
		expect(m.conflict_replace_hint_version({}, { locale: 'en' })).toContain('history');
		expect(m.conflict_replace_hint({}, { locale: 'fr' })).toContain('corbeille');
		expect(m.conflict_replace_hint({}, { locale: 'en' })).toContain('trash');
	});
});
