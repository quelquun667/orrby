import { describe, expect, it, vi } from 'vitest';
import { ApiError } from '#lib/api/client.ts';
import { createNotesApi, NOTES_BASE } from './client';
import { createMockNotesApi } from './mock';

describe('Notes client', () => {
	it('calls the routes of the contract', async () => {
		const calls: string[] = [];
		const fetchFn = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
			calls.push(
				`${init?.method} ${String(input)}${init?.body ? ` ${String(init.body)}` : ''}`
			);
			return new Response(init?.method === 'DELETE' || init?.method === 'PUT' ? null : '{}', {
				status: init?.method === 'DELETE' || init?.method === 'PUT' ? 204 : 200
			});
		});
		const api = createNotesApi(fetchFn as typeof fetch);
		await api.listNotes({ sort: 'title', notebook: 'none', limit: 10 });
		await api.updateNote('42', { notebookId: null });
		await api.linkNote('42', 'a/b');
		await api.unlinkNote('42', 7);
		await api.searchNotes('é "x"');
		await api.renameTag(3, 'idées');
		expect(calls).toEqual([
			`GET ${NOTES_BASE}/notes?sort=title&notebook=none&limit=10`,
			`PATCH ${NOTES_BASE}/notes/42 {"notebookId":null}`,
			`PUT ${NOTES_BASE}/notes/42/links/a%2Fb`,
			`DELETE ${NOTES_BASE}/notes/42/links/7`,
			`GET ${NOTES_BASE}/search?q=%C3%A9+%22x%22`,
			`PATCH ${NOTES_BASE}/tags/3 {"name":"idées"}`
		]);
	});

	it('turns an error answer into an ApiError', async () => {
		const fetchFn = async () =>
			new Response(
				JSON.stringify({ error: { code: 'notes_name_taken', message: 'taken' } }),
				{ status: 409 }
			);
		await expect(createNotesApi(fetchFn).createTag('urgent')).rejects.toMatchObject({
			status: 409,
			code: 'notes_name_taken'
		});
	});
});

describe('in-memory Notes API', () => {
	it('lists pinned first, then by the sort, with a cursor', async () => {
		const api = createMockNotesApi();
		const first = await api.listNotes({ sort: 'title', limit: 2 });
		expect(first.notes[0].pinned).toBe(true);
		expect(first.nextCursor).not.toBeNull();
		const rest = await api.listNotes({ sort: 'title', limit: 2, cursor: first.nextCursor! });
		expect([...first.notes, ...rest.notes]).toHaveLength(4);
		expect((await api.listNotes({ notebook: 'none' })).notes.map((n) => n.id)).toEqual([
			'1732050807'
		]);
	});

	it('follows the rules of the server', async () => {
		const api = createMockNotesApi();
		await expect(api.createTag('URGENT')).rejects.toBeInstanceOf(ApiError);
		await expect(api.getNote('nope')).rejects.toMatchObject({ status: 404, code: 'not_found' });
		await expect(api.createNote({ body: 'x'.repeat(1024 * 1024 + 1) })).rejects.toMatchObject({
			status: 413
		});
		const note = await api.createNote({ title: 'Courses', body: 'Pain, lait', tagIds: [2, 2] });
		expect(note.tagIds).toEqual([2]);
		expect((await api.searchNotes('etre')).notes.map((n) => n.title)).toEqual([
			'Vacances à Étretat'
		]);
		expect((await api.searchNotes('"*" NEAR')).notes).toEqual([]);
		await api.deleteNotebook(2);
		expect((await api.getNote('2718281828')).notebookId).toBeNull();
	});
});
