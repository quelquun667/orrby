/*
 * The one place where the screens meet the contract of the history routes
 * (types.ts, "Version history"): the types they use under short names, and the
 * few functions that build a request or read an error. When the contract
 * changes, only this file should need an edit.
 */
import { ApiError } from '#lib/api/client.ts';
import type {
	Api,
	FileVersion,
	HistoryActivity,
	HistoryChildren,
	HistoryCount,
	HistoryItem,
	HistoryRestoreRequest,
	HistoryState,
	RestorePlan
} from '#lib/api/types.ts';
import { MAX_RESTORE_CHANGES } from '#lib/api/types.ts';

export type {
	Api,
	FileVersion,
	HistoryActivity,
	HistoryChildren,
	HistoryCount,
	HistoryItem,
	HistoryRestoreRequest,
	HistoryState,
	RestorePlan
};
export { MAX_RESTORE_CHANGES };

/** What a restore asks to restore: a file or folder, or the root of a space. */
export type RestoreTarget = { nodeId: string } | { spaceId: number };

/** The body of POST /addons/history/restore. */
export function restoreRequest(
	target: RestoreTarget,
	at: number,
	dryRun: boolean,
	expect?: string
): HistoryRestoreRequest {
	return { ...target, at, dryRun, ...(expect === undefined ? {} : { expect }) };
}

/**
 * How many old versions deleting these items for good erases (the confirmation
 * of "Delete forever"). It counts only what the person may see and change, so
 * it can be lower than what the deletion erases: never present it as a total.
 */
export function countVersions(
	api: Pick<Api, 'historyCount'>,
	nodeIds: string[]
): Promise<HistoryCount> {
	return api.historyCount(nodeIds);
}

/** The ways a history call fails that the screens tell apart. */
export type HistoryFailure =
	| { kind: 'unavailable' }
	| { kind: 'before_floor'; floor: number | undefined }
	| { kind: 'version_gone' }
	| { kind: 'too_large' }
	| { kind: 'plan_changed' }
	| { kind: 'busy' }
	| { kind: 'rate_limited' }
	| { kind: 'not_then' }
	| { kind: 'in_trash' }
	| { kind: 'quota_exceeded' }
	| { kind: 'other' };

export function failureOf(error: unknown): HistoryFailure {
	if (error instanceof ApiError) {
		if (error.code === 'history_unavailable') return { kind: 'unavailable' };
		if (error.code === 'before_floor') return { kind: 'before_floor', floor: error.floor };
		if (error.code === 'version_gone' || error.status === 410) return { kind: 'version_gone' };
		if (error.code === 'restore_too_large') return { kind: 'too_large' };
		if (error.code === 'plan_changed') return { kind: 'plan_changed' };
		if (error.code === 'restore_busy') return { kind: 'busy' };
		if (error.code === 'rate_limited') return { kind: 'rate_limited' };
		if (error.code === 'not_then') return { kind: 'not_then' };
		if (error.code === 'in_trash') return { kind: 'in_trash' };
		if (error.code === 'quota_exceeded') return { kind: 'quota_exceeded' };
	}
	return { kind: 'other' };
}
