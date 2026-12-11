import type { AuditEvent } from '#lib/api/types.ts';
import { formatBytes } from '#lib/i18n/format.ts';
import * as m from '#lib/paraglide/messages.js';
import type { Locale } from '#lib/paraglide/runtime.js';

/*
 * The sentences of the server backup in the Journal (1.4): a download, a
 * backup written in the folder (done or failed, started by someone or by the
 * schedule), a change of the schedule, a file of the folder downloaded, and
 * the restore at the first start of a restored server. The details are the
 * server's (internal/audit): `name`, `bytes`, `missing`, `objects`, `reason`,
 * `enabled`, `frequency`, `weekday`, `time`, `keep`, `passphrase_changed`,
 * and, since 1.8 (#94), `protection` (`passphrase` or `none`), `unprotected`
 * (the copies sent to the bucket without a passphrase), `no_passphrase` and
 * `passphrase_removed`. The passphrase is never in an event.
 */

type Details = AuditEvent['details'];

const text = (value: unknown): string => (typeof value === 'string' ? value : '');
const count = (value: unknown): number => (typeof value === 'number' ? value : 0);

/** The name of a weekday (0 is Sunday), in the language asked. */
export function weekdayName(weekday: number, locale: Locale): string {
	// 2026-11-29 is a Sunday.
	const date = new Date(Date.UTC(2026, 10, 29 + (weekday % 7)));
	return new Intl.DateTimeFormat(locale, { weekday: 'long', timeZone: 'UTC' }).format(date);
}

/** Why a backup failed, in words when the server's code is known. */
export function failureReason(reason: string, locale: Locale): string {
	const o = { locale };
	switch (reason) {
		case 'backup_no_space':
			return m.journal_backup_reason_no_space({}, o);
		case 'passphrase_not_set':
			return m.journal_backup_reason_no_passphrase({}, o);
		case 'backup_folder_unusable':
			return m.journal_backup_reason_folder({}, o);
		case 'storage_unavailable':
			return m.journal_backup_reason_storage({}, o);
		// A download stopped on the way (internal/api: exportCancelled, exportFailed).
		case 'cancelled':
			return m.journal_backup_reason_cancelled({}, o);
		case 'failed':
		case 'backup_failed':
			return m.journal_backup_reason_failed({}, o);
		default:
			return reason;
	}
}

/** Why an off-site copy failed, in a few words, by the server's code. */
export function offsiteReason(reason: string, locale: Locale): string {
	const o = { locale };
	switch (reason) {
		case 'offsite_unreachable':
			return m.journal_offsite_reason_unreachable({}, o);
		case 'offsite_denied':
			return m.journal_offsite_reason_denied({}, o);
		case 'offsite_no_bucket':
			return m.journal_offsite_reason_no_bucket({}, o);
		case 'offsite_size_mismatch':
			return m.journal_offsite_reason_size_mismatch({}, o);
		case 'offsite_overlaps_storage':
			return m.journal_offsite_reason_overlaps({}, o);
		case 'offsite_keys_missing':
			return m.journal_offsite_reason_keys_missing({}, o);
		case 'offsite_folder_unreadable':
			return m.journal_offsite_reason_folder({}, o);
		default:
			return m.journal_offsite_reason_failed({}, o);
	}
}

/**
 * A backup written without a passphrase (1.8): its line says so, and the
 * Journal may draw it as a warning (`backupEventWarns`), not as an error.
 */
const unprotectedPart = (d: Details, locale: Locale): string[] =>
	d.protection === 'none' ? [m.backup_no_passphrase_journal({}, { locale })] : [];

/**
 * The line of this event deserves the colour of a warning: a backup (a
 * download, a file in the folder, a restore) made without a passphrase, a
 * schedule turned to "without", or copies sent to a bucket without one.
 */
export function backupEventWarns(event: AuditEvent): boolean {
	const d: Details = event.details ?? {};
	if (d.protection === 'none') return true;
	if (event.action === 'backup.schedule') return d.no_passphrase === true;
	if (event.action === 'backup.offsite_copy') return count(d.unprotected) > 0;
	return false;
}

const parens = (parts: string[], locale: Locale): string =>
	parts.length > 0 ? m.journal_parens({ text: parts.join(', ') }, { locale }) : '';

