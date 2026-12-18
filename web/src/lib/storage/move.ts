import { ApiError } from '#lib/api/client.ts';
import type {
	AdminStorage,
	OldStorage,
	S3Config,
	StorageBackend,
	StorageMove,
	StorageMoveCheck,
	StorageMoveRefusal,
	StorageMoveStart,
	StorageMoveState,
	StorageMoveTarget,
	StorageSide
} from '#lib/api/types.ts';
import { formatBytes } from '#lib/i18n/format.ts';
import * as m from '#lib/paraglide/messages.js';
import type { Locale } from '#lib/paraglide/runtime.js';

/*
 * Moving the managed storage (1.10.0), Administration > Storage: the words
 * and the rules of the screens, with nothing drawn here. The server decides
 * everything that matters (what may start, what is copied); this file only
 * says it in the person's language and tells which buttons make sense.
 */

/** The states before the switch: the move is still open and Orrby is on the old storage. */
const OPEN: readonly StorageMoveState[] = [
	'copying',
	'paused',
	'catching_up',
	'freezing',
	'awaiting_approval',
	'failed',
	'cancelling'
];

/** True while the move is open (before `switched`): the progress is shown. */
export function isOpen(move: StorageMove | null | undefined): boolean {
	return move != null && OPEN.includes(move.state);
}

/** What the page shows for the last move: a run, a result, or the card to start another one. */
export type MoveView = 'card' | 'progress' | 'problems' | 'result' | 'old';

export function viewOf(
	move: StorageMove | null | undefined,
	old: OldStorage | null | undefined
): MoveView {
	if (move != null && isOpen(move)) {
		if (move.state === 'awaiting_approval') return 'problems';
		if (move.state === 'failed') return 'result';
		return 'progress';
	}
	if (old != null) return 'old';
	return 'card';
}

const STATE_TEXT: Partial<Record<StorageMoveState, () => string>> = {
	copying: m.move_state_copying,
	catching_up: m.move_state_catching_up,
	freezing: m.move_state_freezing,
	paused: m.move_state_paused,
	cancelling: m.move_state_cancelling,
	awaiting_approval: m.move_state_awaiting_approval,
	failed: m.move_state_failed
};

export function stateText(state: StorageMoveState): string {
	return (STATE_TEXT[state] ?? m.move_state_copying)();
}

/** The buttons that make sense in a state (the server refuses the others with `move_bad_state`). */
export function controlsOf(move: StorageMove): {
	pause: boolean;
	resume: boolean;
	retry: boolean;
	cancel: boolean;
} {
	const state = move.state;
	return {
		pause: state === 'copying' || state === 'catching_up',
		resume: state === 'paused',
		retry: state === 'failed',
		cancel:
			state === 'copying' ||
			state === 'paused' ||
			state === 'catching_up' ||
			state === 'awaiting_approval' ||
			state === 'failed'
	};
}

/** The part of the data copied, from 0 to 100: by bytes, by files when the size is unknown. */
export function percentDone(move: StorageMove): number {
	const [done, total] =
		move.totalBytes > 0
			? [move.doneBytes, move.totalBytes]
			: [move.doneObjects, move.totalObjects];
	if (total <= 0) return 0;
	return Math.max(0, Math.min(100, Math.floor((done / total) * 100)));
}

const nf = new Map<string, Intl.NumberFormat>();
function number(locale: Locale, options: Intl.NumberFormatOptions = {}): Intl.NumberFormat {
	const key = locale + JSON.stringify(options);
	let formatter = nf.get(key);
	if (!formatter) {
		formatter = new Intl.NumberFormat(locale, options);
		nf.set(key, formatter);
	}
	return formatter;
}

/** "18 min", "2 h 5 min": minutes under an hour and a half, hours and minutes above. Never "0 min". */
export function durationText(seconds: number, locale: Locale): string {
	// Narrow units print "18min" and "2h" in French: French puts a no-break space before
	// the unit ("18 min", "2 h"); English keeps "18m".
	const unit = (value: number, name: 'minute' | 'hour') => {
		const text = number(locale, { style: 'unit', unit: name, unitDisplay: 'narrow' }).format(
			value
		);
		return locale === 'fr' ? text.replace(/(\d)\s*(?=[^\d\s])/u, '$1 ') : text;
	};
	const total = Math.max(60, Math.round(seconds / 60) * 60);
	if (total < 5400) return unit(total / 60, 'minute');
	const hours = Math.floor(total / 3600);
	const minutes = Math.round((total % 3600) / 60);
	return minutes === 0
		? unit(hours, 'hour')
		: `${unit(hours, 'hour')} ${unit(minutes, 'minute')}`;
}

