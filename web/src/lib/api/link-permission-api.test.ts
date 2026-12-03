import { describe, expect, it } from 'vitest';
import { createMockApi, MOCK_DEMO_PASSWORD, MOCK_SETUP_CODE } from './mock.ts';
import { linkPermissionOf } from './mock-links.ts';

const PASSWORD = 'Tr0ub4dor&3xyz';

async function demo() {
	const store = new Map<string, string>();
	const api = createMockApi({
		latencyMs: 0,
		storage: { getItem: (k) => store.get(k) ?? null, setItem: (k, v) => void store.set(k, v) },
		now: () => Date.parse('2026-11-22T10:00:00Z')
	});
	await api.setup(MOCK_SETUP_CODE, {
		admin: { username: 'alex', password: PASSWORD },
		audience: 'personal',
		storage: { mode: 'managed', backend: 'local', mounts: [] }
	});
	return api;
}

describe('linkPermissionOf (the mock of sharing.CreateLinkPermission)', () => {
	it('an administrator always may, whatever the setting and the default', () => {
		expect(linkPermissionOf(true, 'forbidden', 'allowed_only')).toEqual({
			setting: 'forbidden',
			effective: true,
			source: 'admin'
		});
	});

	it('the own setting beats the default; no setting follows it', () => {
		expect(linkPermissionOf(false, 'allowed', 'allowed_only')).toMatchObject({
			effective: true,
			source: 'own'
		});
		expect(linkPermissionOf(false, 'forbidden', 'everyone')).toMatchObject({
			effective: false,
			source: 'own'
		});
		expect(linkPermissionOf(false, 'default', 'everyone')).toMatchObject({
			effective: true,
			source: 'default'
		});
		expect(linkPermissionOf(false, 'default', 'allowed_only')).toMatchObject({
			effective: false,
			source: 'default'
		});
	});
});

describe('the permission "Create links" (mock)', () => {
	it('the demo: Alex admin, Sami by default, Camille forbidden, everyone by default', async () => {
		const api = await demo();
		expect((await api.adminSettings()).linkCreation).toBe('everyone');
		const { users } = await api.listUsers();
		const by = (name: string) => users.find((u) => u.username === name)!.linkPermission;
		expect(by('alex')).toMatchObject({ effective: true, source: 'admin' });
		expect(by('sami')).toEqual({ setting: 'default', effective: true, source: 'default' });
		expect(by('camille')).toEqual({ setting: 'forbidden', effective: false, source: 'own' });
		expect((await api.me()).canCreateLinks).toBe(true);
	});

	it('the default and a person setting change the effective value and its reason', async () => {
		const api = await demo();
		const sami = (await api.listUsers()).users.find((u) => u.username === 'sami')!;
		await api.updateAdminSettings({ linkCreation: 'allowed_only' });
		const line = async () =>
			(await api.listUsers()).users.find((u) => u.id === sami.id)!.linkPermission;
		expect(await line()).toEqual({ setting: 'default', effective: false, source: 'default' });
		const patched = await api.updateUser(sami.id, { linkPermission: 'allowed' });
		expect(patched.user.linkPermission).toEqual({
			setting: 'allowed',
			effective: true,
			source: 'own'
		});
		expect(await line()).toMatchObject({ effective: true, source: 'own' });
	});

	it('refuses an unknown setting and an unknown default with 422 validation', async () => {
		const api = await demo();
		const sami = (await api.listUsers()).users.find((u) => u.username === 'sami')!;
		await expect(
			api.updateUser(sami.id, { linkPermission: 'maybe' as 'allowed' })
		).rejects.toMatchObject({ status: 422, fields: { linkPermission: 'invalid' } });
		await expect(
			api.updateAdminSettings({ linkCreation: 'nobody' as 'everyone' })
		).rejects.toMatchObject({ status: 422, fields: { linkCreation: 'invalid' } });
	});

	it('a person without it sees canCreateLinks false and POST /links answers 403 link_not_allowed', async () => {
		const api = await demo();
		await api.logout();
		await api.login({ username: 'camille', password: MOCK_DEMO_PASSWORD, remember: false });
		expect((await api.me()).canCreateLinks).toBe(false);
		await expect(api.createLink({ kind: 'share', nodeId: 'n1' })).rejects.toMatchObject({
			status: 403,
			code: 'link_not_allowed'
		});
	});
});