/** The sentence of a `backup.*` action, or null for any other. */
export function describeBackupEvent(
	event: AuditEvent,
	actor: string,
	locale: Locale
): string | null {
	const o = { locale };
	const d: Details = event.details ?? {};
	const name = text(d.name);
	const size = typeof d.bytes === 'number' ? [formatBytes(d.bytes, locale)] : [];
	const missing =
		count(d.missing) > 0 ? [m.journal_backup_part_missing({ count: count(d.missing) }, o)] : [];
	switch (event.action) {
		case 'backup.download': {
			// A `reason`: the download stopped on the way (the browser's
			// connection lost, a server error) and the file is incomplete.
			const reason = text(d.reason);
			if (reason) {
				return m.journal_backup_download_stopped(
					{ actor, detail: parens([...size, failureReason(reason, locale)], locale) },
					o
				);
			}
			return m.journal_backup_download(
				{
					actor,
					detail: parens([...size, ...missing, ...unprotectedPart(d, locale)], locale)
				},
				o
			);
		}
		case 'backup.folder': {
			const manual = event.actor !== null;
			const reason = text(d.reason);
			if (reason) {
				const detail = parens([failureReason(reason, locale)], locale);
				return manual
					? m.journal_backup_folder_failed_manual({ actor, detail }, o)
					: m.journal_backup_folder_failed_auto({ detail }, o);
			}
			const detail = parens([...size, ...missing, ...unprotectedPart(d, locale)], locale);
			return manual
				? m.journal_backup_folder_manual({ actor, name, detail }, o)
				: m.journal_backup_folder_auto({ name, detail }, o);
		}
		case 'backup.schedule': {
			const parts: string[] = [];
			if (d.enabled === true) parts.push(m.journal_backup_part_on({}, o));
			else if (d.enabled === false) parts.push(m.journal_backup_part_off({}, o));
			const time = text(d.time);
			if (d.frequency === 'weekly' && time) {
				const day = weekdayName(count(d.weekday), locale);
				parts.push(m.journal_backup_part_weekly({ day, time }, o));
			} else if (d.frequency === 'daily' && time) {
				parts.push(m.journal_backup_part_daily({ time }, o));
			}
			if (typeof d.keep === 'number')
				parts.push(m.journal_backup_part_keep({ count: d.keep }, o));
			if (d.no_passphrase === true) parts.push(m.backup_no_passphrase_journal({}, o));
			if (d.passphrase_removed === true)
				parts.push(m.backup_no_passphrase_journal_removed({}, o));
			if (d.passphrase_changed === true) parts.push(m.journal_backup_part_passphrase({}, o));
			return m.journal_backup_schedule({ actor, detail: parens(parts, locale) }, o);
		}
		case 'backup.offsite_settings': {
			const parts: string[] = [];
			if (d.enabled === true) parts.push(m.journal_backup_part_on({}, o));
			else if (d.enabled === false) parts.push(m.journal_backup_part_off({}, o));
			const bucket = text(d.bucket);
			if (bucket && d.enabled !== false)
				parts.push(m.journal_backup_part_bucket({ bucket }, o));
			if (typeof d.keep === 'number' && d.enabled !== false)
				parts.push(m.journal_backup_part_keep({ count: d.keep }, o));
			if (d.keys_changed === true) parts.push(m.journal_backup_part_keys_changed({}, o));
			return m.journal_backup_offsite_settings({ actor, detail: parens(parts, locale) }, o);
		}
		case 'backup.offsite_copy': {
			const reason = text(d.reason);
			// Stopped by Orrby stopping: not a failure.
			if (reason === 'stopped') return m.journal_backup_offsite_copy_stopped({}, o);
			if (d.ok === false || reason) {
				return m.journal_backup_offsite_copy_failed(
					{ detail: parens(reason ? [offsiteReason(reason, locale)] : [], locale) },
					o
				);
			}
			const parts = [
				m.offsite_last_sent({ count: count(d.sent) }, o),
				m.offsite_last_removed({ count: count(d.removed) }, o)
			];
			if (count(d.warnings) > 0)
				parts.push(m.journal_backup_part_warnings({ count: count(d.warnings) }, o));
			if (count(d.unprotected) > 0)
				parts.push(
					m.backup_no_passphrase_journal_count({ count: count(d.unprotected) }, o)
				);
			return m.journal_backup_offsite_copy_ok({ detail: parens(parts, locale) }, o);
		}
		case 'backup.archive_download':
			return m.journal_backup_archive_download({ actor, name }, o);
		case 'backup.restore': {
			const parts = [...size, ...unprotectedPart(d, locale)];
			if (typeof d.objects === 'number') {
				parts.unshift(m.journal_backup_part_objects({ count: d.objects }, o));
			}
			return m.journal_backup_restore({ detail: parens(parts, locale) }, o);
		}
		default:
			return null;
	}
}
