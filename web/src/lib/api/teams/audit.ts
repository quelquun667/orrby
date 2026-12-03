import { API_BASE } from '../client.ts';
import type { AuditArea, AuditResponse, AuditSettings } from '../types.ts';
import type { TeamsRequest } from './request.ts';

/*
 * api.teams.audit (#277): the audit log and its settings.
 * The routes, their errors and the order of their checks are in types.ts,
 * "Teams: the audit log". This file belongs to #277 alone: it adds its methods to
 * `AuditApi`, their HTTP calls to `httpAudit`, and their mock to
 * mock-teams/audit.ts. Nothing else of the API needs to change.
 */

/** What the Journal filters on; an empty or absent field filters nothing. */
export interface AuditFilter {
	/** A person's id. */
	actor?: number | null;
	area?: AuditArea | '' | null;
	/** A space id. */
	space?: number | null;
	/** An ISO date (yyyy-mm-dd), included. */
	from?: string;
	/** An ISO date (yyyy-mm-dd), excluded. */
	to?: string;
	/** The `nextBefore` of the page before. */
	before?: number | null;
}

export interface AuditApi {
	/** GET /admin/audit: one page of 100 lines, newest first. 422 `validation` for a filter that does not parse. */
	list(filter: AuditFilter): Promise<AuditResponse>;
	/** The link of GET /admin/audit.csv for these filters (`before` is ignored): the whole selection, to download. */
	csvUrl(filter: AuditFilter): string;
	/** GET /admin/audit/settings. */
	getSettings(): Promise<AuditSettings>;
	/** PATCH /admin/audit/settings: 422 `fields.retentionDays` `invalid` outside 30 to 3650. */
	saveSettings(settings: AuditSettings): Promise<AuditSettings>;
}

/** The query string of a filter: empty parameters are left out. */
export function auditQuery(filter: AuditFilter, withBefore = true): string {
	const query = new URLSearchParams();
	const put = (key: string, value: string | number | null | undefined) => {
		if (value !== undefined && value !== null && value !== '') query.set(key, String(value));
	};
	put('actor', filter.actor);
	put('area', filter.area);
	put('space', filter.space);
	put('from', filter.from);
	put('to', filter.to);
	if (withBefore) put('before', filter.before);
	const text = query.toString();
	return text ? `?${text}` : '';
}

export function httpAudit(request: TeamsRequest): AuditApi {
	return {
		list: (filter) => request('GET', `/admin/audit${auditQuery(filter)}`),
		csvUrl: (filter) => `${API_BASE}/admin/audit.csv${auditQuery(filter, false)}`,
		getSettings: () => request('GET', '/admin/audit/settings'),
		saveSettings: (settings) =>
			request('PATCH', '/admin/audit/settings', { retentionDays: settings.retentionDays })
	};
}
