import { describe, expect, it } from 'vitest';
import { ApiError } from './client.ts';
import { createMockApi, MOCK_SETUP_CODE } from './mock.ts';
import type { UpdateAdminSettingsRequest } from './types.ts';

const PASSWORD = 'Tr0ub4dor&3xyz';

/** Quotas cannot be set through the API yet (v0.6): the test writes one in the stored state. */
function setQuota(store: Map<string, string>, username: string, quotaBytes: number) {
	const state = JSON.parse(store.get('orrby.mock.v1')!);
	state.users.find((u: { username: string }) => u.username === username).quotaBytes = quotaBytes;
	store.set('orrby.mock.v1', JSON.stringify(state));
}

async function demo() {
	const store = new Map<string, string>();
	const api = createMockApi({
		latencyMs: 0,
		storage: { getItem: (k) => store.get(k) ?? null, setItem: (k, v) => void store.set(k, v) },
		now: () => Date.parse('2026-11-16T10:00:00Z')
	});
	await api.setup(MOCK_SETUP_CODE, {
		admin: { username: 'alex', password: PASSWORD },
		audience: 'team',
		storage: { mode: 'managed', backend: 'local', mounts: [] }
	});
	return { api, store };
}

describe('the admin settings and the home page disk (mock)', () => {
	it('starts off, and PATCH answers the full settings', async () => {
		const { api } = await demo();
		const everyone = {
			linkCreation: 'everyone',
			updateCheck: true,
			personalExport: true
		} as const;
		expect(await api.adminSettings()).toEqual({ homeDiskForQuotaUsers: false, ...everyone });
		expect(await api.updateAdminSettings({})).toEqual({
			homeDiskForQuotaUsers: false,
			...everyone
		});
		expect(await api.updateAdminSettings({ homeDiskForQuotaUsers: true })).toEqual({
			homeDiskForQuotaUsers: true,
			...everyone
		});
		expect(await api.adminSettings()).toEqual({ homeDiskForQuotaUsers: true, ...everyone });
	});

	it('refuses an unknown field or a wrong type with 422 validation', async () => {
		const { api } = await demo();
		const bad = [
			{ nope: true },
			{ homeDiskForQuotaUsers: 'yes' }
		] as unknown as UpdateAdminSettingsRequest[];
		for (const body of bad) {
			const error = await api.updateAdminSettings(body).catch((e: unknown) => e);
			expect(error).toBeInstanceOf(ApiError);
			expect((error as ApiError).status).toBe(422);
			expect((error as ApiError).code).toBe('validation');
		}
	});

	it('hides the disk from a non-admin account with a quota, unless the setting is on', async () => {
		const { api, store } = await demo();
		await api.createUser({ username: 'sam', password: PASSWORD, isAdmin: false });
		setQuota(store, 'sam', 10 * 1024 ** 3);
		await api.createUser({ username: 'kim', password: PASSWORD, isAdmin: false });
		expect((await api.home()).disk).not.toBeNull(); // the admin

		await api.login({ username: 'kim', password: PASSWORD, remember: false });
		expect((await api.home()).disk).not.toBeNull(); // no quota
		await api.logout();

		await api.login({ username: 'sam', password: PASSWORD, remember: false });
		expect((await api.home()).disk).toBeNull();
		const refused = await api.adminSettings().catch((e: unknown) => e);
		expect((refused as ApiError).status).toBe(403);
		await api.logout();

		await api.login({ username: 'alex', password: PASSWORD, remember: false });
		await api.updateAdminSettings({ homeDiskForQuotaUsers: true });
		await api.logout();
		await api.login({ username: 'sam', password: PASSWORD, remember: false });
		expect((await api.home()).disk).not.toBeNull();
	});
});
