import { existsSync, readFileSync } from 'node:fs';
import { describe, expect, it } from 'vitest';
import { createMockApi } from '#lib/api/mock.ts';
import { ADDON_CATALOG } from '#lib/api/mock-v02.ts';
import type { AddonState } from '#lib/api/types.ts';
import * as m from '#lib/paraglide/messages.js';
import { FIELDS_READ, IMPACT_FIELDS_READ, STATES_HANDLED } from './model.ts';

/*
 * The page against the contract: the server and this page agree on the
 * fields of `GET /admin/addons`, of its impact and of the apply answer
 * through one file, `internal/addonhost/testdata/admin-addons-shape.json`
 * (the Go test checks the real answers against it; this one checks what the
 * page reads and what the in-memory API answers). The file arrives with the
 * server change (#118): until it is in the tree this test has nothing to
 * compare to and says so; `ADDONS_SHAPE_FILE` points at a copy.
 */
const SHAPE =
	process.env.ADDONS_SHAPE_FILE ??
	new URL('../../../../internal/addonhost/testdata/admin-addons-shape.json', import.meta.url)
		.pathname;
const present = existsSync(SHAPE);
const shape = present ? (JSON.parse(readFileSync(SHAPE, 'utf8')) as Record<string, string[]>) : {};

function memoryStorage(): Pick<Storage, 'getItem' | 'setItem'> {
	let saved: string | null = null;
	return { getItem: () => saved, setItem: (_key, value) => (saved = value) };
}

/** Every field path of a JSON value, in the shape file's notation ("addons[].idleCost.tasks"). */
function paths(value: unknown, prefix = ''): string[] {
	if (Array.isArray(value)) return value.flatMap((item) => paths(item, `${prefix}[]`));
	if (value !== null && typeof value === 'object') {
		return Object.entries(value).flatMap(([key, child]) => {
			const at = prefix ? `${prefix}.${key}` : key;
			return [at, ...paths(child, at)];
		});
	}
	return [];
}

/** Array elements can differ (a null `lastError`): the union over all of them. */
function union(value: unknown): string[] {
	return [...new Set(paths(value))].sort();
}

describe.skipIf(!present)('the shared shape file', () => {
	it('lists exactly the fields the page reads from the list', () => {
		expect([...FIELDS_READ].sort()).toEqual(shape['GET /admin/addons']);
	});

	it('lists exactly the fields the removal dialog reads from the impact', () => {
		expect([...IMPACT_FIELDS_READ].sort()).toEqual(shape['GET /admin/addons/{id}/impact']);
	});

	it('gives the apply answer the same fields as the list', () => {
		expect(shape['POST /admin/addons/apply']).toEqual(shape['GET /admin/addons']);
	});

	it('is what the in-memory API answers, field for field', async () => {
		const mock = createMockApi({
			latencyMs: 0,
			preset: 'ready',
			storage: memoryStorage()
		});
		expect(union(await mock.adminAddons())).toEqual(shape['GET /admin/addons']);
		for (const { id } of ADDON_CATALOG) {
			expect(union(await mock.addonImpact(id))).toEqual(
				shape['GET /admin/addons/{id}/impact']
			);
		}
		const applied = await mock.applyAddons({
			changes: [{ id: 'videopreviews', action: 'add' }]
		});
		expect(union(applied)).toEqual(shape['POST /admin/addons/apply']);
	});
});

describe('what does not need the file', () => {
	it('handles every state of the contract, and null', () => {
		const contract: AddonState[] = ['added', 'error', 'waiting_tools', 'removed'];
		expect([...STATES_HANDLED].filter((s) => s !== null).sort()).toEqual([...contract].sort());
		expect(STATES_HANDLED).toContain(null);
	});

	it('has a text for every message key the server names, in both languages', () => {
		const known = m as unknown as Record<string, unknown>;
		const keys = [
			'addons_impact_links',
			'addons_impact_secrets',
			'addons_impact_warning_required',
			'addons_impact_warning_tasks',
			'addons_impact_warning_uncounted',
			...ADDON_CATALOG.flatMap(({ id }) => [`addon_${id}_name`, `addon_${id}_description`])
		];
		for (const key of keys) expect(typeof known[key], key).toBe('function');
	});
});
