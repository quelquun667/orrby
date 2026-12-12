import { describe, expect, it } from 'vitest';
import { describeBackupEvent, backupEventWarns } from '#lib/admin/journal-backup.ts';
import type { AuditEvent } from '#lib/api/types.ts';
import * as m from '#lib/paraglide/messages.js';
import { addressChoice, restoreBaseUrl, skipsPassphrase } from './restore.ts';
import {
	backupNowReady,
	draftOf,
	restoreErrorText,
	scheduleChanges,
	scheduleRequest,
	validateSchedule
} from './rules.ts';
import type { BackupSchedule } from './types.ts';

/*
 * The backup without a passphrase (1.8, #94), the decisions of the screens
 * without Svelte: when "Back up now" is ready, what the schedule sends, when
 * the restore asks which address to keep, and the lines of the Journal.
 */

const schedule: BackupSchedule = {
	enabled: true,
	frequency: 'daily',
	weekday: 0,
	time: '03:00',
	time_zone: 'UTC',
	keep: 7,
	passphrase_set: true,
	no_passphrase: false
};

describe('"Back up now" is ready', () => {
	it('with the box ticked and no passphrase at all', () => {
		expect(backupNowReady('', '', true)).toBe(true);
	});

	it('not with neither the box nor a passphrase, nor with half of one', () => {
		expect(backupNowReady('', '', false)).toBe(false);
		expect(backupNowReady('a quiet river at dawn', '', false)).toBe(false);
		expect(backupNowReady('short', 'short', false)).toBe(false);
	});

	it('with a good passphrase typed twice and the box not ticked', () => {
		expect(backupNowReady('a quiet river at dawn', 'a quiet river at dawn', false)).toBe(true);
	});
});

describe('the schedule without a passphrase', () => {
	it('sends no_passphrase and never the passphrase typed before the box was ticked', () => {
		const draft = {
			...draftOf(schedule),
			noPassphrase: true,
			passphrase: 'a quiet river at dawn'
		};
		const request = scheduleRequest(draft);
		expect(request.no_passphrase).toBe(true);
		expect(request).not.toHaveProperty('passphrase');
	});

	it('sends nothing about it when the box is not ticked (absent is off)', () => {
		expect(scheduleRequest(draftOf(schedule))).not.toHaveProperty('no_passphrase');
		const typed = scheduleRequest({
			...draftOf(schedule),
			passphrase: 'a quiet river at dawn'
		});
		expect(typed.passphrase).toBe('a quiet river at dawn');
		expect(typed).not.toHaveProperty('no_passphrase');
	});

	it('counts the box as a change, and the field only while it is the one sent', () => {
		const saved = { ...schedule, passphrase_set: false };
		expect(scheduleChanges({ ...draftOf(saved), noPassphrase: true }, saved)).toBe(1);
		expect(
			scheduleChanges(
				{ ...draftOf(saved), noPassphrase: true, passphrase: 'ignored text here' },
				saved
			)
		).toBe(1);
		expect(scheduleChanges(draftOf(saved), saved)).toBe(0);
	});

	it('needs no passphrase when it is on without one, and asks for one when it goes back', () => {
		const none = { ...schedule, passphrase_set: false, no_passphrase: true };
		expect(validateSchedule({ ...draftOf(none), enabled: true }, none)).toEqual({});
		// Back to "with": the erased passphrase must be replaced.
		expect(validateSchedule({ ...draftOf(none), noPassphrase: false }, none)).toEqual({
			passphrase: 'required'
		});
	});

	it('says in words that a backup needs its passphrase', () => {
		expect(restoreErrorText('backup_passphrase_needed')).toBe(
			m.restore_no_passphrase_err_needed()
		);
	});
});

