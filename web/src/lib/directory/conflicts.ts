import { ApiError } from '#lib/api/client.ts';
import type { DirectoryConflict, DirectoryDecision, DirectoryKind } from '#lib/api/types.ts';
import { validateUsername } from '#lib/auth/rules.ts';
import * as m from '#lib/paraglide/messages.js';

/*
 * The pure parts of the "To link" page (#306): what a choice needs before it
 * is accepted, and what a refusal of the server means for the person. The
 * rules are the core's (internal/api/directory.go, types.ts
 * "DirectoryConflict"): an administrator is linked only with its name typed,
 * a name taken is refused, and nothing is sent before "Save".
 */

export type ConflictAction = 'link' | 'rename' | 'ignore';

/**
 * What an administrator can choose for a conflict. Link and Rename act on
 * the local account or group that holds the name: a conflict without one (a
 * reserved name such as admin or root, a group no local one holds any more)
 * can only be ignored here, and its name changed at the source. So can a
 * name Orrby refuses as a username (#329).
 */
export function actionsOf(conflict: DirectoryConflict): ConflictAction[] {
	// An SSO identity is linked by the person, from their account (v0.7).
	if (conflict.source === 'oidc') return ['ignore'];
	// #9: only what can work. A SID another directory account carries stays
	// with it whatever its name; a directory account or group is never
	// linked (the server answers 409 conflict_stale), only renamed.
	if (!conflict.local || conflict.sidTaken) return ['ignore'];
	if (conflict.local.directory) return ['rename', 'ignore'];
	return ['link', 'rename', 'ignore'];
}

/**
 * 1.11.0: a row of a directory that is no longer the one added cannot be
 * linked (409 `conflict_directory_removed`): "Link" stays but is off, with
 * its reason. `active` is the kind of the directory added, null when none is
 * (nothing is said then: the server decides).
 */
export function linkRemoved(conflict: DirectoryConflict, active: DirectoryKind | null): boolean {
	return (
		conflict.source === 'ldap' &&
		active !== null &&
		(conflict.directoryKind ?? 'ldap') !== active
	);
}

/** The kind of directory added, from the ids of the components added to this server. */
export function activeDirectory(addonIds: readonly string[]): DirectoryKind | null {
	if (addonIds.includes('entra')) return 'entra';
	return addonIds.includes('ldap') ? 'ldap' : null;
}

/** The words of a row's directory: "Entra ID" for Entra ID, else the caller's word for the AD/LDAP directory. */
export function sourceWordOf(conflict: DirectoryConflict, ldapWord: string): string {
	if (conflict.source === 'oidc') return m.directory_source_oidc();
	return conflict.directoryKind === 'entra' ? m.directory_source_entra() : ldapWord;
}

/** The sentence of a conflict; `source` and `kind` are its words ("The directory", "a local account"). */
export function rowText(conflict: DirectoryConflict, source: string, kind: string): string {
	const name = conflict.wantedName;
	if (conflict.source === 'oidc' && conflict.local)
		return m.directory_row({ source, name, kind }) + ' ' + m.directory_row_oidc_self();
	// #9: say why Link is not offered, in one sentence.
	// Deleting the account that holds the SID frees it (its row goes with it,
	// the next sync makes the new person's account): the advice is for an
	// account only, a group is not tested that way.
	if (conflict.local && conflict.sidTaken)
		return conflict.kind === 'user'
			? m.directory_row_sid_taken({ source, name, holder: conflict.local.name })
			: m.directory_row_sid_taken_group({ source, name, holder: conflict.local.name });
	// A guest chooses their own mail, hence this name: say where it came from.
	if (conflict.guest && conflict.origin) {
		return (
			m.directory_row({ source, name, kind }) +
			' ' +
			m.directory_conflict_guest({ origin: conflict.origin })
		);
	}
	if (conflict.local?.directory)
		return m.directory_row_held_by_directory({ source, name, holder: conflict.local.name });
	// An account the SSO created: linking it erases its SSO identities.
	if (conflict.local?.source === 'oidc')
		return m.directory_row({ source, name, kind }) + ' ' + m.directory_row_local_sso();
	if (conflict.local) return m.directory_row({ source, name, kind });
	if (conflict.kind !== 'user') return m.directory_row_no_local({ source, name });
	// A name Orrby refuses as a username is listed here, not held (#329).
	return validateUsername(name) === null
		? m.directory_row_reserved({ source, name })
		: m.directory_row_refused({ source, name });
}

/** Linking an administrator account asks its name typed (422 `confirmName` otherwise). */
export function needsTypedName(conflict: DirectoryConflict): boolean {
	return conflict.kind === 'user' && conflict.local?.isAdmin === true;
}

/** Whether what was typed confirms the link (compared exactly, as the server does). */
export function linkConfirmed(conflict: DirectoryConflict, typed: string): boolean {
	return !needsTypedName(conflict) || typed === conflict.local?.name;
}

/** The names of the local accounts and groups, to refuse a rename to a name taken (case does not count). */
export function renameProblem(
	conflict: DirectoryConflict,
	name: string,
	taken: readonly string[]
): 'taken' | 'required' | null {
	const wanted = name.trim().toLowerCase();
	if (wanted === '') return 'required';
	if (wanted === conflict.wantedName.toLowerCase()) return 'taken';
	return taken.some((other) => other.toLowerCase() === wanted) ? 'taken' : null;
}

/** The decisions still to send, with the conflict of each, in the list's order. */
export function stepsOf(
	conflicts: readonly DirectoryConflict[],
	decisions: Readonly<Record<number, DirectoryDecision>>
): { conflict: DirectoryConflict; decision: DirectoryDecision }[] {
	return conflicts.flatMap((conflict) =>
		conflict.id in decisions ? [{ conflict, decision: decisions[conflict.id] }] : []
	);
}

export type Refusal =
	| 'rescue'
	| 'deleting'
	| 'stale'
	| 'fromSettings'
	| 'taken'
	| 'other'
	| 'session'
	| 'cancelled'
	| 'directoryRemoved'
	| 'guestAdmin';

/** What a refusal of the server is, to tell it in words. */
export function refusalOf(error: unknown): Refusal {
	if (!(error instanceof ApiError)) return 'other';
	if (error.status === 401) return 'session';
	if (error.code === 'cancelled') return 'cancelled';
	if (error.code === 'rescue_admin') return 'rescue';
	// #329: the account, or the administrator's, is being deleted.
	if (error.code === 'user_deletion_running') return 'deleting';
	if (error.code === 'conflict_stale' || error.status === 404) return 'stale';
	if (error.code === 'link_from_settings') return 'fromSettings';
	if (error.code === 'conflict_directory_removed') return 'directoryRemoved';
	if (error.code === 'conflict_guest_admin') return 'guestAdmin';
	if (error.status === 422 && error.fields?.name) return 'taken';
	return 'other';
}

export function refusalText(refusal: Refusal): string {
	switch (refusal) {
		case 'cancelled':
			return m.confirm_cancelled_note();
		case 'rescue':
			return m.directory_rescue();
		case 'deleting':
			return m.admin_error_deletion_running();
		case 'stale':
			return m.directory_stale();
		case 'fromSettings':
			return m.directory_from_settings();
		case 'directoryRemoved':
			return m.conflict_directory_removed();
		case 'guestAdmin':
			return m.conflict_guest_admin();
		case 'taken':
			return m.directory_rename_taken();
		default:
			return m.directory_failed();
	}
}
