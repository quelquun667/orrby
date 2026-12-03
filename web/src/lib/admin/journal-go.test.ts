import { readFileSync } from 'node:fs';
import { describe, expect, it } from 'vitest';
import type { AuditAction, AuditEvent } from '#lib/api/types.ts';
import { AUDIT_AREAS, describeEvent } from './journal.ts';

/*
 * Every action the server declares (internal/audit/audit.go, Actions) has a
 * sentence of its own in French and in English, and its "Kind of action"
 * filter: an action added on the server without words fails here.
 */
const GO = readFileSync(new URL('../../../../internal/audit/audit.go', import.meta.url), 'utf8');

function goActions(): string[] {
	const values = new Map(
		[...GO.matchAll(/^\s*(\w+)\s+Action = "([^"]+)"/gm)].map((m) => [m[1], m[2]])
	);
	const list = /var Actions = \[\]Action\{([\s\S]*?)\n\}/.exec(GO)?.[1] ?? '';
	return [...list.matchAll(/\b([A-Z]\w+)\b/g)].map((m) => values.get(m[1]) ?? m[1]);
}

const event = (action: string): AuditEvent => ({
	id: 1,
	at: '2026-11-26T10:00:00Z',
	actor: { id: 1, name: 'alex' },
	action: action as AuditAction,
	target: { kind: 'user', id: '3', label: 'sam' },
	space: null,
	ip: '192.168.1.20',
	details: {
		name: 'sam',
		kind: 'user',
		reason: 'access_group',
		count: 2,
		created: 3,
		updated: 1,
		disabled: 0,
		groups_created: 0,
		groups_updated: 2,
		target: 'ldaps://dc1.orrby.test',
		old: 'min_length=8',
		new: 'min_length=12',
		pattern: 'exe',
		setting: 'accounts_rule'
	}
});

describe('the Journal and the actions of the server', () => {
	const actions = goActions();

	it('reads the actions of audit.go', () => {
		expect(actions.length).toBeGreaterThan(50);
		expect(actions).toContain('directory.sso_refused');
		for (const action of actions) expect(action).toMatch(/^[a-z]+\.[a-z_0-9]+$/);
	});

	it('has a sentence for each, in French and in English, and its filter', () => {
		for (const action of actions) {
			expect(AUDIT_AREAS, action).toContain(action.split('.')[0]);
			for (const locale of ['fr', 'en'] as const) {
				const text = describeEvent(event(action), locale);
				expect(text, `${locale} ${action}`).not.toContain(action);
				expect(text, `${locale} ${action}`).not.toMatch(/undefined|\{\w+\}/);
			}
		}
	});

	it('tells the directory actions in words', () => {
		// Adapted: the refusal names the person when the token did (owner's
		// decision, 2026-11-27); the fixture's details carry the name "sam".
		expect(describeEvent(event('directory.sso_refused'), 'fr')).toBe(
			'Connexion unique refusée pour sam : hors du groupe d’accès'
		);
		const unnamed = event('directory.sso_refused');
		unnamed.details = { reason: 'provider_unreachable' };
		expect(describeEvent(unnamed, 'fr')).toBe(
			'Connexion unique refusée : fournisseur injoignable'
		);
		// Adapted: the line names the identity when the details carry one (owner's
		// decision, 2026-11-27); the fixture's details carry the name "sam".
		expect(describeEvent(event('directory.sso_linked'), 'fr')).toBe(
			'alex a lié son compte à la connexion unique, sous l’identité sam'
		);
		const bare = event('directory.sso_linked');
		bare.details = {};
		expect(describeEvent(bare, 'fr')).toBe('alex a lié son compte à la connexion unique');
		const named = event('directory.sso_linked');
		named.details = { name: 'alex@dex.example' };
		expect(describeEvent(named, 'fr')).toBe(
			'alex a lié son compte à la connexion unique, sous l’identité alex@dex.example'
		);
		expect(describeEvent(named, 'en')).toBe(
			'alex linked their account to single sign-on as alex@dex.example'
		);
		const stale = event('directory.sso_refused');
		stale.details = { reason: 'link_stale_login', name: 'chloe' };
		expect(describeEvent(stale, 'en')).toBe(
			'Single sign-on refused for chloe: link refused, the provider did not ask to sign in again'
		);
		const erased = event('directory.conflict_linked');
		erased.details = { name: 'sam', count: 1 };
		expect(describeEvent(erased, 'en')).toBe(
			'alex linked sam to “sam” from the directory, and unlinked its single sign-on identities (1)'
		);
		const missing = event('directory.sso_refused');
		missing.details = { reason: 'groups_missing', name: 'chloe' };
		expect(describeEvent(missing, 'fr')).toBe(
			'Connexion unique refusée pour chloe : la revendication des groupes manque dans le jeton (demandez la portée groups au fournisseur, ou réglez-le pour l’envoyer)'
		);
		expect(describeEvent(missing, 'en')).toBe(
			'Single sign-on refused for chloe: the groups claim is missing from the token (ask the provider for the groups scope, or set it to send it)'
		);
		const toLink = event('directory.sso_refused');
		toLink.details = { reason: 'to_link', name: 'chloe' };
		expect(describeEvent(toLink, 'en')).toBe(
			'Single sign-on refused for chloe: name to link (taken or reserved)'
		);
		// Adapted: the fixture's details carry count 2, which now reads as two SSO
		// identities unlinked; a local account's link has no count.
		const localLink = event('directory.conflict_linked');
		localLink.details = { name: 'sam' };
		expect(describeEvent(localLink, 'en')).toBe('alex linked sam to “sam” from the directory');
		expect(describeEvent(event('directory.sync_run'), 'fr')).toBe(
			'alex a lancé la synchronisation de l’annuaire : comptes créés 3, mis à jour 1, désactivés 0 ; groupes créés 0, mis à jour 2'
		);
		expect(
			describeEvent(
				{ ...event('directory.sync_run'), details: { held: 1, created: 0 } },
				'en'
			)
		).toBe('alex ran the directory sync: it was held, nothing was applied');
		expect(describeEvent(event('directory.sync_held'), 'en')).toBe(
			'The directory sync was held: it affected 2 accounts'
		);
	});

	it('names a folder locked by the Windows rights import, with its reason', () => {
		const line = (kind: string, reason?: string): AuditEvent => ({
			...event('directory.rights_imported'),
			target: { kind: 'node', id: 'n1', label: 'RH/Paie' },
			details: reason ? { kind, reason } : { kind }
		});
		expect(describeEvent(line('folder'), 'en')).toBe(
			'alex imported the Windows rights into RH/Paie'
		);
		expect(describeEvent(line('locked', 'deny_group'), 'fr')).toBe(
			'alex a verrouillé RH/Paie à l’import des droits Windows (« Refuser » sur un groupe)'
		);
		expect(describeEvent(line('locked', 'deny_via_group'), 'en')).toBe(
			'alex locked RH/Paie when importing the Windows rights (“Deny” on a person that a group or a parent folder would let through)'
		);
		expect(describeEvent(line('locked', 'deny_unknown'), 'en')).toContain(
			'an account or group Orrby does not know'
		);
		expect(describeEvent(line('locked', 'invalid_rule'), 'fr')).toContain('Règle illisible');
		expect(describeEvent(line('locked', 'something_new'), 'en')).toContain('(something_new)');
	});
});
