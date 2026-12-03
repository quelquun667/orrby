import {
	HISTORY_UNQUOTED_MAX_BYTES,
	HISTORY_UNQUOTED_MIN_BYTES,
	type AddonSettingsProblem,
	type HistorySettings
} from '#lib/api/types.ts';

/*
 * The settings of the version history component (Administration >
 * Components), as pure functions: what the server stored read with the
 * defaults, the form's draft (text, as typed), its checks (the same bounds as
 * the server's, so a wrong value is refused before any call), and the body of
 * the PUT. The server checks again and its answer wins.
 */

export const RETENTION_MIN_DAYS = 1;
export const RETENTION_MAX_DAYS = 365;
export const RETENTION_DEFAULT_DAYS = 30;

/** A gigabyte is 10^9 bytes (decimal), as the server's bounds are. */
export const BYTES_PER_GB = 1_000_000_000;
export const CAP_MIN_GB = HISTORY_UNQUOTED_MIN_BYTES / BYTES_PER_GB;
export const CAP_MAX_GB = HISTORY_UNQUOTED_MAX_BYTES / BYTES_PER_GB;

/** What the form holds: the fields as typed. */
export interface SettingsDraft {
	retentionDays: string;
	/** The box "Default": no cap is sent, the component uses its own. */
	capDefault: boolean;
	/** The cap in GB, typed; only read when `capDefault` is off. */
	capGb: string;
}

export type SettingsErrors = Partial<
	Record<'retentionDays' | 'unquotedMaxBytes', AddonSettingsProblem>
>;

/** The settings the server stored (`{}` while never set), each missing or wrong value replaced by its default. */
export function readSettings(raw: Record<string, unknown>): HistorySettings {
	const days = raw.retentionDays;
	const cap = raw.unquotedMaxBytes;
	return {
		retentionDays:
			typeof days === 'number' &&
			Number.isInteger(days) &&
			days >= RETENTION_MIN_DAYS &&
			days <= RETENTION_MAX_DAYS
				? days
				: RETENTION_DEFAULT_DAYS,
		unquotedMaxBytes:
			typeof cap === 'number' &&
			Number.isInteger(cap) &&
			cap >= HISTORY_UNQUOTED_MIN_BYTES &&
			cap <= HISTORY_UNQUOTED_MAX_BYTES
				? cap
				: null
	};
}

/** Bytes as a number of GB to type: "50" for 50 000 000 000, "1.5" for 1 500 000 000. */
export function bytesToGb(bytes: number): string {
	return String(bytes / BYTES_PER_GB);
}

export function draftOf(settings: HistorySettings): SettingsDraft {
	return {
		retentionDays: String(settings.retentionDays),
		capDefault: settings.unquotedMaxBytes === null,
		capGb: settings.unquotedMaxBytes === null ? '' : bytesToGb(settings.unquotedMaxBytes)
	};
}

/** The cap typed, in bytes; null when it is not a number ("1,5" and "1.5" both read). */
function capBytes(typed: string): number | null {
	const text = typed.trim().replace(',', '.');
	if (!/^\d+(\.\d+)?$/.test(text)) return null;
	return Math.round(Number(text) * BYTES_PER_GB);
}

/** The refused fields of a draft, keyed as the server's 422 is; empty when all is fine. */
export function validate(draft: SettingsDraft): SettingsErrors {
	const errors: SettingsErrors = {};
	const days = draft.retentionDays.trim();
	if (
		!/^\d+$/.test(days) ||
		Number(days) < RETENTION_MIN_DAYS ||
		Number(days) > RETENTION_MAX_DAYS
	) {
		errors.retentionDays = 'addon_history_settings_retention_range';
	}
	if (!draft.capDefault) {
		const bytes = capBytes(draft.capGb);
		if (
			bytes === null ||
			bytes < HISTORY_UNQUOTED_MIN_BYTES ||
			bytes > HISTORY_UNQUOTED_MAX_BYTES
		) {
			errors.unquotedMaxBytes = 'addon_history_settings_cap_range';
		}
	}
	return errors;
}

/** The body of the PUT: the whole object. Only for a draft that `validate` accepts. */
export function bodyOf(draft: SettingsDraft): HistorySettings {
	return {
		retentionDays: Number(draft.retentionDays.trim()),
		unquotedMaxBytes: draft.capDefault ? null : capBytes(draft.capGb)
	};
}

/** The draft differs from what is saved: the Save button waits for it. */
export function changed(draft: SettingsDraft, saved: HistorySettings): boolean {
	const was = draftOf(saved);
	return (
		draft.retentionDays.trim() !== was.retentionDays ||
		draft.capDefault !== was.capDefault ||
		(!draft.capDefault && draft.capGb.trim().replace(',', '.') !== was.capGb)
	);
}
