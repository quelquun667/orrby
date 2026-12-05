import type { ApiError } from '#lib/api/client.ts';
import type { CheckFinding, FieldErrors } from '#lib/api/types.ts';
import type { S3Key, S3Values } from '#lib/components/storage/S3Fields.svelte';
import * as m from '#lib/paraglide/messages.js';
import { isBucketName, isEndpointUrl, isPrefix } from '#lib/setup/model.ts';
import type {
	BackupState,
	OffsiteErrorCode,
	OffsiteRequest,
	OffsiteState,
	OffsiteTrigger
} from './types.ts';

/*
 * The rules of the off-site copy screens without Svelte or the network: the
 * form as typed against the one saved, what the browser can refuse before
 * the call (a setting that cannot work is never sent), the answers of the
 * server in words, and the S3 reasons of the restore from a bucket. The keys
 * are never kept here: they live in the field until the call is made.
 */

/** The fields the form can mark. `keep` is the number of archives kept. */
export type OffsiteField = S3Key | 'keep';
export type OffsiteProblem = 'required' | 'invalid' | 'keep';

/** The form as the fields show it: everything as typed, the keys empty unless typed. */
export interface OffsiteDraft extends S3Values {
	prefix: string;
	enabled: boolean;
	keep: string;
}

export function offsiteDraftOf(offsite: OffsiteState): OffsiteDraft {
	return {
		enabled: offsite.enabled,
		keep: String(offsite.keep),
		endpoint: offsite.s3.endpoint,
		region: offsite.s3.region,
		prefix: offsite.s3.prefix,
		bucket: offsite.s3.bucket,
		pathStyle: offsite.s3.pathStyle,
		accessKey: '',
		secretKey: ''
	};
}

/** An address as the server compares it: no spaces, no final slash. */
const addressOf = (endpoint: string): string => endpoint.trim().replace(/\/+$/, '');

/** The prefix as the server saves it: no leading slash, one final slash, or nothing. */
const prefixOf = (prefix: string): string => {
	const trimmed = prefix.trim().replace(/^\/+|\/+$/g, '');
	return trimmed === '' ? '' : `${trimmed}/`;
};

/** The saved keys could serve this form: both are saved, for the same address and bucket. */
export function savedKeysFit(draft: OffsiteDraft, saved: OffsiteState): boolean {
	return (
		saved.s3.accessKeySet &&
		saved.s3.secretKeySet &&
		addressOf(draft.endpoint) === addressOf(saved.s3.endpoint) &&
		draft.bucket.trim() === saved.s3.bucket
	);
}

/** Nothing typed for the keys, and the saved ones fit: the server keeps them. */
export function keysKept(draft: OffsiteDraft, saved: OffsiteState): boolean {
	return draft.accessKey === '' && draft.secretKey === '' && savedKeysFit(draft, saved);
}

/** `offsite` of the state, or the setting as it is before any save (the demos older than 1.5 have none). */
export function offsiteOf(state: Pick<BackupState, 'offsite'>): OffsiteState {
	return (
		state.offsite ?? {
			enabled: false,
			keep: 14,
			s3: {
				endpoint: '',
				region: '',
				bucket: '',
				prefix: 'orrby-backups/',
				pathStyle: false,
				accessKeySet: false,
				secretKeySet: false
			},
			same_bucket_as_storage: false,
			running: null,
			last: null,
			next_retry_at: null,
			bucket: null
		}
	);
}

/** The fields that differ from what is saved: what the "Save" bar counts. */
export function offsiteChanges(draft: OffsiteDraft, saved: OffsiteState): number {
	// Off, the other fields are hidden and send nothing: only the switch can be a change.
	if (!draft.enabled) return saved.enabled ? 1 : 0;
	let count = 0;
	if (draft.enabled !== saved.enabled) count++;
	if (draft.keep.trim() !== String(saved.keep)) count++;
	if (addressOf(draft.endpoint) !== addressOf(saved.s3.endpoint)) count++;
	if (draft.region.trim() !== saved.s3.region) count++;
	if (draft.bucket.trim() !== saved.s3.bucket) count++;
	if (prefixOf(draft.prefix) !== prefixOf(saved.s3.prefix)) count++;
	if (draft.pathStyle !== saved.s3.pathStyle) count++;
	if (draft.accessKey !== '') count++;
	if (draft.secretKey !== '') count++;
	return count;
}

export const keepInRange = (keep: number): boolean =>
	Number.isInteger(keep) && keep >= 1 && keep <= 365;

/**
 * What the browser can refuse before the call, field by field. Turned on, a
 * setting needs the address, the bucket, a folder in the bucket (the copies
 * and their clean-up stay under it: never the root) and both keys, unless
 * the saved ones are kept (same address and bucket, none typed), each in the
 * right format. Turned off, nothing is checked: the fields are hidden and
 * `offsiteRequest` sends the saved setting with the switch off.
 */
