import { describe, expect, it } from 'vitest';
import type { AuditEvent } from '#lib/api/types.ts';
import { describeEvent } from './journal.ts';

// An Entra ID account moved to its new identity when the SSO application
// changed (owner's decision, 2026-12-15): the server writes the names of
// both identities, never their sub nor the oid.
const relinked: AuditEvent = {
	id: 1,
	at: '2026-12-15T10:00:00Z',
	actor: null,
	action: 'directory.sso_relinked_auto',
	target: { kind: 'user', id: '7', label: 'amartin' },
	space: null,
	ip: '192.168.1.20',
	details: {
		old_name: 'alex.old',
		name: 'alex',
		issuer: 'https://login.microsoftonline.com/t/v2.0'
	}
};

describe('directory.sso_relinked_auto', () => {
	it('names the account, the new identity and the one it replaced', () => {
		expect(describeEvent(relinked, 'en')).toBe(
			'amartin was linked to their new Entra ID identity alex (replacing alex.old)'
		);
		expect(describeEvent(relinked, 'fr')).toBe(
			'amartin a été relié à sa nouvelle identité Entra ID alex (à la place de alex.old)'
		);
	});
});
