import type {
	FieldCode,
	MountAccess,
	MountProblem,
	MountState,
	WatchState
} from '#lib/api/types.ts';
import * as m from '#lib/paraglide/messages.js';
import { formatCount } from './mounts-status.ts';

// What the first screen reads lives in mounts-status.ts; the names stay importable from here.
export { formatCount, isScanning, sidebarStatus, writeBlock } from './mounts-status.ts';
export type { WriteBlock } from './mounts-status.ts';

/*
 * What the UI knows about mounted spaces, as pure functions: the texts of
 * the states and problems, what a person may do in a space that is read-only
 * or offline, and the rules of a space's name (the same as the server's:
 * required, 64 characters at most, unique).
 */

/** The longest name of a mounted space, in characters. */
export const MOUNT_NAME_MAX = 64;

/** The last segment of a folder path: the name a space gets when none is typed. */
export const folderName = (path: string): string => path.split('/').filter(Boolean).at(-1) ?? path;

/** Why a space name is refused, or null. `taken` is checked among `others`, ignoring case. */
export function mountNameCode(
	name: string,
	others: readonly string[]
): 'required' | 'too_long' | 'taken' | null {
	const trimmed = name.trim();
	if (trimmed === '') return 'required';
	if ([...trimmed].length > MOUNT_NAME_MAX) return 'too_long';
	const lower = trimmed.toLowerCase();
	return others.some((other) => other.trim().toLowerCase() === lower) ? 'taken' : null;
}

/** The folder problems, in the words of the UI (what is wrong). */
export const PROBLEM_TEXT: Record<MountProblem, () => string> = {
	bad_path: m.mount_problem_bad_path,
	missing: m.mount_problem_missing,
	not_dir: m.mount_problem_not_dir,
	not_under_mounts: m.mount_problem_not_under_mounts,
	is_data: m.mount_problem_is_data,
	contains_data: m.mount_problem_contains_data,
	inside_data: m.mount_problem_inside_data,
	unverified: m.mount_problem_unverified,
	denied: m.mount_problem_denied
};

/** What to do about a folder problem. */
export const PROBLEM_TODO: Record<MountProblem, () => string> = {
	bad_path: m.mount_problem_bad_path_todo,
	missing: m.mount_problem_missing_todo,
	not_dir: m.mount_problem_not_dir_todo,
	not_under_mounts: m.mount_problem_not_under_mounts_todo,
	is_data: m.mount_problem_is_data_todo,
	contains_data: m.mount_problem_contains_data_todo,
	inside_data: m.mount_problem_inside_data_todo,
	unverified: m.mount_problem_unverified_todo,
	denied: m.mount_problem_denied_todo
};

export const MOUNT_PROBLEMS = Object.keys(PROBLEM_TEXT) as MountProblem[];

export const isMountProblem = (code: string): code is MountProblem =>
	(MOUNT_PROBLEMS as string[]).includes(code);

/** The text of a 422 code on a mounted space's `path` field. */
export function pathMessage(code: FieldCode): string {
	if (code === 'required') return m.mount_path_required();
	if (code === 'taken') return m.mount_path_taken();
	if (isMountProblem(code)) return PROBLEM_TEXT[code]();
	return m.mount_path_invalid();
}

/** The text of a 422 code on a mounted space's `name` field. */
export function nameMessage(code: FieldCode): string {
	if (code === 'required') return m.mount_name_required();
	if (code === 'too_long') return m.mount_name_too_long({ max: MOUNT_NAME_MAX });
	if (code === 'taken') return m.mount_name_taken();
	if (code === 'hidden') return m.err_name_hidden();
	return m.mount_name_invalid();
}

export const STATE_TEXT: Record<MountState, () => string> = {
	pending: m.mount_state_pending,
	scanning: m.mount_state_scanning,
	ready: m.mount_state_ready,
	offline: m.mount_state_offline,
	suspect_empty: m.mount_state_suspect_empty,
	error: m.mount_state_error
};

export const WATCH_TEXT: Record<WatchState, () => string> = {
	on: m.mount_watch_on,
	partial: m.mount_watch_partial,
	unsupported: m.mount_watch_unsupported,
	off: m.mount_watch_off
};

/** What to do about a watch that is not fully on; null when there is nothing to do. */
export const WATCH_TODO: Record<WatchState, (() => string) | null> = {
	on: null,
	partial: m.mount_watch_partial_todo,
	unsupported: m.mount_watch_unsupported_todo,
	off: m.mount_watch_off_todo
};

export type Level = 'none' | 'read' | 'write';

/** One person's level on a whole space. */
export const levelOf = (access: readonly MountAccess[], userId: number): Level =>
	access.find((entry) => entry.userId === userId)?.level ?? 'none';

/** The list with one person's level set; `none` removes the entry. Never two entries for one person. */
export function setLevel(
	access: readonly MountAccess[],
	userId: number,
	level: Level
): MountAccess[] {
	const others = access.filter((entry) => entry.userId !== userId);
	return level === 'none' ? others : [...others, { userId, level }];
}

/** A read-only space gives no `write`: every level is at most `read`. */
export const capAccess = (access: readonly MountAccess[]): MountAccess[] =>
	access.map((entry) => ({ ...entry, level: 'read' as const }));

/** The same people with the same levels, whatever the order. */
export function sameAccess(a: readonly MountAccess[], b: readonly MountAccess[]): boolean {
	if (a.length !== b.length) return false;
	return a.every((entry) => b.some((o) => o.userId === entry.userId && o.level === entry.level));
}

const SKIP_LABELS: Record<string, () => string> = {
	bad_name: m.mount_skip_bad_name,
	reserved: m.mount_skip_reserved,
	hidden: m.mount_skip_hidden,
	symlink: m.mount_skip_symlink,
	special: m.mount_skip_special,
	denied: m.mount_skip_denied,
	data_dir: m.mount_skip_data_dir,
	too_deep: m.mount_skip_too_deep,
	other_space: m.mount_skip_other_space
};

/** "3 liens, 2 noms invalides": what the scan left out, for a person. */
export function skippedText(skipped: Partial<Record<string, number>>): string {
	return Object.entries(skipped)
		.filter(([, count]) => (count ?? 0) > 0)
		.map(([reason, count]) => `${formatCount(count ?? 0)} ${SKIP_LABELS[reason]?.() ?? reason}`)
		.join(', ');
}

/** The typed name matches the space's name (surrounding spaces ignored; case and accents count). */
export const removalConfirmed = (typed: string, name: string): boolean =>
	typed.trim() !== '' && typed.trim() === name.trim();
