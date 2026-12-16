import { describe, expect, it } from 'vitest';
import { createMockApi } from './mock.ts';
import { mockEntra, type EntraDemo } from './mock-entra.ts';
import type { User } from './types.ts';

/*
 * The report of an Entra ID sync is what the component sends: the LDAP
 * report plus `heldFor`, always an array (internal/addons/entra/sync.go,
 * `Report`, and its `toReport`, which never sends null).
 */
const REPORT_KEYS = [
	'conflicts',
	'created',
	'disabled',
	'groupsCreated',
	'groupsUpdated',
	'held',
	'heldFor',
	'missing',
	'reenabled',
	'updated',
	'wouldDisable'
];

function statusOf(demo: EntraDemo) {
	return mockEntra({
		demo,
		delay: async () => {},
		now: () => Date.UTC(2026, 11, 15, 10, 0, 0),
		admin: () => ({ id: 'admin' }) as unknown as User,
		secretSet: { get: () => true, set: () => {} }
	}).entraStatus();
}

describe('the report of an Entra ID sync', () => {
	it('carries heldFor in the status and in every run of its history', async () => {
		for (const demo of ['ready', 'first', 'throttled'] as const) {
			const status = await statusOf(demo);
			const reports = [status.report, ...status.history.map((run) => run.report)].filter(
				(report) => report !== null
			);
			for (const report of reports) {
				expect(Array.isArray(report.heldFor)).toBe(true);
				expect(Object.keys(report).sort()).toEqual(REPORT_KEYS);
			}
		}
	});

	it('says the first sync of a tenant is held for "first"', async () => {
		const status = await statusOf('first');
		expect(status.report?.held).toBe(true);
		expect(status.report?.heldFor).toEqual(['first']);
		expect(status.history[0]?.report?.heldFor).toEqual(['first']);
	});

	it('the demo of the first sync has its secret saved, and names the administrators group', async () => {
		for (const demoEntra of ['first', 'ready'] as const) {
			let saved: string | null = null;
			const api = createMockApi({
				latencyMs: 0,
				preset: 'ready',
				demoEntra,
				storage: { getItem: () => saved, setItem: (_key, value) => (saved = value) }
			});
			await api.setupStatus(); // the first call after a preset signs the administrator in
			const status = await api.directory.entraStatus();
			expect(status.secretSet, demoEntra).toBe(true);
		}
		expect((await statusOf('ready')).adminGroup?.name).toBe('Administrateurs Orrby');
		expect((await statusOf('empty')).adminGroup).toBeNull();
	});
});
