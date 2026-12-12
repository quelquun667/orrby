import { canExportProtected, passphraseLength } from '#lib/account/data/rules.ts';
import * as m from '#lib/paraglide/messages.js';
import type {
	BackupFrequency,
	BackupRunning,
	BackupSchedule,
	BackupState,
	ScheduleRequest
} from './types.ts';

/*
 * The rules of the server backup screens without Svelte or the network: the
 * words of the server's codes, what the hidden frame of a download tells,
 * the schedule as typed against the one stored, and when the page asks the
 * server again.
 */

/** The page the documentation of the other disk is on (the tag of this version). */
export const backupDocUrl = (): string =>
	'https://github.com/quelquun667/orrby/blob/v1.4.0/docs/backup-restore.md';

/** The codes the page and the setup say in their own words; any other is the generic line. */
export function backupErrorText(code: string): string {
	switch (code) {
		case 'backup_no_space':
			return m.backup_error_no_space();
		case 'passphrase_not_set':
			return m.backup_error_passphrase();
		case 'backup_folder_unusable':
			return m.backup_error_folder();
		case 'storage_unavailable':
			return m.backup_error_storage();
		default:
			return m.backup_error_generic();
	}
}

/** What the setup says of a refused restore or summary, by the server's code. */
export function restoreErrorText(code: string): string {
	switch (code) {
		case 'backup_passphrase_wrong':
			return m.restore_err_wrong_passphrase();
		case 'backup_passphrase_needed':
			return m.restore_no_passphrase_err_needed();
		case 'backup_invalid':
			return m.restore_err_invalid();
		case 'backup_too_new':
			return m.restore_err_too_new();
		case 'backup_not_found':
			return m.restore_err_not_found();
		case 'backup_no_space':
			return m.restore_err_no_space();
		case 'restore_running':
			return m.restore_err_running();
		case 'upload_busy':
			return m.restore_err_upload_busy();
		case 'restore_s3_unreachable':
			return m.restore_err_storage();
		case 'restore_s3_changed':
			return m.restore_err_s3_changed();
		case 'rate_limited':
		case 'busy':
			return m.offsite_err_busy();
		case 'restore_storage_unreachable':
			return m.restore_err_storage();
		case 'network':
			return m.err_network();
		case 'internal':
			return m.restore_err_internal();
		default:
			return m.restore_err_generic();
	}
}

/**
 * The error code the hidden frame of a download holds: the server answers a
 * refusal with its JSON before the first byte, and the frame shows it as a
 * page of the same origin. Null when the frame has nothing readable.
 */
export function frameErrorCode(document: Document | null | undefined): string | null {
	const body = document?.body?.textContent?.trim();
	if (!body) return null;
	try {
		const parsed = JSON.parse(body) as { error?: { code?: unknown } };
		return typeof parsed.error?.code === 'string' ? parsed.error.code : null;
	} catch {
		return null;
	}
}

/**
 * How long the confirmation must still hold for a download to start without
 * asking: the form or the link reaches the server a moment later, and the
 * session's `until` is by the server's clock.
 */
export const CONFIRM_MARGIN_MS = 60_000;

/** The session's last confirmation (`MeResponse.confirm.until`) still holds, with the margin, at `now`. Pure. */
export function confirmationHolds(until: string | null, now: number): boolean {
	if (!until) return false;
	const at = Date.parse(until);
	return Number.isFinite(at) && at - now > CONFIRM_MARGIN_MS;
}

/** The schedule as the form holds it: the values the fields show, as typed. */
export interface ScheduleDraft {
	enabled: boolean;
	frequency: BackupFrequency;
	weekday: number;
	time: string;
	keep: string;
	/** A new passphrase, or empty to keep the one saved. */
	passphrase: string;
	/** 1.8 (#94): the backups are written without a passphrase. */
	noPassphrase: boolean;
}

export function draftOf(schedule: BackupSchedule): ScheduleDraft {
	return {
		enabled: schedule.enabled,
		frequency: schedule.frequency,
		weekday: schedule.weekday,
		time: schedule.time,
		keep: String(schedule.keep),
		passphrase: '',
		noPassphrase: schedule.no_passphrase === true
	};
}

