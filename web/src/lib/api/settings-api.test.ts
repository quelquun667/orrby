import { describe, expect, it } from 'vitest';
import { ApiError } from './client.ts';
import { createMockApi, MOCK_SETUP_CODE } from './mock.ts';
import { MOCK_ZONES } from './mock-serverzone.ts';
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

describe("Orrby's address in the mock (#95)", () => {
	it('saves a tidied address, shows it in the settings and in /auth/me, and clears it', async () => {
		const { api } = await demo();
		expect(await api.setBaseUrl({ baseUrl: ' https://files.example.com/ ' })).toEqual({
			baseUrl: 'https://files.example.com',
			baseUrlSaved: 'https://files.example.com',
			baseUrlFromEnv: false
		});
		expect((await api.adminSettings()).baseUrl).toBe('https://files.example.com');
		expect((await api.me()).baseUrl).toBe('https://files.example.com');
		expect((await api.setBaseUrl({ baseUrl: '' })).baseUrl).toBe('');
		expect((await api.me()).baseUrl).toBe('');
	});

	it('refuses a path with 422 validation, and PATCH keeps baseUrl out', async () => {
		const { api } = await demo();
		const error = await api
			.setBaseUrl({ baseUrl: 'https://x.example/a' })
			.catch((e: unknown) => e);
		expect(error).toBeInstanceOf(ApiError);
		expect((error as ApiError).status).toBe(422);
		expect((error as ApiError).fields).toEqual({ baseUrl: 'invalid' });
		const patch = await api
			.updateAdminSettings({
				baseUrl: 'https://x.example'
			} as unknown as UpdateAdminSettingsRequest)
			.catch((e: unknown) => e);
		expect((patch as ApiError).status).toBe(422);
	});

	it('answers 409 base_url_from_env while ORRBY_BASE_URL is set, and keeps what is saved', async () => {
		const store = new Map<string, string>();
		const api = createMockApi({
			latencyMs: 0,
			demoAddress: 'env',
			storage: {
				getItem: (k) => store.get(k) ?? null,
				setItem: (k, v) => void store.set(k, v)
			},
			preset: 'ready'
		});
		const settings = await api.adminSettings();
		expect(settings.baseUrlFromEnv).toBe(true);
		expect(settings.baseUrl).toBe('https://files.example.com');
		expect(settings.baseUrlSaved).not.toBe('');
		const error = await api
			.setBaseUrl({ baseUrl: 'https://other.example' })
			.catch((e: unknown) => e);
		expect((error as ApiError).status).toBe(409);
		expect((error as ApiError).code).toBe('base_url_from_env');
	});
});

describe('the admin settings and the home page disk (mock)', () => {
	it('starts off, and PATCH answers the full settings', async () => {
		const { api } = await demo();
		const everyone = {
			linkCreation: 'everyone',
			updateCheck: true,
			personalExport: true,
			baseUrl: '',
			baseUrlSaved: '',
			baseUrlFromEnv: false,
			// 1.15 (#168): the server's zone, the machine's, the names accepted, and
			// "nobody has chosen yet"; the mock's default demo runs at UTC.
			timeZone: 'UTC',
			timeZoneChosen: false,
			timeZoneMachine: { name: 'UTC', label: 'UTC', source: 'none', candidates: [] },
			timeZones: MOCK_ZONES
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
