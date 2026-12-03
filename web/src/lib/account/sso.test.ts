import { readFileSync } from 'node:fs';
import { describe, expect, it } from 'vitest';
import { ApiError } from '#lib/api/client.ts';
import { createHttpDirectory } from '#lib/api/directory/index.ts';
import { mockDirectory } from '#lib/api/mock-directory.ts';
import * as m from '#lib/paraglide/messages.js';
import { ssoBackMessage, ssoErrorMessage } from './sso.ts';

const GO = readFileSync(new URL('../../../../internal/api/sso_link.go', import.meta.url), 'utf8');
const CORE = readFileSync(
	new URL('../../../../internal/directory/sso_link.go', import.meta.url),
	'utf8'
);

describe('the return of a link, /account?sso=<code>', () => {
	it('has a message for each code the server sends back', () => {
		// The codes of DecideLink, then those of the callback.
		const codes = [...CORE.matchAll(/LinkRefused\w+ = "(\w+)"/g)].map((x) => x[1]);
		// Adapted: the list also holds stale_login (a link asks the provider for
		// a fresh sign-in, owner's decision, 2026-11-27).
		expect(codes.sort()).toEqual(
			['disabled', 'issuer', 'password', 'refused', 'session', 'stale_login', 'taken'].sort()
		);
		for (const code of [...codes, 'unavailable', 'busy'])
			expect(ssoBackMessage(code), code).not.toBe(m.account_sso_back_failed());
		expect(ssoBackMessage('linked')).toBe(m.account_sso_back_linked());
		expect(ssoBackMessage('failed')).toBe(m.account_sso_back_failed());
		expect(ssoBackMessage('<script>')).toBe(m.account_sso_back_failed());
	});

	it('tells the dialog errors apart', () => {
		expect(ssoErrorMessage('wrong_password')).toBe(m.account_sso_err_password());
		expect(ssoErrorMessage('invalid_code')).toBe(m.account_sso_err_code());
		expect(ssoErrorMessage('rate_limited')).toBe(m.account_sso_err_rate());
		expect(ssoErrorMessage('directory_unavailable')).toBe(m.account_sso_back_unavailable());
		expect(ssoErrorMessage('unauthenticated')).toBe(m.account_sso_err_session());
		expect(ssoErrorMessage('')).toBe(m.err_generic());
	});
});

describe('the account routes of single sign-on', () => {
	it('calls the routes of the server, the code only when given', async () => {
		const calls: { method: string; path: string; body?: unknown }[] = [];
		const api = createHttpDirectory(async <T>(method: string, path: string, body?: unknown) => {
			calls.push({ method, path, body });
			return (path.endsWith('/link') ? { url: 'https://idp.example/authorize' } : {}) as T;
		});
		await api.accountSso();
		expect(await api.linkSso('pw')).toEqual({ url: 'https://idp.example/authorize' });
		await api.linkSso('pw', '123456');
		await api.unlinkSso('pw');
		await api.unlinkSso('pw', '123456');
		expect(calls).toEqual([
			{ method: 'GET', path: '/account/sso', body: undefined },
			{ method: 'POST', path: '/account/sso/link', body: { password: 'pw' } },
			{ method: 'POST', path: '/account/sso/link', body: { password: 'pw', code: '123456' } },
			{ method: 'POST', path: '/account/sso/unlink', body: { password: 'pw' } },
			{
				method: 'POST',
				path: '/account/sso/unlink',
				body: { password: 'pw', code: '123456' }
			}
		]);
		for (const route of [
			'r.Get("/account/sso", s.accountSSO)',
			'r.Post("/account/sso/link", s.startSSOLink)',
			'r.Post("/account/sso/unlink", s.unlinkSSO)'
		])
			expect(GO).toContain(route);
	});

	it('links and unlinks in the demo, and is off elsewhere', async () => {
		const context = (demo: boolean) =>
			({
				delay: async () => {},
				now: () => Date.parse('2026-11-27T08:00:00Z'),
				demo,
				ldapPasswordSet: { get: () => false, set: () => {} },
				admin: () => ({ id: 1, username: 'admin' }),
				users: () => [],
				updateUser: () => {}
			}) as never;
		const demo = mockDirectory(context(true));
		expect((await demo.accountSso()).canLink).toBe(true);
		await expect(demo.linkSso('')).rejects.toMatchObject({ code: 'wrong_password' });
		expect(await demo.linkSso('pw')).toEqual({ url: '/account?sso=linked' });
		const linked = await demo.accountSso();
		expect([linked.linked, linked.canLink, linked.canUnlink]).toEqual([true, false, true]);
		await demo.unlinkSso('pw');
		await expect(demo.unlinkSso('pw')).rejects.toBeInstanceOf(ApiError);
		const off = mockDirectory(context(false));
		expect((await off.accountSso()).enabled).toBe(false);
		await expect(off.linkSso('pw')).rejects.toMatchObject({ code: 'sso_off' });
	});
});
