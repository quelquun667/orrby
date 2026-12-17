import { ApiError } from '#lib/api/client.ts';
import type {
	AdminStorage,
	FilesCryptProblem,
	FilesCryptRefusal,
	FilesCryptWarning,
	FilesEncryption,
	RecoveryKeyFile
} from '#lib/api/types.ts';
import { formatBytes } from '#lib/i18n/format.ts';
import * as m from '#lib/paraglide/messages.js';
import type { Locale } from '#lib/paraglide/runtime.js';
import { durationText } from '#lib/storage/move.ts';

/*
 * What the screens of the encryption of the files (1.12.0) decide, apart
 * from drawing: which state is a pass, which buttons a state has, the words
 * for a warning, a refusal, a pause and an error, and the download of the
 * recovery file. Nothing here makes or reads a key: the server does, and the
 * text of the recovery file only goes from its answer to the downloaded file.
 */

/** The page reads the state again this often while a pass runs (as the storage move does). */
export const POLL_MS = 2000;

/** A pass is open: files are being encrypted or decrypted, paused or not. */
export function isPass(encryption: FilesEncryption | null | undefined): boolean {
	return encryption?.state === 'encrypting' || encryption?.state === 'decrypting';
}

/** A pass that is moving (the page reads it again every `POLL_MS`). */
export function isRunning(encryption: FilesEncryption | null | undefined): boolean {
	return isPass(encryption) && encryption?.paused === false;
}

/** The key is made but nothing was encrypted: "Encrypt later", or a window closed after the download. */
export function isPrepared(encryption: FilesEncryption): boolean {
	return encryption.state === 'off' && encryption.keyId !== undefined && encryption.keyId !== '';
}

/** Whole percent of the bytes done (files when no size is known). */
export function percentDone(encryption: FilesEncryption): number {
	const [done, total] =
		encryption.bytesTotal > 0
			? [encryption.bytesDone, encryption.bytesTotal]
			: [encryption.objectsDone, encryption.objectsTotal];
	if (total <= 0) return 0;
	return Math.max(0, Math.min(100, Math.floor((done / total) * 100)));
}

const nf = new Map<string, Intl.NumberFormat>();
function count(locale: Locale, value: number): string {
	let formatter = nf.get(locale);
	if (!formatter) {
		formatter = new Intl.NumberFormat(locale);
		nf.set(locale, formatter);
	}
	return formatter.format(value);
}

/** "12 400 / 48 213 files, 31 / 112 GB, about 18 min"; without the time when the server has none. */
export function progressText(encryption: FilesEncryption, locale: Locale): string {
	const params = {
		done: count(locale, encryption.objectsDone),
		total: count(locale, encryption.objectsTotal),
		doneSize: formatBytes(encryption.bytesDone, locale),
		totalSize: formatBytes(encryption.bytesTotal, locale)
	};
	return encryption.etaSeconds === undefined
		? m.crypt_progress_no_eta(params)
		: m.crypt_progress({ ...params, left: durationText(encryption.etaSeconds, locale) });
}

/** What a pause says; the pause the administrator asked for is no problem. */
export function reasonText(encryption: FilesEncryption): string {
	switch (encryption.reason) {
		case 'admin':
			return m.crypt_reason_admin();
		case 'service_down':
			return m.crypt_reason_service_down();
		case 'key_locked':
			return m.crypt_reason_key_locked();
		case 'problems':
			return m.crypt_reason_problems({ count: encryption.problems });
		default:
			return '';
	}
}

/** The buttons a state of the pass has (B-B4 gives a pause for problems its two ways out). */
export function controlsOf(encryption: FilesEncryption): {
	pause: boolean;
	resume: boolean;
	retry: boolean;
	approve: boolean;
	disable: boolean;
	again: boolean;
} {
	const pass = isPass(encryption);
	const stuck = pass && encryption.paused && encryption.reason === 'problems';
	const blocking = encryption.blockingProblems > 0;
	return {
		pause: pass && !encryption.paused,
		// A pause for problems waits for them: "Resume" is refused (`problems_left`) while some block,
		// and a turning off with files to accept has "Turn off anyway" instead.
		resume:
			pass &&
			encryption.paused &&
			!(stuck && (blocking || encryption.state === 'decrypting')),
		retry: stuck && blocking,
		approve: stuck && encryption.state === 'decrypting' && !blocking && encryption.problems > 0,
		disable: stuck && encryption.state === 'encrypting',
		again: stuck && encryption.state === 'decrypting'
	};
}

