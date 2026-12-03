/*
 * The real client of the Notes API (types.ts): `fetch` against the Go
 * server, errors as ApiError like the core client.
 */
import { API_BASE, ApiError, parseError, query } from '#lib/api/client.ts';
import type { NotesApi } from './types';

/** Where the Notes routes live. */
export const NOTES_BASE = `${API_BASE}/addons/notes`;

export function createNotesApi(
	fetchFn: typeof fetch = (input, init) => fetch(input, init),
	base: string = NOTES_BASE
): NotesApi {
	async function request<T>(method: string, path: string, body?: unknown): Promise<T> {
		let response: Response;
		try {
			response = await fetchFn(`${base}${path}`, {
				method,
				credentials: 'same-origin',
				headers: {
					Accept: 'application/json',
					...(body === undefined ? {} : { 'Content-Type': 'application/json' })
				},
				body: body === undefined ? undefined : JSON.stringify(body)
			});
		} catch {
			throw new ApiError(0, 'network', 'Could not reach the server');
		}
		if (!response.ok) throw await parseError(response);
		if (response.status === 204) return undefined as T;
		return (await response.json()) as T;
	}
	const id = (value: string | number) => encodeURIComponent(String(value));

	return {
		listNotes: (q = {}) => request('GET', `/notes${query({ ...q })}`),
		createNote: (input) => request('POST', '/notes', input),
		getNote: (note) => request('GET', `/notes/${id(note)}`),
		updateNote: (note, input) => request('PATCH', `/notes/${id(note)}`, input),
		deleteNote: (note) => request('DELETE', `/notes/${id(note)}`),
		noteLinks: (note) => request('GET', `/notes/${id(note)}/links`),
		linkNote: (note, nodeId) => request('PUT', `/notes/${id(note)}/links/${id(nodeId)}`),
		unlinkNote: (note, linkId) => request('DELETE', `/notes/${id(note)}/links/${id(linkId)}`),
		searchNotes: (q, limit) => request('GET', `/search${query({ q, limit })}`),
		notebooks: () => request('GET', '/notebooks'),
		createNotebook: (name) => request('POST', '/notebooks', { name }),
		renameNotebook: (nb, name) => request('PATCH', `/notebooks/${id(nb)}`, { name }),
		deleteNotebook: (nb) => request('DELETE', `/notebooks/${id(nb)}`),
		tags: () => request('GET', '/tags'),
		createTag: (name) => request('POST', '/tags', { name }),
		renameTag: (tag, name) => request('PATCH', `/tags/${id(tag)}`, { name }),
		deleteTag: (tag) => request('DELETE', `/tags/${id(tag)}`)
	};
}
