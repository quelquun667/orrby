import { describe, expect, it } from 'vitest';
import { draftOf, readSettings, validate } from '#lib/directory/settings.ts';
import { entraGate } from './model.ts';

/*
 * The SSO goes without an access group nor domains only when Entra ID is
 * added or being added once the page is saved (owner's decision, 2026-12-15).
 */
describe('entraGate', () => {
	const entra = (state: 'added' | 'error' | 'removed' | 'available') => [
		{ id: 'sso' as const, state: 'added' as const },
		{ id: 'entra' as const, state }
	];
	it.each([
		['added', {}, true],
		['error', {}, true],
		['removed', {}, false],
		['available', {}, false],
		['available', { entra: { action: 'add' } }, true],
		['added', { entra: { action: 'remove', data: 'keep' } }, false]
	] as const)('entra %s, choices %j: %s', (state, pending, want) => {
		expect(entraGate(entra(state), pending)).toBe(want);
	});
	it('no Entra ID in the build', () => {
		expect(entraGate([{ id: 'sso', state: 'added' }], {})).toBe(false);
	});
});

describe('validate the SSO with Entra ID', () => {
	it('takes neither group nor domains with the gate, refuses them without', () => {
		const draft = draftOf('sso', readSettings('sso', { clientSecretSet: true }));
		draft.issuer = 'https://idp.test';
		draft.clientId = 'orrby';
		const saved = { clientSecretSet: true, issuer: 'https://idp.test' };
		expect(validate('sso', draft, saved)).toEqual({ accessGroup: 'addon_sso_settings_open' });
		expect(validate('sso', draft, saved, true)).toEqual({});
		draft.issuer = 'http://idp.test';
		expect(validate('sso', draft, saved, true)).toHaveProperty('issuer');
	});
});
