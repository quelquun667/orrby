import { describe, expect, it } from 'vitest';
import { createHttpApi } from '#lib/api/client.ts';
import { bodyOf, draftOf, ENTRA_SETTING_KEYS } from './entra.ts';
import { TENANT } from './entra-testkit.ts';

/*
 * The Entra ID form against the server: the keys the form sends equal the
 * keys of the server's settings. GRAPH writes them to
 * internal/addons/entra/testdata/settings-keys.json (TestSettingsKeysFile);
 * that file does not exist yet where this was written, so the list below is
 * copied from the contract ("Réglages"). When both branches are together,
 * read the file in this test instead.
 */
const SERVER_KEYS = [
	'adminGroup',
	'clientId',
	'cloud',
	'groups',
	'includeGuests',
	'intervalMinutes',
	'secretExpiresOn',
	'tenantId'
];

describe('the Entra ID form and the server', () => {
	it('lists the keys it sends, the secret not among them', () => {
		expect([...ENTRA_SETTING_KEYS].sort()).toEqual(SERVER_KEYS);
		expect(Object.keys(bodyOf(draftOf({}))).sort()).toEqual(SERVER_KEYS);
		expect(Object.keys(bodyOf(draftOf({})))).not.toContain('secret');
	});

	it('sends the client secret to its own route and a typed secret to the test by name', async () => {
		const bodies: [string, string][] = [];
		const api = createHttpApi(((url: string, init: RequestInit) => {
			bodies.push([`${init.method} ${url}`, String(init.body ?? '')]);
			return Promise.resolve(
				new Response('{}', { status: 200, headers: { 'Content-Type': 'application/json' } })
			);
		}) as unknown as typeof fetch);
		await api.directory.testEntra({ tenantId: TENANT }, 'typed');
		await api.directory.testEntra({ tenantId: TENANT });
		await api.directory.setEntraSecret('s3cret');
		await api.directory.clearEntraSecret();
		await api.directory.searchEntraGroups('a&$top=999#');
		await api.directory.entraSync();
		expect(
			bodies.map(([call, body]) => `${call.replace(/^(\w+) .*?\/api\/v1/, '$1 ')} ${body}`)
		).toEqual([
			`POST /addons/entra/test {"settings":{"tenantId":"${TENANT}"},"secret":"typed"}`,
			`POST /addons/entra/test {"settings":{"tenantId":"${TENANT}"}}`,
			'PUT /addons/entra/secret {"secret":"s3cret"}',
			'DELETE /addons/entra/secret ',
			'GET /addons/entra/groups?q=a%26%24top%3D999%23 ',
			'POST /addons/entra/sync {}'
		]);
	});
});
