import { describe, expect, it } from 'vitest';
import type { AuditEvent } from '#lib/api/types.ts';
import { describeEvent } from './journal.ts';

/*
 * The lines of "who can use a component" name the component by its name
 * ("Rappels"), as the cards do, not by its identifier ("reminders").
 */
function access(id: string, details: Record<string, unknown>): AuditEvent {
	return {
		id: 1,
		at: '2026-12-07T10:00:00Z',
		actor: { id: 1, name: 'admin' },
		action: 'addon.access',
		target: { kind: 'addon', id, label: id },
		space: null,
		ip: '192.168.1.20',
		details
	} as AuditEvent;
}

const allowed = (group: string) => ({ kind: 'group', group, old: 'none', new: 'allowed' });
const left = (group: string) => ({ kind: 'group', group, old: 'allowed', new: 'none' });

describe('the journal lines of who can use a component', () => {
	it('say Rappels, not reminders, in French and in English, with the same turns', () => {
		expect(describeEvent(access('reminders', allowed('Compta')), 'fr')).toBe(
			'admin a ouvert le composant Rappels au groupe Compta'
		);
		expect(describeEvent(access('reminders', allowed('Compta')), 'en')).toBe(
			'admin opened the component Reminders to the group Compta'
		);
		expect(describeEvent(access('reminders', left('Compta')), 'fr')).toBe(
			'admin a fermé le composant Rappels au groupe Compta'
		);
		expect(describeEvent(access('reminders', { kind: 'everyone', new: true }), 'fr')).toBe(
			'admin a ouvert le composant Rappels à tout le monde'
		);
		expect(describeEvent(access('reminders', { kind: 'everyone', new: false }), 'fr')).toBe(
			'admin a réservé le composant Rappels à des groupes et des personnes choisis'
		);
		const sam = { kind: 'user', member: 'sam', old: 'none', new: 'allowed' };
		expect(describeEvent(access('notes', sam), 'fr')).toBe(
			'admin a ouvert le composant Notes à sam'
		);
		expect(describeEvent(access('notes', { kind: 'other' }), 'fr')).toBe(
			'admin a changé qui peut utiliser le composant Notes'
		);
	});

	it('keep the identifier for a component this build does not know', () => {
		expect(describeEvent(access('zzz', { kind: 'everyone', new: true }), 'fr')).toBe(
			'admin a ouvert le composant zzz à tout le monde'
		);
	});
});
