import type { Group, User } from '#lib/api/types.ts';

/*
 * What the Users page of Administration shows about the directory (#306),
 * as pure decisions. A directory or SSO account has no password in Orrby
 * (the server refuses 409 `not_local`); an account the directory no longer
 * lists stays, disabled, until an administrator deletes it; the rescue
 * administrator is the last local, enabled administrator, who is never
 * linked, demoted or disabled (409 `rescue_admin`).
 */

export type UsersView = 'all' | 'gone';

/** Signs in with the directory or the SSO provider: no password here. */
export const isDirectoryAccount = (user: User): boolean => user.source !== 'local';

/** The directory no longer lists this account. */
export const goneFromDirectory = (user: User): boolean =>
	user.source !== 'local' && user.directoryMissingSince !== undefined;

/** A synced group the directory no longer lists: it stays, without members, until deleted. */
export const groupGoneFromDirectory = (group: Group): boolean =>
	group.source !== 'local' && group.directoryMissingSince !== undefined;

/** Disabled by the sync, not by an administrator (the sync enables it again when the directory does). */
export const disabledByDirectory = (user: User): boolean =>
	user.disabled && user.disabledBy === 'directory';

/**
 * The id of the rescue administrator: the only local, enabled administrator.
 * With two or more there is no single one to protect, so none is flagged.
 */
export function rescueAdminId(users: readonly User[]): number | null {
	const local = users.filter((user) => user.isAdmin && user.source === 'local' && !user.disabled);
	return local.length === 1 ? local[0].id : null;
}

/** Whether the page has anything to say about a directory (otherwise it shows no filter). */
export const hasDirectoryAccounts = (users: readonly User[]): boolean =>
	users.some((user) => user.source !== 'local');

export function visibleUsers(users: readonly User[], view: UsersView): User[] {
	return view === 'gone' ? users.filter(goneFromDirectory) : [...users];
}
