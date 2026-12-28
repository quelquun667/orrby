import { describe, expect, it } from 'vitest';
import type { AuditAction, AuditEvent } from '#lib/api/types.ts';
import { dayAfter, describeEvent, eventWhen, retentionValid } from './journal.ts';

const ALEX = { id: 1, name: 'alex' };

function event(
	action: AuditAction | string,
	over: Partial<Omit<AuditEvent, 'action'>> = {}
): AuditEvent {
	return {
		id: 1,
		at: '2026-11-25T10:00:00Z',
		actor: ALEX,
		action: action as AuditAction,
		target: null,
		space: null,
		ip: '192.168.1.20',
		details: {},
		...over
	};
}

const target = (kind: NonNullable<AuditEvent['target']>['kind'], label: string, id = '7') => ({
	kind,
	id,
	label
});

function fr(e: AuditEvent): string {
	return describeEvent(e, 'fr');
}
function en(e: AuditEvent): string {
	return describeEvent(e, 'en');
}

describe('the sentence of an event of the journal', () => {
	it("tells Orrby's address, old and new, and when the command cleared it", () => {
		const set = event('setting.update', {
			target: target('setting', 'base_url', 'base_url'),
			details: { setting: 'base_url', old: '', new: 'https://files.example.com' }
		});
		expect(fr(set)).toBe(
			'alex a modifié l’adresse d’Orrby\u00a0: vide → https://files.example.com'
		);
		expect(en(set)).toBe('alex changed Orrby’s address: empty → https://files.example.com');
		const cleared = event('setting.update', {
			actor: null,
			target: target('setting', 'base_url', 'base_url'),
			details: {
				setting: 'base_url',
				old: 'https://files.example.com',
				new: '',
				reason: 'command'
			}
		});
		expect(fr(cleared)).toBe(
			'Adresse d’Orrby\u00a0: https://files.example.com → vide (effacée par la commande)'
		);
		expect(en(cleared)).toBe(
			'Orrby’s address: https://files.example.com → empty (cleared by the command)'
		);
	});

	it('reads the settings by their names and the fixes of the review of #290', () => {
		const rh = target('group', 'RH');
		const linkRight = { setting: 'link_permission', old: 'default', new: 'forbidden' };
		expect(fr(event('group.update', { target: rh, details: linkRight }))).toBe(
			'alex a modifié le droit de créer des liens du groupe RH (par défaut → interdit)'
		);
		expect(en(event('group.update', { target: rh, details: linkRight }))).toBe(
			'alex changed the right to create links of the group RH (default → forbidden)'
		);
		expect(
			fr(
				event('setting.update', {
					details: { setting: 'audit_retention_days', old: '90', new: '180' }
				})
			)
		).not.toContain('audit_retention_days');
		expect(fr(event('setting.update', { details: { setting: 'some_new_key' } }))).toBe(
			'alex a modifié le réglage some_new_key'
		);
		// A personal space: the extension, never the name.
		expect(
			fr(
				event('upload.refused', {
					details: { reason: 'file_type', kind: '.exe', bytes: 10 }
				})
			)
		).toMatch(
			/^Envoi refusé pour alex \(type de fichier non permis\)\u00a0: un fichier \.exe \(10\s/u
		);
		// A drop link's visitor: no actor, the link.
		expect(
			fr(
				event('upload.refused', {
					actor: null,
					target: target('link', 'Dépôts', '9'),
					details: { reason: 'quota', kind: '.zip', name: 'a.zip' }
				})
			)
		).toBe('Envoi refusé pour un visiteur du lien Dépôts (quota atteint) : a.zip');
		expect(
			fr(
				event('auth.two_factor_on', {
					target: target('user', 'alex', '1'),
					details: { reason: 'recovery_codes' }
				})
			)
		).toBe('alex a créé de nouveaux codes de secours');
		expect(
			fr(event('storage.update', { details: { kind: 'vault_reset', reason: 'failed' } }))
		).toBe('La réinitialisation du coffre des secrets par alex a échoué');
		expect(
			fr(
				event('mount.update', {
					target: target('mount', 'Archives'),
					details: { old_name: 'NAS', new_name: 'Archives' }
				})
			)
		).toBe('alex a renommé l’espace monté NAS en Archives');
	});

	it('tells who gave which level to whom, on what, with the words of the permissions dialog', () => {
		const e = event('node.access', {
			target: target('node', 'Paie'),
			details: { group: 'RH', new_level: 'read' }
		});
		expect(fr(e)).toBe('alex a donné Lecture à RH sur le dossier Paie');
		expect(en(e)).toBe('alex gave RH Read on the folder Paie');
	});

	it('tells a level changed, taken back, and an access to a person', () => {
		const changed = event('space.access', {
			target: target('space', 'Compta'),
			details: { member: 'sam', old_level: 'read', new_level: 'full' }
		});
		expect(fr(changed)).toBe(
			'alex a changé un accès sur l’espace Compta : sam, Lecture → Contrôle total'
		);
		const removed = event('space.access', {
			target: target('space', 'Compta'),
			details: { member: 'sam', old_level: 'read' }
		});
		expect(fr(removed)).toBe('alex a retiré un accès sur l’espace Compta : sam');
		expect(en(removed)).toBe('alex removed the access of sam to the space Compta');
		const none = event('node.access', {
			target: target('node', 'Paie'),
			details: { group: 'RH', old_level: 'write', new_level: 'none' }
		});
		expect(fr(none)).toBe('alex a retiré un accès sur le dossier Paie : RH');
	});

	it('tells inheritance cut and restored', () => {
		const off = event('node.access', {
			target: target('node', 'Contrats'),
			details: { kind: 'inherit', enabled: false }
		});
		const on = event('node.access', {
			target: target('node', 'Contrats'),
			details: { kind: 'inherit', enabled: true }
		});
		expect(fr(off)).toBe('alex a coupé l’héritage des droits du dossier Contrats');
		expect(fr(on)).toBe('alex a rétabli l’héritage des droits du dossier Contrats');
	});

	it('says Someone when nobody was signed in, and never keeps a name for an unknown one', () => {
		const unknown = event('auth.login_failed', {
			actor: null,
			details: { reason: 'unknown_name' }
		});
		expect(fr(unknown)).toBe('Connexion refusée : nom inconnu');
		expect(en(unknown)).toBe('Sign-in refused: unknown name');
		const visitor = event('link.create', { actor: null, target: target('link', 'Plan.pdf') });
		expect(fr(visitor)).toBe('Quelqu’un a créé un lien de partage pour Plan.pdf');
		expect(en(visitor)).toBe('Someone created a share link for Plan.pdf');
	});

	it('tells every reason of a refused sign-in', () => {
		const reasons = {
			wrong_password: 'Connexion refusée : alex (mauvais mot de passe)',
			disabled: 'Connexion refusée : alex (compte désactivé)',
			wrong_code: 'Connexion refusée : alex (mauvais code)'
		};
		for (const [reason, sentence] of Object.entries(reasons)) {
			expect(fr(event('auth.login_failed', { details: { reason } }))).toBe(sentence);
		}
		expect(fr(event('auth.login_failed', { details: { reason: 'something_new' } }))).toBe(
			'Connexion refusée : alex'
		);
		expect(fr(event('auth.login_failed', { actor: null }))).toBe('Connexion refusée');
	});

	it('tells the second step of a sign-in', () => {
		expect(fr(event('auth.login'))).toBe('Connexion réussie : alex');
		expect(fr(event('auth.login', { details: { kind: 'two_factor' } }))).toBe(
			'Connexion réussie : alex (validation en deux étapes)'
		);
		expect(en(event('auth.login', { details: { kind: 'two_factor' } }))).toBe(
			'alex signed in (two-step verification)'
		);
	});

	it('tells one’s own password apart from another person’s', () => {
		const own = event('auth.password_change', { target: target('user', 'alex', '1') });
		const other = event('auth.password_change', { target: target('user', 'sam', '3') });
		expect(fr(own)).toBe('alex a changé son mot de passe');
		expect(fr(other)).toBe('alex a changé le mot de passe du compte sam');
		expect(en(other)).toBe('alex changed the password of sam');
		const two = event('auth.two_factor_off', { target: target('user', 'sam', '3') });
		expect(fr(two)).toBe('alex a retiré la validation en deux étapes du compte sam');
	});

	it('tells the accounts', () => {
		const sam = target('user', 'sam', '3');
		expect(fr(event('user.create', { target: sam, details: { level: 'admin' } }))).toBe(
			'alex a créé le compte administrateur sam'
		);
		expect(fr(event('user.create', { target: sam, details: { level: 'user' } }))).toBe(
			'alex a créé le compte sam'
		);
		expect(fr(event('user.disable', { target: sam }))).toBe('alex a désactivé le compte sam');
		expect(fr(event('user.password_reset', { target: sam }))).toBe(
			'alex a réinitialisé le mot de passe du compte sam'
		);
		expect(
			fr(
				event('user.update', {
					target: sam,
					details: { setting: 'display_name', old: 'Sam', new: 'Sam M.' }
				})
			)
		).toBe('alex a modifié le nom affiché du compte sam (Sam → Sam M.)');
		// A secret keeps its name only: no old and no new.
		expect(fr(event('user.update', { target: sam, details: { setting: 'password' } }))).toBe(
			'alex a modifié le réglage password du compte sam'
		);
	});

	it('tells a quota set, lifted or removed, for a person, a group or a space', () => {
		const GB = 1024 ** 3;
		const set = event('space.quota', {
			target: target('space', 'RH'),
			details: { old_bytes: null, new_bytes: 50 * GB, percent: 90, mode: 'block' }
		});
		expect(fr(set)).toMatch(
			/^alex a fixé le quota de l’espace RH à 50\s+Go \(alerte à 90 %, bloque les envois quand c’est plein\)$/u
		);
		expect(en(set)).toMatch(
			/^alex set the quota of the space RH to 50\s+GB \(alert at 90%, blocks uploads when full\)$/u
		);
		const unlimited = event('group.quota', {
			target: target('group', 'Direction'),
			details: { unlimited: true, new_bytes: null }
		});
		expect(fr(unlimited)).toBe('alex a retiré toute limite au groupe Direction');
		const removed = event('user.quota', {
			target: target('user', 'sam', '3'),
			details: { old_bytes: 10 * GB, new_bytes: null }
		});
		expect(fr(removed)).toBe('alex a retiré le quota propre du compte sam');
	});

	it('tells the groups and the spaces', () => {
		const rh = target('group', 'RH', '1');
		expect(fr(event('group.member_add', { target: rh, details: { member: 'sam' } }))).toBe(
			'alex a ajouté sam au groupe RH'
		);
		expect(fr(event('group.member_remove', { target: rh, details: { member: 'sam' } }))).toBe(
			'alex a retiré sam du groupe RH'
		);
		expect(
			fr(event('group.rename', { target: rh, details: { old_name: 'RH', new_name: 'Paie' } }))
		).toBe('alex a renommé le groupe RH en Paie');
		const space = target('space', 'Archives', '503');
		expect(fr(event('space.restore', { target: space }))).toBe(
			'alex a restauré l’espace Archives'
		);
		expect(fr(event('space.purge', { target: space }))).toBe(
			'alex a effacé pour de bon l’espace Archives'
		);
		expect(en(event('space.delete', { target: space }))).toBe(
			'alex deleted the space Archives'
		);
	});

	it('names the owner of a token that is not the actor', () => {
		const token = target('token', 'Sauvegarde', '3');
		expect(fr(event('token.create', { target: token, details: { scope: 'read' } }))).toBe(
			'alex a créé le jeton Sauvegarde (read)'
		);
		expect(fr(event('token.revoke', { target: token }))).toBe(
			'alex a révoqué le jeton Sauvegarde'
		);
		expect(fr(event('token.revoke', { target: token, details: { member: 'sam' } }))).toBe(
			'alex a révoqué le jeton Sauvegarde du compte sam'
		);
		expect(en(event('token.create', { target: token, details: { member: 'sam' } }))).toBe(
			'alex created the token Sauvegarde for sam'
		);
	});

	it('tells the settings, the file type rules and the installation', () => {
		expect(
			fr(
				event('setting.update', {
					details: { setting: 'audit_retention_days', old: '90', new: '180' }
				})
			)
		).toBe('alex a modifié la durée de conservation du journal (90 → 180)');
		expect(fr(event('setting.update', { details: { setting: 'smtp_pass' } }))).toBe(
			'alex a modifié le réglage smtp_pass'
		);
		expect(
			fr(
				event('setting.file_type_add', {
					details: { pattern: 'exe', effect: 'deny', scope: 'server' }
				})
			)
		).toBe('alex a ajouté une règle de filtrage : refuser exe (tout le serveur)');
		expect(fr(event('setting.setup'))).toBe('alex a terminé l’installation');
	});

	it('keeps the reason of the last refusal on the line of an old storage forgotten (#125)', () => {
		expect(
			fr(
				event('storage.old_forgotten', {
					details: { kind: 's3', objects: 9, reason: 'current_incomplete' }
				})
			)
		).toBe(
			'alex a oublié l’ancien stockage, S3, sans l’effacer (un fichier manquait sur le stockage actuel)'
		);
		expect(
			fr(
				event('storage.old_forgotten', {
					details: { kind: 'local', objects: 9, reason: 'erase_failed' }
				})
			)
		).toBe(
			'alex a oublié l’ancien stockage, le disque local, sans l’effacer (l’effacement s’était arrêté)'
		);
		// Without a refusal, or with a reason this version does not know: the line as before, or the word itself.
		expect(fr(event('storage.old_forgotten', { details: { kind: 's3', objects: 9 } }))).toBe(
			'alex a oublié l’ancien stockage, S3, sans l’effacer'
		);
		expect(
			fr(
				event('storage.old_forgotten', {
					details: { kind: 's3', objects: 9, reason: 'new_one' }
				})
			)
		).toBe('alex a oublié l’ancien stockage, S3, sans l’effacer (new_one)');
	});

	it('tells the storage, the mounted spaces and the components', () => {
		expect(fr(event('storage.update', { details: { kind: 's3_keys' } }))).toBe(
			'alex a changé les clés du stockage S3'
		);
		expect(fr(event('storage.update', { details: { kind: 'vault_reset' } }))).toBe(
			'alex a réinitialisé le coffre des secrets'
		);
		expect(fr(event('storage.update'))).toBe('alex a modifié le stockage');
		expect(
			fr(
				event('mount.add', {
					target: target('mount', 'Scans'),
					details: { name: 'Scans', read_only: true }
				})
			)
		).toBe('alex a ajouté l’espace monté Scans (lecture seule)');
		expect(
			fr(
				event('addon.update', {
					target: target('addon', 'Notes', 'notes'),
					details: { setting: 'max_note_kib', old: '64', new: '128' }
				})
			)
		).toBe('alex a modifié la taille maximale d’une note du composant Notes (64 → 128)');
	});

	it('names the server time settings, with and without an actor', () => {
		const zone = (setting: string, over: Partial<Omit<AuditEvent, 'action'>> = {}) =>
			event('setting.update', {
				details: { setting, old: 'UTC', new: 'Europe/Paris' },
				...over
			});
		expect(fr(zone('server_time_zone'))).toBe(
			'alex a modifié l’heure du serveur (UTC → Europe/Paris)'
		);
		expect(en(zone('server_time_zone'))).toBe(
			'alex changed the server’s time (UTC → Europe/Paris)'
		);
		expect(
			fr(zone('server_time_zone_chosen', { details: { setting: 'server_time_zone_chosen' } }))
		).toBe('alex a modifié le choix de l’heure du serveur');
		expect(
			en(zone('server_time_zone_chosen', { details: { setting: 'server_time_zone_chosen' } }))
		).toBe('alex changed the choice of the server’s time');
		// Written by the server at its start, nobody behind: shown like any entry without an actor.
		expect(fr(zone('server_time_zone_machine', { actor: null }))).toBe(
			'Quelqu’un a modifié le fuseau de la machine (UTC → Europe/Paris)'
		);
		expect(en(zone('server_time_zone_machine', { actor: null }))).toBe(
			'Someone changed the machine’s time zone (UTC → Europe/Paris)'
		);
	});

	it('tells a refused upload with its reason and its size', () => {
		const quota = event('upload.refused', {
			details: { reason: 'quota', name: 'Archive.zip', bytes: 3 * 1024 ** 3 }
		});
		expect(fr(quota)).toMatch(
			/^Envoi refusé pour alex \(quota atteint\)\u00a0: Archive\.zip \(3\s+Go\)$/u
		);
		const type = event('upload.refused', {
			details: { reason: 'file_type', name: 'setup.exe' }
		});
		expect(en(type)).toBe('Upload of setup.exe refused for alex: file type not allowed');
	});

	it('falls back to a generic sentence for an action or a key it does not know', () => {
		expect(fr(event('robot.dance', { target: target('node', 'Paie') }))).toBe(
			'alex : robot.dance (Paie)'
		);
		expect(fr(event('robot.dance', { actor: null }))).toBe('Quelqu’un : robot.dance');
		// A known action with nothing of what it usually carries still reads.
		expect(fr(event('node.access', { target: target('node', 'Paie') }))).toBe(
			'alex a modifié les accès du dossier Paie'
		);
		expect(
			fr(
				event('space.access', {
					target: target('space', 'RH'),
					details: { surprise: 1 } as never
				})
			)
		).toBe('alex a modifié les accès de l’espace RH');
		expect(fr(event('upload.refused'))).toBe('alex : upload.refused');
		// A level of a newer server is shown as it is.
		expect(
			fr(
				event('node.access', {
					target: target('node', 'Paie'),
					details: { group: 'RH', new_level: 'audit' }
				})
			)
		).toBe('alex a donné audit à RH sur le dossier Paie');
		// A missing label shows the id rather than nothing.
		expect(fr(event('user.delete', { target: { kind: 'user', id: '9', label: '' } }))).toBe(
			'alex a supprimé le compte #9'
		);
	});

	it('has a sentence for every action of the contract (none falls to the generic one)', () => {
		const actions: AuditAction[] = [
			'auth.login',
			'auth.login_failed',
			'auth.logout',
			'auth.password_change',
			'auth.two_factor_on',
			'auth.two_factor_off',
			'user.create',
			'user.update',
			'user.password_reset',
			'user.disable',
			'user.enable',
			'user.delete',
			'user.delete_started',
			'user.quota',
			'group.create',
			'group.rename',
			'group.delete',
			'group.member_add',
			'group.member_remove',
			'group.quota',
			'space.create',
			'space.rename',
			'space.delete',
			'space.quota',
			'space.access',
			'space.restore',
			'space.purge',
			'node.access',
			'link.create',
			'link.update',
			'link.disable',
			'token.create',
			'token.revoke',
			'setting.update',
			'setting.file_type_add',
			'setting.file_type_remove',
			'setting.setup',
			'storage.update',
			'mount.add',
			'mount.update',
			'mount.remove',
			'addon.add',
			'addon.remove',
			'addon.update',
			'upload.refused'
		];
		const complete: Record<string, AuditEvent['details']> = {
			'setting.file_type_add': { pattern: 'exe' },
			'setting.file_type_remove': { pattern: 'exe' },
			'upload.refused': { name: 'a.bin' }
		};
		for (const action of actions) {
			const e = event(action, {
				target: target('user', 'sam', '3'),
				details: complete[action] ?? {}
			});
			for (const text of [fr(e), en(e)]) {
				expect(text, action).not.toContain(`: ${action}`);
				expect(text.length, action).toBeGreaterThan(5);
			}
		}
	});
});

describe('the helpers of the Journal page', () => {
	it('excludes the day after the last day typed', () => {
		expect(dayAfter('2026-11-30')).toBe('2026-12-01');
		expect(dayAfter('2026-12-31')).toBe('2027-01-01');
		expect(dayAfter('nope')).toBe('');
	});

	it('takes a retention from 30 to 3650 whole days, no more and no less', () => {
		expect(retentionValid('30')).toBe(true);
		expect(retentionValid('3650')).toBe(true);
		expect(retentionValid('29')).toBe(false);
		expect(retentionValid('3651')).toBe(false);
		expect(retentionValid('')).toBe(false);
		expect(retentionValid('90.5')).toBe(false);
		expect(retentionValid('1e3')).toBe(false);
	});

	it('shows the day and the time in the language asked', () => {
		const at = '2026-11-25T10:05:00Z';
		expect(eventWhen(at, 'en').day).toMatch(/2026/u);
		expect(eventWhen(at, 'fr').day).toMatch(/nov\./u);
		expect(eventWhen('not a date', 'fr')).toEqual({ day: 'not a date', time: '' });
	});
});

describe('the sentence of an archive of all the data', () => {
	it('says an archive that was not downloaded to the end', () => {
		expect(en(event('account.export'))).toBe('alex downloaded the archive of all their data');
		const cut = event('account.export', { details: { reason: 'cancelled' } });
		expect(en(cut)).toBe(
			'alex asked for the archive of all their data, which was not downloaded to the end'
		);
		expect(fr(cut)).toContain('pas été téléchargée jusqu’au bout');
	});
});
