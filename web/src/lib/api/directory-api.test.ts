import { readFileSync } from 'node:fs';
import { describe, expect, it, vi } from 'vitest';
import { goneFromDirectory, rescueAdminId, visibleUsers } from '#lib/admin/directory-users.ts';
import { linkConfirmed, refusalOf, renameProblem } from '#lib/directory/conflicts.ts';
import {
	bodyOf,
	changed,
	draftOf,
	fieldsOf,
	secretMoved,
	secretOf,
	validate
} from '#lib/directory/settings.ts';
import { ApiError, createHttpApi, onPasswordChangeRequired } from './client.ts';
import { mockDirectory, type MockDirectoryContext } from './mock-directory.ts';
import type { DirectoryConflict, User } from './types.ts';

/*
 * The client of the directory (#306) against the routes of the core, read
 * from internal/api/directory.go and server.go, so a renamed route fails here.
 * The routes of the ldap component are read from internal/addons/ldap on the
 * branch of #304 (types.ts, LdapSettings); those of sso are compared in
 * #lib/directory/sso-contract.test.ts.
 */
const GO = readFileSync(new URL('../../../../internal/api/directory.go', import.meta.url), 'utf8');
const ALL_GO = ['server.go', 'directory.go']
	.map((f) => readFileSync(new URL(`../../../../internal/api/${f}`, import.meta.url), 'utf8'))
	.join('\n');

function recorder() {
	const calls: { method: string; path: string }[] = [];
	const fetchFn = ((url: string, init: RequestInit) => {
		calls.push({ method: String(init.method), path: url.replace('/api/v1', '') });
		return Promise.resolve(
			new Response('{}', { status: 200, headers: { 'Content-Type': 'application/json' } })
		);
	}) as unknown as typeof fetch;
	return { calls, api: createHttpApi(fetchFn) };
}

describe('api.directory and the routes of the core', () => {
	it('calls the four conflict routes the server serves', async () => {
		const { calls, api } = recorder();
		await api.directory.listConflicts();
		await api.directory.decideConflict(4, { kind: 'link' });
		await api.directory.decideConflict(4, { kind: 'rename', name: 'alex2' });
		await api.directory.decideConflict(4, { kind: 'ignore' });
		const served = new Set(
			[...GO.matchAll(/r\.(Get|Post)\("(\/directory\/[^"]+)"/g)].map(
				(m) => `${m[1].toUpperCase()} /admin${m[2]}`
			)
		);
		for (const call of calls) {
			expect(served, `${call.method} ${call.path}`).toContain(
				`${call.method} ${call.path.replace(/\/\d+\//, '/{id}/')}`
			);
		}
		expect(calls).toHaveLength(4);
	});

	it("serves the sign-in page's SSO route, public", () => {
		expect(ALL_GO).toContain('r.Get("/auth/sso", s.ssoInfo)');
	});

	it('reads and applies the held sync by the core routes', async () => {
		const { calls, api } = recorder();
		await api.directory.heldSync();
		await api.directory.applyHeld('2026-11-26T08:00:00Z');
		const served = new Set(
			[...GO.matchAll(/r\.(Get|Post)\("(\/directory\/sync\/[^"]+)"/g)].map(
				(m) => `${m[1].toUpperCase()} /admin${m[2]}`
			)
		);
		expect(calls.map((c) => `${c.method} ${c.path}`)).toEqual([
			'GET /admin/directory/sync/held',
			'POST /admin/directory/sync/held/apply'
		]);
		for (const call of calls) expect(served).toContain(`${call.method} ${call.path}`);
	});

	it('sends the date of the held sync, and the password by its own route', async () => {
		const bodies: unknown[] = [];
		const fetchFn = ((url: string, init: RequestInit) => {
			bodies.push([init.method, url.replace('/api/v1', ''), init.body]);
			return Promise.resolve(
				new Response('{"held":null,"report":{}}', {
					status: 200,
					headers: { 'Content-Type': 'application/json' }
				})
			);
		}) as unknown as typeof fetch;
		const api = createHttpApi(fetchFn);
		await api.directory.applyHeld('T');
		await api.directory.setLdapPassword('s3cret');
		await api.directory.testLdap({ servers: [] }, 'typed');
		await api.directory.testLdap({ servers: [] });
		expect(bodies).toEqual([
			['POST', '/admin/directory/sync/held/apply', '{"heldAt":"T"}'],
			['PUT', '/addons/ldap/password', '{"password":"s3cret"}'],
			['POST', '/addons/ldap/test', '{"settings":{"servers":[]},"password":"typed"}'],
			['POST', '/addons/ldap/test', '{"settings":{"servers":[]}}']
		]);
	});
});

