import { describe, expect, it } from 'vitest';
import { MAX_SHARE_ENTRIES, type ShareEntryView } from '../../addons/shared/sharing';
import {
	addEntry,
	changeCount,
	idsOf,
	isDirty,
	removeEntry,
	sameEntries,
	setLevel,
	sorted,
	toRequest,
	type Draft
} from './model.ts';

const entry = (
	kind: 'user' | 'group',
	id: number,
	name: string,
	level: 'read' | 'edit' = 'read'
): ShareEntryView => ({ kind, id, name, level, disabled: false, directoryMissing: false });

const saved: Draft = [entry('group', 1, 'Famille'), entry('user', 3, 'kim', 'edit')];

describe('the draft of a sharing', () => {
	it('is clean when nothing changed, and when a change is undone', () => {
		expect(isDirty(saved, saved)).toBe(false);
		const added = addEntry(saved, { kind: 'user', id: 9, name: 'lea' });
		expect(isDirty(saved, added)).toBe(true);
		expect(isDirty(saved, removeEntry(added, { kind: 'user', id: 9 }))).toBe(false);
		const changed = setLevel(saved, { kind: 'user', id: 3 }, 'read');
		expect(isDirty(saved, changed)).toBe(true);
		expect(isDirty(saved, setLevel(changed, { kind: 'user', id: 3 }, 'edit'))).toBe(false);
	});

	it('is the same in any order, and a person is not a group of the same id', () => {
		expect(sameEntries(saved, [...saved].reverse())).toBe(true);
		expect(sameEntries([entry('user', 1, 'a')], [entry('group', 1, 'a')])).toBe(false);
	});

	it('counts what differs: added, removed, another level', () => {
		expect(changeCount(saved, saved)).toBe(0);
		let draft = addEntry(saved, { kind: 'user', id: 9, name: 'lea' });
		expect(changeCount(saved, draft)).toBe(1);
		draft = removeEntry(draft, { kind: 'group', id: 1 });
		draft = setLevel(draft, { kind: 'user', id: 3 }, 'read');
		expect(changeCount(saved, draft)).toBe(3);
	});

	it('keeps groups first, then names, and never adds the same one twice', () => {
		const draft = addEntry(addEntry(saved, { kind: 'user', id: 9, name: 'alex' }), {
			kind: 'user',
			id: 9,
			name: 'alex'
		});
		expect(draft.map((e) => `${e.kind}:${e.id}`)).toEqual(['group:1', 'user:9', 'user:3']);
		expect(sorted([entry('user', 1, 'b'), entry('group', 2, 'z')])[0].kind).toBe('group');
	});

	it('refuses an entry past the limit of 200', () => {
		const full: Draft = Array.from({ length: MAX_SHARE_ENTRIES }, (_, i) =>
			entry('user', i + 1, `u${i}`)
		);
		expect(addEntry(full, { kind: 'user', id: 999, name: 'late' })).toBe(full);
	});

	it('sends ids and levels only, and the ids of persons and groups apart', () => {
		expect(toRequest(saved)).toEqual({
			entries: [
				{ kind: 'group', id: 1, level: 'read' },
				{ kind: 'user', id: 3, level: 'edit' }
			]
		});
		expect(idsOf(saved)).toEqual({ user: [3], group: [1] });
	});
});
