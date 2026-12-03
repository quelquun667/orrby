import { readFileSync } from 'node:fs';
import { describe, expect, it } from 'vitest';
import { createHttpApi } from '#lib/api/client.ts';
import { mockDirectory } from '#lib/api/mock-directory.ts';
import { SSO_FIELDS, bodyOf, draftOf, readSettings, secretOf, validate } from './settings.ts';

/*
 * The SSO form against the server (#306): its fields are the json fields of
 * the Settings struct of internal/addons/sso/settings.go, its routes those of
 * internal/addons/sso/routes.go and of the core, and every message key the
 * component answers with has its words. A field or a key added on one side
 * only fails here.
 */
const read = (path: string) =>
	readFileSync(new URL(`../../../../${path}`, import.meta.url), 'utf8');
const SETTINGS_GO = read('internal/addons/sso/settings.go');
const SSO_GO = ['settings.go', 'routes.go', 'sso.go', 'provider.go']
	.map((f) => read(`internal/addons/sso/${f}`))
	.join('\n');
const SERVER_GO = read('internal/api/server.go');
const MESSAGES = { fr: read('web/messages/fr.json'), en: read('web/messages/en.json') };

function goJsonFields(source: string, struct: string): string[] {
	const body = new RegExp(`type ${struct} struct \\{([\\s\\S]*?)\\n\\}`).exec(source)?.[1] ?? '';
	return [...body.matchAll(/json:"([^",]+)/g)].map((m) => m[1]);
}

describe('the SSO settings form and the server', () => {
	it('sends a typed secret to Test only when there is one', async () => {
		const bodies: string[] = [];
		const api = createHttpApi(((_url: string, init: RequestInit) => {
			bodies.push(String(init.body));
			return Promise.resolve(
				new Response('{}', { status: 200, headers: { 'Content-Type': 'application/json' } })
			);
		}) as unknown as typeof fetch);
		await api.directory.testSso({ issuer: 'https://idp.test' }, 'typed');
		await api.directory.testSso({ issuer: 'https://idp.test' });
		expect(bodies).toEqual([
			'{"settings":{"issuer":"https://idp.test"},"secret":"typed"}',
			'{"settings":{"issuer":"https://idp.test"}}'
		]);
	});

	it('edits exactly the fields of the server, the secret apart', () => {
		const server = goJsonFields(SETTINGS_GO, 'Settings');
		expect(server.length).toBeGreaterThan(5);
		const form = SSO_FIELDS.filter((f) => f.kind !== 'secret').map((f) => f.key);
		expect([...form].sort()).toEqual([...server].sort());
		expect(Object.keys(readSettings('sso', {})).sort()).toEqual([...server].sort());
		const body = bodyOf('sso', draftOf('sso', readSettings('sso', {})));
		expect(Object.keys(body).sort()).toEqual([...server].sort());
	});

	it('never sends the client secret with the settings, only by its own route', async () => {
		const draft = draftOf('sso', readSettings('sso', { clientSecretSet: true }));
		draft.clientSecret = 'typed';
		expect(bodyOf('sso', draft)).not.toHaveProperty('clientSecret');
		expect(secretOf('sso', draft)).toBe('typed');
		const calls: string[] = [];
		const api = createHttpApi(((url: string, init: RequestInit) => {
			calls.push(`${init.method} ${url.replace('/api/v1', '')} ${init.body ?? ''}`);
			return Promise.resolve(
				new Response('{}', { status: 200, headers: { 'Content-Type': 'application/json' } })
			);
		}) as unknown as typeof fetch);
		await api.directory.ssoStatus();
		await api.directory.setSsoSecret('typed');
		await api.directory.clearSsoSecret();
		await api.directory.testSso({ issuer: 'https://idp.test' });
		await api.directory.ssoInfo();
		expect(calls).toEqual([
			'GET /addons/sso/status ',
			'PUT /addons/sso/secret {"secret":"typed"}',
			'DELETE /addons/sso/secret ',
			'POST /addons/sso/test {"settings":{"issuer":"https://idp.test"}}',
			'GET /auth/sso '
		]);
		for (const route of [
			'GET    /status',
			'PUT    /secret',
			'DELETE /secret',
			'POST   /test'
		]) {
			expect(SSO_GO, route).toContain(`//\t${route}`);
		}
		expect(SERVER_GO).toContain('r.Get("/auth/sso", s.ssoInfo)');
	});

	it('is closed by default, as the server: an access group or accepted domains', () => {
		const draft = draftOf('sso', readSettings('sso', { clientSecretSet: true }));
		draft.issuer = 'https://idp.test';
		draft.clientId = 'orrby';
		expect(
			validate('sso', draft, { clientSecretSet: true, issuer: 'https://idp.test' })
		).toEqual({
			accessGroup: 'addon_sso_settings_open'
		});
		draft.allowedDomains = 'orrby.test';
		expect(
			validate('sso', draft, { clientSecretSet: true, issuer: 'https://idp.test' })
		).toEqual({});
		draft.allowedDomains = '';
		draft.accessGroup = 'Orrby';
		expect(
			validate('sso', draft, { clientSecretSet: true, issuer: 'https://idp.test' })
		).toEqual({});
		expect(SETTINGS_GO).toContain('keyOpen = "addon_sso_settings_open"');
	});

	it('has French and English words for every message key of the component', () => {
		const keys = [
			...new Set([...SSO_GO.matchAll(/"(addon_sso_[a-z0-9_]+)"/g)].map((m) => m[1]))
		];
		expect(keys.length).toBeGreaterThan(20);
		for (const [lang, text] of Object.entries(MESSAGES)) {
			for (const key of keys) expect(text, `${lang}: ${key}`).toContain(`"${key}":`);
		}
	});

	it('declares the refusal and the warning about the groups claim on both sides', () => {
		const directoryGo = read('internal/addon/directory.go');
		const types = read('web/src/lib/api/types.ts');
		expect(directoryGo).toContain('SSORefusalGroupsMissing = "groups_missing"');
		expect(types).toContain("| 'groups_missing'");
		expect(SSO_GO).toContain('WarningGroupsScope = "addon_sso_test_warn_groups_scope"');
		expect(types).toContain("SsoTestWarning = 'addon_sso_test_warn_groups_scope'");
		expect(goJsonFields(SSO_GO, 'TestReport')).toContain('warnings');
		for (const [lang, text] of Object.entries(MESSAGES)) {
			expect(text, lang).toContain('"journal_sso_reason_groups_missing":');
		}
	});

	it('warns in the demo only for an access group without the groups scope', async () => {
		const user = { id: 1, username: 'admin', isAdmin: true } as never;
		const api = mockDirectory({
			delay: async () => {},
			now: () => 0,
			demo: true,
			ldapPasswordSet: { get: () => true, set: () => {} },
			admin: () => user,
			users: () => [],
			updateUser: () => {}
		});
		const warnings = async (settings: Record<string, unknown>) =>
			(await api.testSso({ issuer: 'https://idp.test', ...settings })).warnings;
		expect(await warnings({ accessGroup: 'g', scopes: ['openid'] })).toEqual([
			'addon_sso_test_warn_groups_scope'
		]);
		expect(await warnings({ accessGroup: 'g', scopes: ['openid', 'groups'] })).toEqual([]);
		expect(await warnings({ allowedDomains: ['example.org'], scopes: [] })).toEqual([]);
	});
});