export function validateOffsite(
	draft: OffsiteDraft,
	saved: OffsiteState
): Partial<Record<OffsiteField, OffsiteProblem>> {
	const problems: Partial<Record<OffsiteField, OffsiteProblem>> = {};
	if (!draft.enabled) return problems;
	const keep = draft.keep.trim();
	if (!/^\d{1,3}$/.test(keep) || !keepInRange(Number(keep))) problems.keep = 'keep';
	const endpoint = draft.endpoint.trim();
	const bucket = draft.bucket.trim();
	const prefix = draft.prefix.trim();
	if (endpoint === '') problems.endpoint = 'required';
	else if (!isEndpointUrl(endpoint)) problems.endpoint = 'invalid';
	if (bucket === '') problems.bucket = 'required';
	else if (!isBucketName(bucket)) problems.bucket = 'invalid';
	if (prefix === '') problems.prefix = 'required';
	else if (!isPrefix(prefix) || prefixOf(prefix) === '') problems.prefix = 'invalid';
	if (!keysKept(draft, saved)) {
		if (draft.accessKey.trim() === '') problems.accessKey = 'required';
		if (draft.secretKey.trim() === '') problems.secretKey = 'required';
	}
	return problems;
}

/**
 * The body of PUT /admin/backup/offsite. Empty keys keep the saved ones: the
 * server decides. Turned off, it is the saved setting with the switch off:
 * what was typed in the hidden fields is not sent.
 */
export function offsiteRequest(draft: OffsiteDraft, saved: OffsiteState): OffsiteRequest {
	if (!draft.enabled) {
		return {
			enabled: false,
			keep: saved.keep,
			s3: {
				endpoint: saved.s3.endpoint,
				region: saved.s3.region,
				bucket: saved.s3.bucket,
				prefix: saved.s3.prefix,
				accessKey: '',
				secretKey: '',
				pathStyle: saved.s3.pathStyle
			}
		};
	}
	return {
		enabled: draft.enabled,
		keep: Number(draft.keep.trim()),
		s3: {
			endpoint: draft.endpoint.trim(),
			region: draft.region.trim(),
			bucket: draft.bucket.trim(),
			prefix: draft.prefix.trim(),
			accessKey: draft.accessKey,
			secretKey: draft.secretKey,
			pathStyle: draft.pathStyle
		}
	};
}

/** The words of a field that cannot be sent. */
export function offsiteProblemText(field: OffsiteField, problem: string): string {
	if (field === 'keep') return m.offsite_err_keep();
	if (problem === 'required') return m.err_required();
	if (field === 'endpoint') return m.err_s3_endpoint_invalid();
	if (field === 'bucket') return m.err_s3_bucket_invalid();
	if (field === 'prefix') return m.err_s3_prefix_invalid();
	return m.err_required();
}

export interface OffsiteSaveFailure {
	/** The fields to mark, in words. */
	fields: Partial<Record<OffsiteField, string>>;
	/** A line under the form, or null. */
	note: string | null;
	/** The lines of the probe that failed (`storage_test_failed`), or null. */
	findings: CheckFinding[] | null;
}

const FIELD_KEYS: Record<string, OffsiteField> = {
	's3.endpoint': 'endpoint',
	's3.region': 'region',
	's3.bucket': 'bucket',
	's3.prefix': 'prefix',
	's3.accessKey': 'accessKey',
	's3.secretKey': 'secretKey',
	keep: 'keep'
};

/** What a refused save says: the fields of a 422, the probe's lines, or one sentence. `cancelled` says nothing. */
export function offsiteSaveFailure(error: ApiError): OffsiteSaveFailure | null {
	const none: OffsiteSaveFailure = { fields: {}, note: null, findings: null };
	switch (error.code) {
		case 'cancelled':
			return null;
		case 'invalid_keep':
			return { ...none, fields: { keep: m.offsite_err_keep() } };
		case 'offsite_overlaps_storage':
			return {
				...none,
				fields: { prefix: m.offsite_err_overlap() },
				note: m.offsite_err_overlap()
			};
		case 'storage_test_failed':
			return { ...none, findings: error.findings ?? [], note: m.offsite_err_test_failed() };
		case 'validation': {
			const fields: Partial<Record<OffsiteField, string>> = {};
			const given: FieldErrors = error.fields ?? {};
			for (const [name, reason] of Object.entries(given)) {
				const key = FIELD_KEYS[name];
				if (key) fields[key] = offsiteProblemText(key, String(reason));
			}
			return Object.keys(fields).length > 0
				? { ...none, fields, note: m.offsite_err_fields() }
				: { ...none, note: m.offsite_err_fields() };
		}
		case 'vault_locked':
			return { ...none, note: m.offsite_err_vault_locked() };
		case 'rate_limited':
		case 'busy':
			return { ...none, note: m.offsite_err_busy() };
		case 'network':
			return { ...none, note: m.err_network() };
		default:
			return { ...none, note: m.err_generic() };
	}
}

