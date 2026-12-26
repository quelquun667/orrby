import { describe, expect, it } from 'vitest';
import { createMockApi } from '#lib/api/mock.ts';
import type { AdminAddon } from '#lib/api/types.ts';
import en from '../../../messages/en.json';

/*
 * The demo `&addons=all` (1.13.0): the catalogue of the 13 components, for
 * the screenshots, with the `requiredBy` the server would give. Without it,
 * the demo lists what it always did (the counts the catalogue's tests read).
 */
function memoryStorage(): Pick<Storage, 'getItem' | 'setItem'> {
	let saved: string | null = null;
	return { getItem: () => saved, setItem: (_key, value) => (saved = value) };
}

async function listOf(demoAddons?: 'all'): Promise<AdminAddon[]> {
	const mock = createMockApi({
		latencyMs: 0,
		preset: 'ready',
		demoAddons,
		storage: memoryStorage()
	});
	return (await mock.adminAddons()).addons;
}

const NAMES = Object.keys(en)
	.map((key) => /^addon_([a-z]+)_name$/.exec(key)?.[1])
	.filter((id): id is string => id !== undefined)
	.sort();

describe('the demo of every component', () => {
	it('lists the 13 components, each with its name, and adds four more', async () => {
		const addons = await listOf('all');
		expect(NAMES).toHaveLength(13);
		expect(addons.map((a) => a.id).sort()).toEqual(NAMES);
		const added = addons
			.filter((a) => a.state === 'added')
			.map((a) => a.id)
			.sort();
		expect(added).toEqual(['caldav', 'calendar', 'entra', 'history', 'notes', 'sso']);
	});

	it('gives the requiredBy of the server: the calendar alone serves CalDAV, Entra ID needs the SSO', async () => {
		const byId = new Map((await listOf('all')).map((a) => [a.id, a.requiredBy ?? []]));
		expect(byId.get('calendar')).toEqual(['caldav']);
		expect(byId.get('sso')).toEqual(['entra']);
		expect(byId.get('reminders')).toEqual([]);
		expect(byId.get('notes')).toEqual([]);
	});

	it('changes nothing in the default demo', async () => {
		const addons = await listOf();
		expect(addons.map((a) => a.id)).toEqual([
			'caldav',
			'notes',
			'history',
			'videopreviews',
			'devices',
			'ntfsimport'
		]);
		expect(addons.filter((a) => a.state === 'added').map((a) => a.id)).toEqual([
			'notes',
			'history'
		]);
	});

	it('answers a call to Entra ID with a rejected promise, not a throw, when it has no demo data (&addons=all alone)', async () => {
		const mock = createMockApi({
			latencyMs: 0,
			preset: 'ready',
			demoAddons: 'all',
			storage: memoryStorage()
		});
		// The page calls it without a try: a throw out of the call would break the page.
		let promise: Promise<unknown> | undefined;
		expect(() => (promise = mock.directory.entraStatus())).not.toThrow();
		await expect(promise).rejects.toMatchObject({ status: 404, code: 'addon_not_found' });
		await expect(mock.directory.entraSync()).rejects.toMatchObject({ status: 404 });
	});
});
