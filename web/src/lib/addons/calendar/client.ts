/*
 * The real client of the Calendar API (types.ts): `fetch` against the Go
 * server, errors as ApiError like the core client.
 */
import { API_BASE, ApiError, parseError, query } from '#lib/api/client.ts';
import { previewQuery } from '../shared/sharing';
import type { CalendarApi } from './types';

/** Where the Calendar routes live. */
export const CALENDAR_BASE = `${API_BASE}/addons/calendar`;

export function createCalendarApi(
	fetchFn: typeof fetch = (input, init) => fetch(input, init),
	base: string = CALENDAR_BASE
): CalendarApi {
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
	const one = (occurrence?: string | null) => (occurrence ? query({ occurrence }) : '');

	return {
		occurrences: (from, to, calendars) =>
			request(
				'GET',
				`/occurrences${query({ from, to, calendars: calendars?.length ? calendars.join(',') : undefined })}`
			),
		linkedEvents: (node) => request('GET', `/events${query({ node })}`),
		createEvent: (input) => request('POST', '/events', input),
		getEvent: (e, occurrence) => request('GET', `/events/${id(e)}${one(occurrence)}`),
		updateEvent: (e, input, occurrence) =>
			request('PATCH', `/events/${id(e)}${one(occurrence)}`, input),
		deleteEvent: (e, occurrence) => request('DELETE', `/events/${id(e)}${one(occurrence)}`),
		eventLinks: (e) => request('GET', `/events/${id(e)}/links`),
		linkEvent: (e, nodeId) => request('PUT', `/events/${id(e)}/links/${id(nodeId)}`),
		unlinkEvent: (e, linkId) => request('DELETE', `/events/${id(e)}/links/${id(linkId)}`),
		searchEvents: (q, limit) => request('GET', `/search${query({ q, limit })}`),
		calendars: () => request('GET', '/calendars'),
		createCalendar: (input) => request('POST', '/calendars', input),
		updateCalendar: (c, input) => request('PATCH', `/calendars/${id(c)}`, input),
		deleteCalendar: (c) => request('DELETE', `/calendars/${id(c)}`),
		setCalendarView: (c, input) => request('PUT', `/calendars/${id(c)}/view`, input),
		calendarShares: (c) => request('GET', `/calendars/${id(c)}/shares`),
		setCalendarShares: (c, body) => request('PUT', `/calendars/${id(c)}/shares`, body),
		previewCalendarShares: (c, user, group) =>
			request('GET', `/calendars/${id(c)}/shares/preview${previewQuery(user, group)}`),
		exportCalendar: (c) => download(`/calendars/${id(c)}/export`)
	};
}
