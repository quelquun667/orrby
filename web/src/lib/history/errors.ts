import { fileErrorMessage } from '#lib/files/errors.ts';
import { formatExactDate } from '#lib/i18n/format.ts';
import { getLocale } from '#lib/i18n/locale.ts';
import * as m from '#lib/paraglide/messages.js';
import { MAX_RESTORE_CHANGES, failureOf } from './contract.ts';

/** Why a history route or a restore failed, in the UI's words. */
export function historyErrorMessage(error: unknown): string {
	const failure = failureOf(error);
	switch (failure.kind) {
		case 'unavailable':
			return m.history_err_unavailable();
		case 'before_floor':
			return failure.floor === undefined
				? m.history_err_load()
				: m.history_err_before_floor({
						date: formatExactDate(new Date(failure.floor * 1000), getLocale())
					});
		case 'version_gone':
			return m.history_err_version_gone();
		case 'too_large':
			return m.history_err_too_big({ max: MAX_RESTORE_CHANGES.toLocaleString(getLocale()) });
		case 'plan_changed':
			return m.history_err_plan_changed();
		case 'busy':
			return m.history_err_busy();
		case 'rate_limited':
			return m.history_err_rate_limited();
		case 'not_then':
			return m.history_err_not_then();
		case 'in_trash':
			return m.history_err_in_trash();
		case 'quota_exceeded':
			return m.history_err_quota();
		default:
			return fileErrorMessage(error);
	}
}
