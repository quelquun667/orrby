/*
 * The real client of the Reminders API (types.ts): `fetch` against the Go
 * server, errors as ApiError like the core client.
 */
import { API_BASE, ApiError, parseError, query } from '#lib/api/client.ts';
import { previewQuery } from '../shared/sharing';
import type { RemindersApi } from './types';

/** Where the Reminders routes live. */
export const REMINDERS_BASE = `${API_BASE}/addons/reminders`;

export function createRemindersApi(
	fetchFn: typeof fetch = (input, init) => fetch(input, init),
	base: string = REMINDERS_BASE
): RemindersApi {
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
	async function download(path: string): Promise<Blob> {
		let response: Response;
		try {
			response = await fetchFn(`${base}${path}`, { credentials: 'same-origin' });
		} catch {
			throw new ApiError(0, 'network', 'Could not reach the server');
		}
		if (!response.ok) throw await parseError(response);
		return await response.blob();
	}
	const id = (value: string | number) => encodeURIComponent(String(value));

	return {
		listReminders: (q = {}) => request('GET', `/reminders${query({ ...q })}`),
		createReminder: (input) => request('POST', '/reminders', input),
		getReminder: (r) => request('GET', `/reminders/${id(r)}`),
		updateReminder: (r, input) => request('PATCH', `/reminders/${id(r)}`, input),
		deleteReminder: (r) => request('DELETE', `/reminders/${id(r)}`),
		reminderLinks: (r) => request('GET', `/reminders/${id(r)}/links`),
		linkReminder: (r, nodeId) => request('PUT', `/reminders/${id(r)}/links/${id(nodeId)}`),
		unlinkReminder: (r, linkId) => request('DELETE', `/reminders/${id(r)}/links/${id(linkId)}`),
		searchReminders: (q, limit) => request('GET', `/search${query({ q, limit })}`),
		summary: (until, listId) => request('GET', `/summary${query({ until, listId })}`),
		lists: () => request('GET', '/lists'),
		createList: (input) => request('POST', '/lists', input),
		updateList: (l, input) => request('PATCH', `/lists/${id(l)}`, input),
		deleteList: (l) => request('DELETE', `/lists/${id(l)}`),
		setListView: (l, input) => request('PUT', `/lists/${id(l)}/view`, input),
		listShares: (l) => request('GET', `/lists/${id(l)}/shares`),
		setListShares: (l, body) => request('PUT', `/lists/${id(l)}/shares`, body),
		previewListShares: (l, user, group) =>
			request('GET', `/lists/${id(l)}/shares/preview${previewQuery(user, group)}`),
		exportList: (l) => download(`/lists/${id(l)}/export`)
	};
}
