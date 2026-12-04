import { describe, expect, it } from 'vitest';
import type { AuditAction, AuditEvent } from '#lib/api/types.ts';
import type { Locale } from '#lib/paraglide/runtime.js';
import { AUDIT_AREAS, areaLabel, describeEvent as sentence } from './journal.ts';

/** The sentence, with the non-breaking spaces of the sizes written as plain ones. */
const describeEvent = (e: AuditEvent, locale: Locale) =>
	sentence(e, locale).replace(/[\u00a0\u202f]/g, ' ');

/*
 * The server backup in the Journal (1.4): each of the five actions has its
 * sentence in French and in English, with the details the server writes
 * (internal/audit: name, bytes, missing, objects, reason, enabled, frequency,
 * weekday, time, keep, passphrase_changed), and the filter "Server backup".
 */
const event = (
	action: AuditAction,
	details: AuditEvent['details'] = {},
	actor: AuditEvent['actor'] = { id: 1, name: 'alex' }
): AuditEvent => ({
	id: 1,
	at: '2026-12-05T03:00:00Z',
	actor,
	action,
	target: null,
	space: null,
	ip: '192.168.1.20',
	details
});

describe('the Journal and the server backup', () => {
	it('has the filter "Server backup"', () => {
		expect(AUDIT_AREAS).toContain('backup');
		expect(areaLabel('backup', 'fr')).toBe('Sauvegarde du serveur');
		expect(areaLabel('backup', 'en')).toBe('Server backup');
	});

	it('tells a download, with its size', () => {
		const e = event('backup.download', { bytes: 2048, missing: 2 });
		expect(describeEvent(e, 'fr')).toBe(
			'alex a téléchargé une sauvegarde du serveur (2 Ko, 2 objets manquants)'
		);
		expect(describeEvent(e, 'en')).toBe(
			'alex downloaded a server backup (2 KB, 2 missing objects)'
		);
	});

	it('tells a download stopped on the way as interrupted, not as a whole one', () => {
		const cut = event('backup.download', { mode: 'browser', bytes: 2048, reason: 'cancelled' });
		expect(describeEvent(cut, 'fr')).toBe(
			'Le téléchargement d’une sauvegarde du serveur par alex a été interrompu (2 Ko, connexion coupée)'
		);
		expect(describeEvent(cut, 'en')).toBe(
			'A download of a server backup by alex was interrupted (2 KB, connection lost)'
		);
		const failed = event('backup.download', { mode: 'browser', bytes: 0, reason: 'failed' });
		expect(describeEvent(failed, 'fr')).toBe(
			'Le téléchargement d’une sauvegarde du serveur par alex a été interrompu (0 o, erreur du serveur)'
		);
		// The command's failure gives the code.
		const full = event('backup.download', {
			mode: 'command',
			bytes: 10,
			reason: 'backup_no_space'
		});
		expect(describeEvent(full, 'en')).toBe(
			'A download of a server backup by alex was interrupted (10 B, no room left)'
		);
	});

	it('tells a backup of the folder: by someone, by the schedule, and a failure', () => {
		const done = { name: 'orrby-backup-20261205T030000Z.orrby', bytes: 1048576 };
		expect(describeEvent(event('backup.folder', done), 'fr')).toBe(
			'alex a lancé la sauvegarde orrby-backup-20261205T030000Z.orrby dans le dossier (1 Mo)'
		);
		expect(describeEvent(event('backup.folder', done, null), 'fr')).toBe(
			'La sauvegarde automatique a écrit orrby-backup-20261205T030000Z.orrby dans le dossier (1 Mo)'
		);
		expect(describeEvent(event('backup.folder', done, null), 'en')).toBe(
			'The automatic backup wrote orrby-backup-20261205T030000Z.orrby in the folder (1 MB)'
		);
		const failed = { reason: 'backup_no_space' };
		expect(describeEvent(event('backup.folder', failed, null), 'fr')).toBe(
			'La sauvegarde automatique dans le dossier a échoué (plus de place)'
		);
		expect(describeEvent(event('backup.folder', failed), 'en')).toBe(
			'The backup started by alex in the folder failed (no room left)'
		);
	});

	it('tells the schedule, never a passphrase', () => {
		const e = event('backup.schedule', {
			enabled: true,
			frequency: 'weekly',
			weekday: 0,
			time: '03:00',
			keep: 7,
			passphrase_changed: true
		});
		expect(describeEvent(e, 'fr')).toBe(
			'alex a changé la sauvegarde automatique (activée, chaque dimanche à 03:00, garde les 7 dernières, phrase de passe changée)'
		);
		expect(describeEvent(e, 'en')).toBe(
			'alex changed the automatic backup (on, every Sunday at 03:00, keeps the last 7, passphrase changed)'
		);
		const off = event('backup.schedule', { enabled: false });
		expect(describeEvent(off, 'fr')).toBe(
			'alex a changé la sauvegarde automatique (désactivée)'
		);
	});

	it('tells a file of the folder downloaded, and the restore', () => {
		const archive = event('backup.archive_download', { name: 'orrby-backup-1.orrby' });
		expect(describeEvent(archive, 'fr')).toBe(
			'alex a téléchargé la sauvegarde orrby-backup-1.orrby du dossier'
		);
		const restore = event('backup.restore', { objects: 1, bytes: 2048 }, null);
		expect(describeEvent(restore, 'fr')).toBe(
			'Le serveur a été restauré depuis une sauvegarde (1 objet, 2 Ko)'
		);
		expect(describeEvent(restore, 'en')).toBe(
			'The server was restored from a backup (1 object, 2 KB)'
		);
	});

	it('says nothing the generic line would say, for any of the five', () => {
		const actions: AuditAction[] = [
			'backup.download',
			'backup.folder',
			'backup.schedule',
			'backup.archive_download',
			'backup.restore'
		];
		for (const action of actions) {
			for (const locale of ['fr', 'en'] as const) {
				const text = describeEvent(event(action), locale);
				expect(text, `${locale} ${action}`).not.toContain(action);
				expect(text, `${locale} ${action}`).not.toMatch(/undefined|\{\w+\}/);
			}
		}
	});
});