/** "12 400 / 48 213 fichiers, 31 / 112 Go, environ 18 min"; without the time left when it is unknown. */
export function progressText(move: StorageMove, locale: Locale): string {
	const params = {
		done: number(locale).format(move.doneObjects),
		total: number(locale).format(move.totalObjects),
		doneSize: formatBytes(move.doneBytes, locale),
		totalSize: formatBytes(move.totalBytes, locale)
	};
	return move.secondsLeft === undefined || move.secondsLeft === null
		? m.move_progress_no_eta(params)
		: m.move_progress({ ...params, left: durationText(move.secondsLeft, locale) });
}

/** "Stockage local" or "S3 (orrby-files)": where a storage is, never a key. */
export function whereText(side: StorageSide): string {
	return side.backend === 's3' && side.s3
		? m.move_where_s3({ bucket: side.s3.bucket })
		: m.move_target_local();
}

const REASONS: Record<string, () => string> = {
	admin: m.move_reason_admin,
	outage: m.move_reason_outage,
	disk_full: m.move_reason_disk_full,
	no_space: m.move_reason_no_space,
	freeze_timeout: m.move_reason_freeze_timeout,
	vault_locked: m.move_reason_vault_locked,
	target_refused: m.move_reason_target_refused,
	target_mismatch: m.move_reason_target_mismatch,
	source_refused: m.move_reason_source_refused
};

/** Why a move is paused or failed, in a sentence; empty when the server gave no reason. */
export function reasonText(move: StorageMove): string {
	const text = REASONS[move.reason]?.() ?? '';
	if (!text) return '';
	return move.reasonName
		? `${text} ${m.move_reason_failed_name({ name: move.reasonName })}`
		: text;
}

/**
 * "Le changement de stockage a échoué : le nouveau stockage a refusé une écriture. Fichier
 * concerné : film.mov. Orrby…": the reason after the colon starts in lower case, and its own
 * final period is dropped, as the sentence puts one after it.
 */
export function failedText(move: StorageMove, locale: Locale): string {
	const reason = (reasonText(move) || m.err_generic()).replace(/\.\s*$/, '');
	return m.move_failed({ reason: reason.charAt(0).toLocaleLowerCase(locale) + reason.slice(1) });
}

/** "14 700 / 48 213": the objects of the old storage erased so far, with the locale's separators. */
/** The sentence of the erase dialog, with the thousands separated. */
export function eraseConfirmText(where: string, objects: number, locale: Locale): string {
	return m.move_old_erase_text({ where, objects: number(locale).format(objects) });
}

export function forgetConfirmText(where: string, objects: number, locale: Locale): string {
	return m.move_old_forget_text({ where, objects: number(locale).format(objects) });
}

export function eraseProgressText(erased: number, total: number, locale: Locale): string {
	return m.move_old_erase_progress({
		done: number(locale).format(erased),
		total: number(locale).format(total)
	});
}

/** Why an erase of the old storage stopped (the move is back to `switched` with a reason). */
export function oldReasonText(move: StorageMove | null | undefined): string {
	switch (move?.reason) {
		case 'erase_failed':
			return m.move_reason_erase_failed();
		case 'current_incomplete':
			// Without a name (the file's name is not always known): a sentence with no gap in it.
			return move.reasonName
				? m.move_reason_current_incomplete({ name: move.reasonName })
				: m.move_reason_current_incomplete_unnamed();
		case 'old_in_use':
			return m.move_reason_old_in_use();
		default:
			return '';
	}
}

/**
 * What the Forget window adds when the erase stopped because a file is missing from the
 * current storage (#125): emptying the old storage by hand would lose that file. Empty for
 * any other reason.
 */
export function forgetMissingText(move: StorageMove | null | undefined): string {
	if (move?.reason !== 'current_incomplete') return '';
	return move.reasonName
		? m.move_old_forget_missing({ name: move.reasonName })
		: m.move_old_forget_missing_unnamed();
}

const REFUSALS: Record<StorageMoveRefusal, () => string> = {
	storage_unavailable: m.move_refusal_storage_unavailable,
	vault_locked: m.move_refusal_vault_locked,
	backup_running: m.move_refusal_backup_running,
	move_running: m.move_refusal_move_running,
	old_storage_kept: m.move_refusal_old_storage_kept,
	same_storage: m.move_refusal_same_storage,
	prefix_required: m.move_refusal_prefix_required,
	prefix_overlap: m.move_refusal_prefix_overlap,
	offsite_overlaps: m.move_refusal_offsite_overlaps,
	target_unreachable: m.move_refusal_target_unreachable,
	target_not_empty: m.move_refusal_target_not_empty,
	no_space: m.move_refusal_no_space,
	object_too_large: m.move_refusal_object_too_large,
	files_crypt_running: m.move_refusal_files_crypt_running,
	files_encrypted: m.move_refusal_files_encrypted
};

