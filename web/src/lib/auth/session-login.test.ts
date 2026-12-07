import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { api, ApiError } from '#lib/api/index.ts';
import type { AddedAddon, User } from '#lib/api/types.ts';
import { session } from './session.svelte.ts';

/*
 * A page loaded signed out has no components, no export button and no update
 * notice (GET /auth/me answered 401). After a sign-in the menu must show the
 * components from its first display, without a reload: the sign-in reads
 * GET /auth/me again before it returns (1.6.0 left the menu empty).
 */
const alex = {
	id: 1,
	username: 'alex',
	role: 'user',
	linkPermission: { effective: false }
} as unknown as User;
const added = (...ids: string[]) => ids.map((id) => ({ id })) as unknown as AddedAddon[];
const ids = () => session.addons.map((a) => a.id);

beforeEach(() => {
	session.expire();
	session.setupDone = true;
});

afterEach(() => {
	vi.restoreAllMocks();
	session.expire();
});

describe('the session right after a sign-in', () => {
	it('has its components and its flags when the password sign-in returns', async () => {
		vi.spyOn(api, 'login').mockResolvedValue({ user: alex } as never);
		const me = vi.spyOn(api, 'me').mockResolvedValue({
			user: alex,
			addons: added('notes', 'reminders'),
			canExport: true
		} as never);
		await session.login({ username: 'alex', password: 'x', remember: false });
		expect(me).toHaveBeenCalledTimes(1);
		expect(ids()).toEqual(['notes', 'reminders']);
		expect(session.canExport).toBe(true);
		expect(session.user).toBe(alex);
	});

	it('has them after the code step of a two-step sign-in too (also the end of the SSO with a code)', async () => {
		vi.spyOn(api, 'loginCode').mockResolvedValue({ user: alex } as never);
		vi.spyOn(api, 'me').mockResolvedValue({ user: alex, addons: added('calendar') } as never);
		await session.loginCode({ token: 't', code: '123456' });
		expect(ids()).toEqual(['calendar']);
	});

	it('reads nothing while a code is still to be given', async () => {
		vi.spyOn(api, 'login').mockResolvedValue({ twoFactor: { token: 't' } } as never);
		const me = vi.spyOn(api, 'me');
		await session.login({ username: 'alex', password: 'x', remember: false });
		expect(me).not.toHaveBeenCalled();
		expect(session.user).toBeNull();
	});

	it('signs in even when the read of the menu fails: the lists stay empty', async () => {
		vi.spyOn(api, 'login').mockResolvedValue({ user: alex } as never);
		vi.spyOn(api, 'me').mockRejectedValue(new ApiError(500, 'unknown', 'oops'));
		await expect(
			session.login({ username: 'alex', password: 'x', remember: false })
		).resolves.toBe(alex);
		expect(session.user).toBe(alex);
		expect(ids()).toEqual([]);
	});
});