/** Why "Copy now" is not offered: nothing saved to copy to, unsaved changes, or a copy already running. */
export type OffsiteRunBlock = 'needs_save' | 'needs_on' | 'running' | null;

export function offsiteRunBlock(saved: OffsiteState, changes: number): OffsiteRunBlock {
	if (saved.running) return 'running';
	if (changes > 0) return 'needs_save';
	if (!saved.enabled) return 'needs_on';
	return null;
}

/** What "Copy now" says when the server refuses it. */
export function offsiteRunErrorText(code: string): string | null {
	switch (code) {
		case 'cancelled':
			return null;
		case 'offsite_off':
			return m.offsite_err_off();
		case 'offsite_running':
			return m.offsite_err_running();
		case 'backup_running':
			return m.offsite_err_backup_running();
		case 'network':
			return m.err_network();
		default:
			return m.err_generic();
	}
}

/** The words of a failed copy, by its code; a code the server adds later falls back to the generic line. */
export function offsiteErrorText(code: string): string {
	switch (code as OffsiteErrorCode) {
		case 'offsite_unreachable':
			return m.offsite_error_unreachable();
		case 'offsite_denied':
			return m.offsite_error_denied();
		case 'offsite_no_bucket':
			return m.offsite_error_no_bucket();
		case 'offsite_size_mismatch':
			return m.offsite_error_size_mismatch();
		case 'offsite_overlaps_storage':
			return m.offsite_error_overlaps();
		case 'offsite_keys_missing':
			return m.offsite_error_keys_missing();
		case 'offsite_folder_unreadable':
			return m.offsite_error_folder();
		case 'offsite_stopped':
			return m.offsite_error_stopped();
		default:
			return m.offsite_error_failed();
	}
}

/** The codes of a failed copy, for the tests that check each has its words. */
export const OFFSITE_ERROR_CODES: readonly OffsiteErrorCode[] = [
	'offsite_unreachable',
	'offsite_denied',
	'offsite_no_bucket',
	'offsite_size_mismatch',
	'offsite_overlaps_storage',
	'offsite_keys_missing',
	'offsite_folder_unreadable',
	'offsite_stopped',
	'offsite_failed'
];

export function offsiteTriggerText(trigger: OffsiteTrigger): string {
	switch (trigger) {
		case 'after_backup':
			return m.offsite_trigger_after_backup();
		case 'retry':
			return m.offsite_trigger_retry();
		case 'enabled':
			return m.offsite_trigger_enabled();
		case 'now':
			return m.offsite_trigger_now();
	}
}

/**
 * A copy cut short by Orrby stopping is not a failure: the server keeps it
 * as `ok: false` with the code `offsite_stopped` (no error also counts), and starts it again
 * after the restart.
 */
export const copyWasStopped = (last: { ok: boolean; error: { code: string } | null }): boolean =>
	!last.ok && (last.error === null || last.error.code === 'offsite_stopped');

/* ---- The restore from a bucket ---- */

/** The `S3Reason` words of a bucket that cannot be read (`error.reason` of `restore_s3_unreachable`). */
export const RESTORE_S3_REASONS: ReadonlySet<string> = new Set([
	'dns',
	'refused',
	'timeout',
	'tls',
	'not_s3',
	'access_key',
	'signature',
	'time_skewed',
	'no_bucket',
	'wrong_region',
	'denied',
	'other'
]);

type Message = (params?: Record<string, string | number>) => string;
const messages = m as unknown as Record<string, Message | undefined>;

/**
 * What a bucket that cannot be read says: the same words as the Storage
 * step's test (`checkup_s3_<reason>`), then what to do. No reason, or one
 * this version does not know: the general line.
 */
export function restoreS3ReasonText(reason: string | undefined): string {
	if (!reason || !RESTORE_S3_REASONS.has(reason)) return m.restore_err_storage();
	const text = messages[`checkup_s3_${reason}`]?.({ step: m.checkup_s3_read_title() });
	const todo = messages[`checkup_s3_${reason}_todo`]?.();
	return [text, todo].filter(Boolean).join(' ') || m.restore_err_storage();
}

/** What the browser can refuse before listing or downloading: the keys, the address, the bucket. The folder may be empty here. */
export function validateBucketForm(
	values: S3Values
): Partial<Record<S3Key, 'required' | 'invalid'>> {
	const problems: Partial<Record<S3Key, 'required' | 'invalid'>> = {};
	const endpoint = values.endpoint.trim();
	const bucket = values.bucket.trim();
	if (endpoint === '') problems.endpoint = 'required';
	else if (!isEndpointUrl(endpoint)) problems.endpoint = 'invalid';
	if (bucket === '') problems.bucket = 'required';
	else if (!isBucketName(bucket)) problems.bucket = 'invalid';
	if (!isPrefix((values.prefix ?? '').trim())) problems.prefix = 'invalid';
	if (values.accessKey.trim() === '') problems.accessKey = 'required';
	if (values.secretKey.trim() === '') problems.secretKey = 'required';
	return problems;
}