describe('the address the restore keeps', () => {
	const page = 'https://orrby.example.net';

	it('asks when the backup keeps an address that is not the page', () => {
		expect(addressChoice('https://files.example.org', page)).toEqual({
			backup: 'https://files.example.org',
			page
		});
	});

	it('does not ask when the backup has none, or when it is the page', () => {
		expect(addressChoice('', page)).toBeNull();
		expect(addressChoice(undefined, page)).toBeNull();
		expect(addressChoice('https://orrby.example.net', page)).toBeNull();
		// The same origin, written another way.
		expect(addressChoice('HTTPS://Orrby.Example.NET:443', page)).toBeNull();
	});

	it('asks for a scheme or a port that differ', () => {
		expect(addressChoice('http://orrby.example.net', page)).not.toBeNull();
		expect(addressChoice('https://orrby.example.net:8443', page)).not.toBeNull();
	});

	it('does not ask for something that is not an address', () => {
		expect(addressChoice('not an address', page)).toBeNull();
		expect(addressChoice('ftp://files.example.org', page)).toBeNull();
	});

	it('sends the page address only when it was chosen', () => {
		const choice = addressChoice('https://files.example.org', page);
		expect(restoreBaseUrl(choice, 'keep')).toEqual({});
		expect(restoreBaseUrl(choice, 'page')).toEqual({ baseUrl: page });
		expect(restoreBaseUrl(null, 'page')).toEqual({});
	});
});

describe('the passphrase step', () => {
	it('is skipped only for what the server says is without one', () => {
		expect(skipsPassphrase({ protection: 'none' })).toBe(true);
		expect(skipsPassphrase({ protection: 'passphrase' })).toBe(false);
	});
});

describe('the Journal says it', () => {
	const event = (
		action: AuditEvent['action'],
		details: AuditEvent['details'],
		signedIn = true
	): AuditEvent => ({
		id: 1,
		at: '2026-12-11T10:00:00Z',
		actor: signedIn ? { id: 1, name: 'alex' } : null,
		action,
		target: null,
		space: null,
		ip: '192.0.2.1',
		details
	});

	it('marks a backup, a restore and a schedule made without a passphrase', () => {
		const none = m.backup_no_passphrase_journal({}, { locale: 'fr' });
		const download = event('backup.download', { bytes: 2048, protection: 'none' });
		expect(describeBackupEvent(download, 'alex', 'fr')).toContain(none);
		expect(backupEventWarns(download)).toBe(true);
		const folder = event('backup.folder', { name: 'a.orrby', protection: 'none' }, false);
		expect(describeBackupEvent(folder, 'alex', 'fr')).toContain(none);
		const restore = event('backup.restore', { objects: 3, protection: 'none' });
		expect(describeBackupEvent(restore, 'alex', 'fr')).toContain(none);
		const plan = event('backup.schedule', {
			enabled: true,
			no_passphrase: true,
			passphrase_removed: true
		});
		const line = describeBackupEvent(plan, 'alex', 'fr') ?? '';
		expect(line).toContain(none);
		expect(line).toContain(m.backup_no_passphrase_journal_removed({}, { locale: 'fr' }));
		expect(backupEventWarns(plan)).toBe(true);
	});

	it('counts the copies sent without one', () => {
		const copy = event('backup.offsite_copy', {
			ok: true,
			sent: 2,
			removed: 0,
			unprotected: 2
		});
		expect(describeBackupEvent(copy, 'alex', 'fr')).toContain(
			m.backup_no_passphrase_journal_count({ count: 2 }, { locale: 'fr' })
		);
		expect(backupEventWarns(copy)).toBe(true);
	});

	it('says nothing more of a backup with a passphrase', () => {
		const none = m.backup_no_passphrase_journal({}, { locale: 'fr' });
		const download = event('backup.download', { bytes: 2048, protection: 'passphrase' });
		expect(describeBackupEvent(download, 'alex', 'fr')).not.toContain(none);
		expect(backupEventWarns(download)).toBe(false);
		const old = event('backup.download', { bytes: 2048 });
		expect(backupEventWarns(old)).toBe(false);
		const copy = event('backup.offsite_copy', {
			ok: true,
			sent: 1,
			removed: 0,
			unprotected: 0
		});
		expect(backupEventWarns(copy)).toBe(false);
	});
});