/** The fields that differ from what is saved: what the "Save" bar counts. */
export function scheduleChanges(draft: ScheduleDraft, saved: BackupSchedule): number {
	let count = 0;
	if (draft.enabled !== saved.enabled) count++;
	if (draft.frequency !== saved.frequency) count++;
	// The day only counts for a weekly backup.
	if (draft.frequency === 'weekly' && draft.weekday !== saved.weekday) count++;
	if (draft.time !== saved.time) count++;
	if (draft.keep.trim() !== String(saved.keep)) count++;
	if (draft.noPassphrase !== (saved.no_passphrase === true)) count++;
	// What is typed in the passphrase field only counts while it is the one that will be sent.
	if (!draft.noPassphrase && draft.passphrase !== '') count++;
	return count;
}

export type ScheduleField = 'keep' | 'time' | 'passphrase';

/** What the browser can say before the call: the fields that cannot be sent, with the reason. */
export function validateSchedule(
	draft: ScheduleDraft,
	saved: BackupSchedule
): Partial<Record<ScheduleField, 'keep' | 'time' | 'too_short' | 'required'>> {
	const problems: Partial<Record<ScheduleField, 'keep' | 'time' | 'too_short' | 'required'>> = {};
	if (!/^\d{1,3}$/.test(draft.keep.trim()) || !keepInRange(Number(draft.keep))) {
		problems.keep = 'keep';
	}
	if (!/^([01]\d|2[0-3]):[0-5]\d$/.test(draft.time)) problems.time = 'time';
	// Without a passphrase, the field is not sent: nothing to check in it.
	if (draft.noPassphrase) return problems;
	if (draft.passphrase !== '' && passphraseLength(draft.passphrase) < 12) {
		problems.passphrase = 'too_short';
	} else if (draft.enabled && !saved.passphrase_set && draft.passphrase === '') {
		problems.passphrase = 'required';
	}
	return problems;
}

export const keepInRange = (keep: number): boolean =>
	Number.isInteger(keep) && keep >= 1 && keep <= 90;

/**
 * "Back up now" is ready: the box "without a passphrase" is ticked (the
 * fields are then not read), or the passphrase is typed twice. The box
 * alone is enough, and the passphrase alone too: neither is a default.
 */
export function backupNowReady(
	passphrase: string,
	confirmation: string,
	noPassphrase: boolean
): boolean {
	return noPassphrase || canExportProtected(passphrase, confirmation);
}

/**
 * The body of PUT /admin/backup/schedule: the passphrase only when a new one
 * was typed, and never together with `no_passphrase` (the server refuses
 * both: 400). `no_passphrase` is only sent when it is on: absent means off.
 */
export function scheduleRequest(draft: ScheduleDraft): ScheduleRequest {
	const request: ScheduleRequest = {
		enabled: draft.enabled,
		frequency: draft.frequency,
		weekday: draft.weekday,
		time: draft.time,
		keep: Number(draft.keep.trim())
	};
	if (draft.noPassphrase) request.no_passphrase = true;
	else if (draft.passphrase !== '') request.passphrase = draft.passphrase;
	return request;
}

/** How long the page waits before asking again while a backup runs. */
export const POLL_MS = 2000;

/** The page asks the server again only while something runs. */
export function shouldPoll(state: Pick<BackupState, 'running' | 'offsite'> | null): boolean {
	return state !== null && (state.running !== null || (state.offsite?.running ?? null) !== null);
}

/** Whole percent of a progress, 0 when the total is not known yet. */
export function percentOf(done: number, total: number): number {
	if (!(total > 0)) return 0;
	return Math.max(0, Math.min(100, Math.floor((done / total) * 100)));
}

/** The words of what runs, by its kind. */
export function runningLabel(running: Pick<BackupRunning, 'kind'>): string {
	switch (running.kind) {
		case 'download':
			return m.backup_running_download();
		case 'folder':
			return m.backup_running_folder();
		case 'command':
			return m.backup_running_command();
	}
}

/** The words of a step of a backup or a restore. */
export function stepLabel(step: string): string {
	switch (step) {
		case 'database':
			return m.backup_step_database();
		case 'objects':
			return m.backup_step_objects();
		case 'install':
			return m.backup_step_install();
		default:
			return m.backup_step_other();
	}
}