const user = (id: number, fields: Partial<User> = {}): User =>
	({
		id,
		username: `u${id}`,
		isAdmin: false,
		source: 'local',
		disabled: false,
		...fields
	}) as User;

function context(users: User[], demo = true): MockDirectoryContext {
	let passwordSet = true;
	return {
		delay: async () => {},
		now: () => Date.parse('2026-11-26T10:00:00Z'),
		demo,
		admin: () => users[0],
		ldapPasswordSet: { get: () => passwordSet, set: (set) => (passwordSet = set) },
		users: () => users,
		updateUser: (id, patch) =>
			Object.assign(
				users.find((u) => u.id === id)!,
				patch
			)
	};
}

describe('a temporary password', () => {
	it('tells the session on 403 password_change_required, once per answer', async () => {
		const seen = vi.fn();
		onPasswordChangeRequired(seen);
		const fetchFn = (() =>
			Promise.resolve(
				new Response(
					'{"error":{"code":"password_change_required","message":"change it"}}',
					{
						status: 403,
						headers: { 'Content-Type': 'application/json' }
					}
				)
			)) as unknown as typeof fetch;
		await expect(createHttpApi(fetchFn).listUsers()).rejects.toMatchObject({
			status: 403,
			code: 'password_change_required'
		});
		expect(seen).toHaveBeenCalledOnce();
		onPasswordChangeRequired(() => {});
	});
});

describe('the mock of the directory follows the core rules', () => {
	const users = () => [
		user(1, { username: 'admin', isAdmin: true }),
		user(2, { username: 'sami' })
	];

	it('refuses to link the last local administrator (409 rescue_admin)', async () => {
		const api = mockDirectory(context(users()));
		const rescue = (await api.listConflicts()).conflicts.find((c) => c.local?.isAdmin)!;
		await expect(
			api.decideConflict(rescue.id, { kind: 'link', confirmName: 'admin' })
		).rejects.toMatchObject({ status: 409, code: 'rescue_admin' });
	});

	it('links an ordinary account and erases the conflict', async () => {
		const list = users();
		const api = mockDirectory(context(list));
		const sami = (await api.listConflicts()).conflicts.find((c) => c.wantedName === 'sami')!;
		await api.decideConflict(sami.id, { kind: 'link' });
		expect(list[1].source).toBe('ldap');
		expect((await api.listConflicts()).conflicts.some((c) => c.id === sami.id)).toBe(false);
	});

	it('refuses a rename to a name that is taken (422 name)', async () => {
		const api = mockDirectory(context(users()));
		const sami = (await api.listConflicts()).conflicts.find((c) => c.wantedName === 'sami')!;
		await expect(
			api.decideConflict(sami.id, { kind: 'rename', name: 'Admin' })
		).rejects.toMatchObject({
			status: 422,
			fields: { name: 'taken' }
		});
	});

	it('has nothing to link and no provider outside the demo', async () => {
		const api = mockDirectory(context(users(), false));
		expect((await api.listConflicts()).conflicts).toEqual([]);
		expect(await api.ssoInfo()).toEqual({ enabled: false, label: '' });
	});

	it('applies the held sync once, refuses an older date (409), then has none (404)', async () => {
		const api = mockDirectory(context(users()));
		const held = (await api.heldSync())!;
		expect(held.report.wouldDisable).toBe(37);
		await expect(api.applyHeld('1999-01-01T00:00:00Z')).rejects.toMatchObject({
			status: 409,
			code: 'conflict_stale'
		});
		expect((await api.applyHeld(held.heldAt)).held).toBe(false);
		expect(await api.heldSync()).toBeNull();
		await expect(api.applyHeld(held.heldAt)).rejects.toMatchObject({ status: 404 });
	});
});

