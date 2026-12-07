import { readFileSync } from 'node:fs';
import { describe, expect, it } from 'vitest';
import { createMockApi } from './mock.ts';
import type { Api } from './types.ts';

/*
 * Administration > Components (#118): the mock answers with the JSON keys
 * the server answers. internal/addonhost/testdata/admin-addons-shape.json
 * holds them; TestAdminAddonsMatchTheMock checks the real routes against the
 * same file.
 */

const shapes = JSON.parse(
	readFileSync(
		new URL('../../../../internal/addonhost/testdata/admin-addons-shape.json', import.meta.url),
		'utf8'
	)
) as Record<string, string[]>;

/** The JSON paths of a value, as the Go test lists them. */
function keyPaths(prefix: string, value: unknown, out: Set<string>): void {
	if (Array.isArray(value)) {
		for (const child of value) {
			if (child !== null && typeof child === 'object' && !Array.isArray(child)) {
				keyPaths(prefix + '[]', child, out);
			}
		}
		return;
	}
	if (value === null || typeof value !== 'object') return;
	for (const [key, child] of Object.entries(value)) {
		const path = prefix === '' ? key : `${prefix}.${key}`;
		out.add(path);
		keyPaths(path, child, out);
	}
}

/** Sorted by UTF-16 code units, as Go sorts its byte strings for ASCII keys. */
function sortedPaths(value: unknown): string[] {
	const out = new Set<string>();
	keyPaths('', JSON.parse(JSON.stringify(value)), out);
	return [...out].sort((a, b) => (a < b ? -1 : a > b ? 1 : 0));
}

function mock(): Api {
	let saved: string | null = null;
	return createMockApi({
		latencyMs: 0,
		preset: 'ready',
		storage: { getItem: () => saved, setItem: (_key, value) => (saved = value) }
	});
}

describe('Administration > Components: the mock against the server', () => {
	it('lists the same three routes', () => {
		expect(Object.keys(shapes).sort()).toEqual([
			'GET /admin/addons',
			'GET /admin/addons/{id}/impact',
			'POST /admin/addons/apply'
		]);
	});

	it('answers with the keys of the server', async () => {
		const api = mock();
		expect(sortedPaths(await api.adminAddons())).toEqual(shapes['GET /admin/addons']);
		expect(sortedPaths(await api.addonImpact('notes'))).toEqual(
			shapes['GET /admin/addons/{id}/impact']
		);
		expect(
			sortedPaths(
				await api.applyAddons({ changes: [{ id: 'videopreviews', action: 'add' }] })
			)
		).toEqual(shapes['POST /admin/addons/apply']);
	});

	it('answers who can use a component with the keys of types.ts (1.7.0)', async () => {
		const api = mock();
		const everyone = [
			'access',
			'access.everyone',
			'access.groups',
			'access.people',
			'access.users',
			'id'
		];
		expect(sortedPaths(await api.addonAccess('notes'))).toEqual(everyone);
		const saved = await api.saveAddonAccess('notes', {
			everyone: false,
			users: [1],
			groups: [2]
		});
		expect(saved.access.everyone).toBe(false);
		expect(sortedPaths(saved)).toEqual([
			'access',
			'access.everyone',
			'access.groups',
			'access.groups[].id',
			'access.groups[].name',
			'access.groups[].source',
			'access.people',
			'access.users',
			'access.users[].disabled',
			'access.users[].id',
			'access.users[].name',
			'id'
		]);
		expect(
			sortedPaths(
				await api.previewAddonAccess('notes', { everyone: true, users: [], groups: [] })
			)
		).toEqual(['includesYou', 'people']);
		expect(sortedPaths(await api.userAddons(1))).toEqual([
			'addons',
			'addons[].allowed',
			'addons[].id'
		]);
		await expect(api.addonAccess('ldap')).rejects.toMatchObject({ code: 'addon_for_server' });
	});

	it('names who can use each component after an apply, as GET /admin/addons does (1.7.0)', async () => {
		const api = mock();
		const saved = await api.saveAddonAccess('notes', {
			everyone: false,
			users: [1],
			groups: [2]
		});
		expect(saved.access.users[0].name).not.toMatch(/^#/);
		expect(saved.access.groups[0].name).not.toMatch(/^#/);
		expect(saved.access.people).toBeGreaterThan(0);
		const applied = await api.applyAddons({
			changes: [{ id: 'videopreviews', action: 'add' }]
		});
		const listed = await api.adminAddons();
		const notes = (out: typeof listed) => out.addons.find((a) => a.id === 'notes')?.access;
		expect(notes(applied)).toEqual(saved.access);
		expect(notes(listed)).toEqual(saved.access);
	});
});