/**
 * One sentence per refusal. With an old storage still kept and the current
 * one not answering, the person must not be pushed to erase the old one: it
 * may be the only copy (so the text says to repair the current storage).
 */
export function refusalText(
	refusal: StorageMoveRefusal,
	current?: Pick<AdminStorage, 'state'> | null
): string {
	if (refusal === 'old_storage_kept' && current && current.state !== 'ready') {
		return m.move_refusal_old_storage_kept_unavailable();
	}
	return REFUSALS[refusal]();
}

/** The targets offered: "Un autre S3" only when the storage in use already is S3. */
export function targetsFor(current: StorageBackend): Array<{ id: 'local' | 's3'; label: string }> {
	return current === 's3'
		? [
				{ id: 'local', label: m.move_target_local() },
				{ id: 's3', label: m.move_target_other_s3() }
			]
		: [{ id: 's3', label: m.move_target_s3() }];
}

/** What the form holds for an S3 target (the prefix is required here, unlike the setup). */
export interface MoveS3Values {
	endpoint: string;
	region: string;
	prefix: string;
	bucket: string;
	accessKey: string;
	secretKey: string;
	pathStyle: boolean;
}

export const emptyS3 = (): MoveS3Values => ({
	endpoint: '',
	region: '',
	prefix: 'orrby/',
	bucket: '',
	accessKey: '',
	secretKey: '',
	pathStyle: false
});

/** The folder of an S3 target is required: the server cannot list a bucket without one. */
export function prefixMissing(prefix: string | undefined): boolean {
	return (prefix ?? '').trim().replace(/^\/+|\/+$/g, '') === '';
}

/** The body of `check` and `start`: the keys go with it and are never kept after. */
export function targetOf(kind: 'local' | 's3', s3: MoveS3Values): StorageMoveTarget {
	if (kind === 'local') return { target: { backend: 'local' } };
	const config: S3Config = {
		endpoint: s3.endpoint.trim(),
		region: s3.region.trim(),
		bucket: s3.bucket.trim(),
		prefix: s3.prefix.trim(),
		accessKey: s3.accessKey.trim(),
		secretKey: s3.secretKey,
		pathStyle: s3.pathStyle
	};
	return { target: { backend: 's3', s3: config } };
}

/** The cap of old versions changes: the window asks for a box to tick before the button works. */
export function needsCapAck(check: StorageMoveCheck | null): boolean {
	return check?.historyCap != null;
}

/** The start request: `acceptHistoryCap` only says what the person ticked, and only when it was asked. */
export function startBody(
	target: StorageMoveTarget,
	check: StorageMoveCheck | null,
	ticked: boolean
): StorageMoveStart {
	return { ...target, acceptHistoryCap: needsCapAck(check) && ticked };
}

/** The banner of the home page: the copy running, or the old storage kept for over 30 days. */
export function moveBannerText(
	move: StorageMove | null,
	old: OldStorage | null,
	locale: Locale
): string | null {
	if (move != null && isOpen(move) && move.state !== 'failed') {
		const sizes = {
			done: formatBytes(move.doneBytes, locale),
			total: formatBytes(move.totalBytes, locale)
		};
		return move.state === 'paused' ? m.move_banner_paused(sizes) : m.move_banner_running(sizes);
	}
	if (old?.remind) return m.move_banner_old();
	return null;
}

/** What a refused call says, in a sentence: the same words wherever the call was made from. */
export function errorText(error: unknown, current?: Pick<AdminStorage, 'state'> | null): string {
	if (!(error instanceof ApiError)) return m.err_generic();
	switch (error.code) {
		case 'cancelled':
			return m.confirm_cancelled_note();
		case 'network':
			return m.err_network();
		case 'storage_move_running':
			return m.move_err_running();
		case 'backup_running':
			return m.move_err_backup_running();
		case 'move_history_cap':
			return m.move_err_cap_changed();
		case 'move_bad_state':
			return m.move_err_bad_state();
		case 'move_problems_changed':
			return m.move_err_problems_changed();
		case 'vault_locked':
			return m.move_err_vault();
		case 'files_crypt_running':
			// Erasing the old storage during a pass of the encryption of the files (409).
			return m.move_refusal_files_crypt_running();
		case 'storage_unavailable':
			return m.move_old_refusal_storage_unavailable();
		case 'old_unreachable':
			return m.move_old_refusal_old_unreachable();
		case 'old_is_current':
			return m.move_refusal_old_is_current();
		case 'move_refused': {
			const refusal = error.details?.refusal as StorageMoveRefusal | undefined;
			return refusal && refusal in REFUSALS ? refusalText(refusal, current) : m.err_generic();
		}
		case 'validation':
			return error.fields?.['target.s3.prefix'] ? m.move_err_prefix() : m.err_generic();
		default:
			return m.err_generic();
	}
}