describe('the pure rules of the screens', () => {
	const conflict = (isAdmin: boolean): DirectoryConflict => ({
		id: 1,
		kind: 'user',
		source: 'ldap',
		wantedName: 'alex',
		local: { id: 9, name: 'Alex', isAdmin },
		foundAt: '',
		ignored: false
	});

	it('wants the exact name typed to link an administrator, nothing for others', () => {
		expect(linkConfirmed(conflict(true), 'alex')).toBe(false);
		expect(linkConfirmed(conflict(true), 'Alex')).toBe(true);
		expect(linkConfirmed(conflict(false), '')).toBe(true);
	});

	it('refuses an empty or a taken name, whatever its case', () => {
		expect(renameProblem(conflict(false), ' ', [])).toBe('required');
		expect(renameProblem(conflict(false), 'ALEX', [])).toBe('taken');
		expect(renameProblem(conflict(false), 'bob', ['Bob'])).toBe('taken');
		expect(renameProblem(conflict(false), 'bob', [])).toBeNull();
	});

	it('tells the refusals of the server', () => {
		expect(refusalOf(new ApiError(409, 'rescue_admin', ''))).toBe('rescue');
		expect(refusalOf(new ApiError(409, 'conflict_stale', ''))).toBe('stale');
		expect(refusalOf(new ApiError(401, 'unauthenticated', ''))).toBe('session');
	});

	it('flags the rescue administrator only when it is the single local one', () => {
		const one = [user(1, { isAdmin: true }), user(2, { isAdmin: true, source: 'ldap' })];
		expect(rescueAdminId(one)).toBe(1);
		expect(rescueAdminId([...one, user(3, { isAdmin: true })])).toBeNull();
	});

	it('lists only the accounts gone from the directory', () => {
		const people = [user(1), user(2, { source: 'ldap', directoryMissingSince: 'x' })];
		expect(goneFromDirectory(people[1])).toBe(true);
		expect(visibleUsers(people, 'gone')).toEqual([people[1]]);
	});

	it("keeps ldap's password out of its settings and asks it again when the address moves", () => {
		const saved = { servers: ['ldaps://dc1'], bindPasswordSet: true, intervalMinutes: 60 };
		const draft = draftOf('ldap', saved);
		expect(bodyOf('ldap', draft)).not.toHaveProperty('bindPassword');
		expect(secretMoved('ldap', draft, saved)).toBe(false);
		draft.servers = 'ldaps://dc2';
		expect(secretMoved('ldap', draft, saved)).toBe(true);
		expect(validate('ldap', draft, saved).bindPassword).toBe('addon_ldap_err_secret_required');
		draft.bindPassword = 'x';
		expect(bodyOf('ldap', draft)).not.toHaveProperty('bindPassword');
		expect(secretOf('ldap', draft)).toBe('x');
		expect(changed('ldap', draftOf('ldap', saved), saved)).toBe(false);
	});

	it("never sends sso's secret with its settings: it has its own route", () => {
		const saved = { issuer: 'https://login.test', clientSecretSet: true };
		const draft = draftOf('sso', saved);
		expect(bodyOf('sso', draft)).not.toHaveProperty('clientSecret');
		draft.clientSecret = 'y';
		expect(bodyOf('sso', draft)).not.toHaveProperty('clientSecret');
		expect(secretOf('sso', draft)).toBe('y');
	});

	it('shows disabledAttr only for another LDAP server than Active Directory', () => {
		const field = fieldsOf('ldap').find((f) => f.key === 'disabledAttr')!;
		expect(field.when?.({ kind: 'ad' })).toBe(false);
		expect(field.when?.({ kind: 'ldap' })).toBe(true);
	});
});