/** One paragraph per warning of the bucket (V1, V2 and the copy off site). */
export function warningText(warning: FilesCryptWarning, oldBucket?: string): string {
	switch (warning) {
		case 'versions_kept':
			return m.crypt_warn_versions_kept();
		case 'versions_history':
			return m.crypt_warn_versions_history();
		case 'versions_unknown':
			return m.crypt_warn_versions_unknown();
		case 'object_lock':
			return m.crypt_warn_object_lock();
		case 'replication':
			return m.crypt_warn_replication();
		case 'old_storage_plain':
			return m.crypt_warn_old_storage({ bucket: oldBucket ?? '' });
		case 'offsite_unprotected':
			return m.crypt_warn_offsite();
	}
}

/** Why the window of the activation shows nothing more. */
export function refusalText(refusal: FilesCryptRefusal): string {
	switch (refusal) {
		case 'local_storage':
			return m.crypt_refused_local_storage();
		case 'storage_move_running':
			return m.crypt_refused_move();
		case 'restore_running':
			return m.crypt_err_restore();
		case 'files_crypt_running':
			return m.move_refusal_files_crypt_running();
		case 'vault_locked':
			return m.move_err_vault();
	}
}

/** What went wrong in a call, in a sentence. */
export function errorText(error: unknown): string {
	if (!(error instanceof ApiError)) return m.err_generic();
	switch (error.code) {
		case 'cancelled':
			return m.confirm_cancelled_note();
		case 'network':
			return m.err_network();
		case 'files_crypt_running':
		case 'files_crypt_off':
		case 'files_key_none':
		case 'files_key_changed':
		case 'not_allowed':
		case 'not_running':
		case 'not_paused':
			return m.crypt_err_state();
		case 'problems_left':
			return m.crypt_err_problems_left();
		case 'problems_changed':
			return m.crypt_err_problems_changed();
		case 'recovery_not_downloaded':
			return m.crypt_err_not_downloaded();
		case 'recovery_not_stored':
		case 'plain_copies_not_accepted':
			return m.crypt_err_not_ticked();
		case 'files_key_locked':
			return m.crypt_err_key_locked();
		case 'files_key_unknown':
			return m.err_files_key_unknown();
		case 'file_damaged':
			return m.err_file_damaged();
		case 'vault_locked':
			return m.move_err_vault();
		case 'storage_move_running':
			return m.crypt_refused_move();
		case 'writes_running':
			return m.crypt_refused_writes();
		case 'restore_running':
			return m.crypt_err_restore();
		case 'local_storage':
			return m.crypt_err_local();
		default:
			return m.err_generic();
	}
}

/** The kind of a problem, in words. */
export function problemKindText(kind: FilesCryptProblem['kind']): string {
	switch (kind) {
		case 'missing':
			return m.crypt_problem_missing();
		case 'damaged':
			return m.crypt_problem_damaged();
		case 'unknown_key':
			return m.crypt_problem_unknown_key();
		case 'mismatch':
			return m.crypt_problem_mismatch();
		case 'read_failed':
			return m.crypt_problem_read_failed();
		case 'foreign_header':
			return m.crypt_problem_foreign_header();
	}
}

/** What the object is, in words: the file's name, or what it belongs to (never a path of the person). */
export function problemName(problem: FilesCryptProblem): string {
	if (problem.nodeName) return problem.nodeName;
	if (problem.thumbOf) return m.crypt_problem_thumbnail_of({ name: problem.thumbOf });
	if (problem.versionOf) return m.crypt_problem_version_of({ name: problem.versionOf });
	if (problem.addonId) return m.crypt_problem_addon({ name: problem.addonId });
	return m.crypt_problem_unnamed({ key: problem.key });
}

/** The old S3 storage a move keeps: the window of the turning off says it stays encrypted when the files are. */
export function oldS3Kept(storage: Pick<AdminStorage, 'old'>): boolean {
	return storage.old?.side.backend === 's3' && storage.old.encrypted === true;
}

/** Gives the recovery file to the browser as a download (the text is never kept or shown). */
export function downloadKeyFile(file: RecoveryKeyFile): void {
	const url = URL.createObjectURL(new Blob([file.text], { type: 'text/plain;charset=utf-8' }));
	const link = document.createElement('a');
	link.href = url;
	link.download = file.fileName;
	document.body.append(link);
	link.click();
	link.remove();
	setTimeout(() => URL.revokeObjectURL(url), 1000);
}
