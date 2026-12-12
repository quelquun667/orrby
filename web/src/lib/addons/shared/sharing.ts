/*
 * Calendars and lists of reminders shared with people and groups (1.9.0),
 * common to the Calendar and Reminders addons. The server keeps the shares
 * (the core's table addon_shares) and decides each person's level.
 */

/** What a person may do with a calendar or a list (1.9.0). */
export type AccessLevel = 'read' | 'edit' | 'owner';
export type ShareLevel = 'read' | 'edit';
export type PrincipalKind = 'user' | 'group';

export interface ShareEntry {
	kind: PrincipalKind;
	id: number;
	level: ShareLevel;
}
export interface ShareEntryView extends ShareEntry {
	name: string;
	/** An account turned off: kept in the list, shown as such. */
	disabled: boolean;
	/** A directory group absent at the last sync: kept, without effect. */
	directoryMissing: boolean;
}
/** PUT /calendars/{cid}/shares, PUT /lists/{lid}/shares. 200 entries at most. */
export interface SharesRequest {
	entries: ShareEntry[];
}
/** GET and PUT .../shares. `people`: distinct enabled accounts with access, owner left out; present only for an administrator (S9), absent for anyone else. */
export interface SharesResponse {
	entries: ShareEntryView[];
	people?: number;
}
/** GET .../shares/preview?user=<id>&group=<id> (each repeated, level=read|edit optional, read by default): the same count for a draft; administrators only (404 for anyone else, so the app never calls it). */
export interface SharesPreview {
	people: number;
}
export interface OwnerRef {
	id: number;
	name: string;
}
export const MAX_SHARE_ENTRIES = 200;

/**
 * The error codes of a share's routes: 403 `access_token` in the contract is
 * answered by the core's guard of tokens as 403 `token_not_allowed`, before
 * the component; 422 `validation` with `fields` `entries` (`too_many`,
 * `invalid`, `self`), `users` (`unknown`), `groups` (`unknown`).
 */
export type ShareValidationField = 'entries' | 'users' | 'groups';

/** The query of GET .../shares/preview: the ids of a draft, one parameter each; no level, since the count is the same at read and edit. */
export function previewQuery(user: number[], group: number[]): string {
	const params = new URLSearchParams();
	for (const id of user) params.append('user', String(id));
	for (const id of group) params.append('group', String(id));
	const text = params.toString();
	return text ? `?${text}` : '';
}
