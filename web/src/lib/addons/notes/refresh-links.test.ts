import { describe, expect, it } from 'vitest';
import { NotesStore } from './store.svelte.ts';
import type { LinkedFolder, NoteListQuery, NotesApi, NoteSummary } from './types';

function note(id: string, linkedFolders: LinkedFolder[] = []): NoteSummary {
	return {
		id,
		title: id,
		excerpt: '',
		notebookId: null,
		tagIds: [],
		pinned: false,
		created: '2026-11-01T09:00:00.000Z',
		updated: '2026-11-01T09:00:00.000Z',
		linkedFolders
	};
}

const folder = (trashed: boolean): LinkedFolder => ({
	nodeId: 'f1',
	name: 'Budget',
	path: '/Budget',
	trashed
});

/** A server that lists three notes, one per page ("p2" and "p3" are the cursors). */
function server(trashed: boolean) {
	const pages: Record<string, { notes: NoteSummary[]; nextCursor: string | null }> = {
		first: { notes: [note('a', [folder(trashed)])], nextCursor: 'p2' },
		p2: { notes: [note('b', [folder(trashed)])], nextCursor: 'p3' },
		p3: { notes: [note('c', [folder(trashed)])], nextCursor: null }
	};
	const asked: (string | undefined)[] = [];
	const api = {
		listNotes: async (q: NoteListQuery = {}) => {
			asked.push(q.cursor);
			return pages[q.cursor ?? 'first'];
		},
		notebooks: async () => ({ notebooks: [] }),
		tags: async () => ({ tags: [] })
	} as unknown as NotesApi;
	return { api, asked };
}

describe('NotesStore.refreshLinks', () => {
	it('refreshes the folders of every page on screen, not only the first', async () => {
		const live = server(false);
		const store = new NotesStore(live.api);
		await store.load();
		await store.loadMore(); // pages 1 and 2 on screen, the cursor is "p3"
		expect(store.notes.map((n) => n.id)).toEqual(['a', 'b']);

		const trashed = server(true);
		store.api.listNotes = trashed.api.listNotes;
		await store.refreshLinks();

		expect(store.notes.map((n) => n.linkedFolders[0].trashed)).toEqual([true, true]);
		// It stops at the cursor already reached: page 3 is not read.
		expect(trashed.asked).toEqual([undefined, 'p2']);
		expect(store.nextCursor).toBe('p3');
	});
});
