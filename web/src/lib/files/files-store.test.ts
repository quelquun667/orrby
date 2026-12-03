import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { createMockFiles } from '#lib/mock/files.ts';
import { FilesStore, LEAVE_MS } from './files.svelte.ts';

const NOW = new Date('2026-11-14T15:00:00Z');

function makeStore() {
	return new FilesStore(createMockFiles(NOW), () => 'en');
}

describe('FilesStore', () => {
	beforeEach(() => vi.useFakeTimers());
	afterEach(() => vi.useRealTimers());

	it('lists folders first and counts them', () => {
		const store = makeStore();
		expect(store.visible.slice(0, 3).map((e) => e.kind)).toEqual([
			'folder',
			'folder',
			'folder'
		]);
		expect(store.counts).toEqual({ folders: 3, files: 8 });
	});

	it('selects an entry and exposes it', () => {
		const store = makeStore();
		store.select('rapport');
		expect(store.selected?.name).toBe('rapport-annuel-2026.pdf');
		store.select(null);
		expect(store.selected).toBeNull();
	});

	it('flips the direction when the same column is clicked twice', () => {
		const store = makeStore();
		store.sortBy('name');
		expect(store.sort).toEqual({ key: 'name', direction: 'desc' });
		store.sortBy('size');
		expect(store.sort).toEqual({ key: 'size', direction: 'desc' });
	});

	it('filters by the search query', () => {
		const store = makeStore();
		store.query = 'lisbo';
		expect(store.visible.map((e) => e.id)).toEqual(['lisbonne']);
	});

	it('slides a row out, then removes it and clears the selection', () => {
		const store = makeStore();
		store.select('rapport');
		store.remove('rapport');
		expect(store.isLeaving('rapport')).toBe(true);
		expect(store.entries.some((e) => e.id === 'rapport')).toBe(true);
		vi.advanceTimersByTime(LEAVE_MS);
		expect(store.leavingIds.size).toBe(0);
		expect(store.entries.some((e) => e.id === 'rapport')).toBe(false);
		expect(store.selectedId).toBeNull();
	});

	it('keeps the selection when another entry is removed', () => {
		const store = makeStore();
		store.select('logo');
		store.remove('rapport');
		vi.advanceTimersByTime(LEAVE_MS);
		expect(store.selectedId).toBe('logo');
	});

	it('puts a deleted entry back where it was when Undo is pressed', () => {
		const store = makeStore();
		const before = store.entries.map((e) => e.id);
		const undo = store.remove('budget');
		vi.advanceTimersByTime(LEAVE_MS);
		expect(store.entries).toHaveLength(before.length - 1);
		undo?.();
		expect(store.entries.map((e) => e.id)).toEqual(before);
	});

	it('cancels the removal when Undo comes before the row has left', () => {
		const store = makeStore();
		const undo = store.remove('budget');
		undo?.();
		vi.advanceTimersByTime(LEAVE_MS * 2);
		expect(store.leavingIds.size).toBe(0);
		expect(store.entries.some((e) => e.id === 'budget')).toBe(true);
	});

	it('does not restore twice', () => {
		const store = makeStore();
		const undo = store.remove('notes');
		vi.advanceTimersByTime(LEAVE_MS);
		undo?.();
		undo?.();
		expect(store.entries.filter((e) => e.id === 'notes')).toHaveLength(1);
	});

	it('selects the entry again when Undo is pressed after it left', () => {
		const store = makeStore();
		store.select('rapport');
		const undo = store.remove('rapport');
		vi.advanceTimersByTime(LEAVE_MS);
		expect(store.selected).toBeNull();
		undo?.();
		expect(store.selectedId).toBe('rapport');
		expect(store.selected?.name).toBe('rapport-annuel-2026.pdf');
	});

	it('does not select an entry that was not selected when it is restored', () => {
		const store = makeStore();
		store.select('logo');
		const undo = store.remove('rapport');
		vi.advanceTimersByTime(LEAVE_MS);
		undo?.();
		expect(store.selectedId).toBe('logo');
	});

	it('keeps a newer selection when Undo is pressed', () => {
		const store = makeStore();
		store.select('rapport');
		const undo = store.remove('rapport');
		vi.advanceTimersByTime(LEAVE_MS);
		store.select('logo');
		undo?.();
		expect(store.selectedId).toBe('logo');
	});

	it('lets two quick deletes both leave, and Undo of the second keeps the first deleted', () => {
		const store = makeStore();
		store.remove('rapport');
		vi.advanceTimersByTime(LEAVE_MS / 2);
		const undoSecond = store.remove('budget');
		// Both rows are sliding out: the first one does not come back.
		expect(store.isLeaving('rapport')).toBe(true);
		expect(store.isLeaving('budget')).toBe(true);
		vi.advanceTimersByTime(LEAVE_MS / 2);
		expect(store.isLeaving('rapport')).toBe(false);
		expect(store.entries.some((e) => e.id === 'rapport')).toBe(false);
		expect(store.isLeaving('budget')).toBe(true);
		vi.advanceTimersByTime(LEAVE_MS / 2);
		expect(store.leavingIds.size).toBe(0);
		expect(store.entries.some((e) => e.id === 'budget')).toBe(false);
		undoSecond?.();
		expect(store.entries.some((e) => e.id === 'budget')).toBe(true);
		expect(store.entries.some((e) => e.id === 'rapport')).toBe(false);
	});

	it('keeps the first delete when Undo of the second comes before its row left', () => {
		const store = makeStore();
		store.remove('rapport');
		vi.advanceTimersByTime(LEAVE_MS / 2);
		const undoSecond = store.remove('budget');
		undoSecond?.();
		expect(store.isLeaving('budget')).toBe(false);
		expect(store.isLeaving('rapport')).toBe(true);
		vi.advanceTimersByTime(LEAVE_MS * 2);
		expect(store.entries.some((e) => e.id === 'rapport')).toBe(false);
		expect(store.entries.some((e) => e.id === 'budget')).toBe(true);
	});

	it('ignores an unknown id', () => {
		const store = makeStore();
		expect(store.remove('nope')).toBeNull();
		expect(store.leavingIds.size).toBe(0);
	});

	it('empties the list when every entry is deleted', () => {
		const store = makeStore();
		for (const entry of [...store.entries]) store.remove(entry.id);
		vi.advanceTimersByTime(LEAVE_MS);
		expect(store.entries).toHaveLength(0);
		expect(store.visible).toHaveLength(0);
	});
});
