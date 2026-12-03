import { readFileSync } from 'node:fs';
import { describe, expect, it } from 'vitest';
import { createMockApi } from './mock.ts';

/*
 * The mock of the Storage page (#133) against the real answers of the
 * server (#135): testdata/storage-server.json holds answers of the three
 * routes, written by the Go test TestStorageAnswersMatchTheWebFixture
 * (internal/api/storage_report_test.go, ORRBY_UPDATE_FIXTURES=1), which
 * fails when the routes stop answering that shape. Here the mock must
 * answer the same fields, of the same kinds, at every depth.
 */

const fixture = JSON.parse(
	readFileSync(new URL('./testdata/storage-server.json', import.meta.url), 'utf8')
) as Record<'report' | 'folder' | 'duplicates', unknown>;

/** Fields types.ts marks optional: absent means false, or not a folder. */
const OPTIONAL = new Set(['favorite', 'linkedByMe', 'shared', 'childCount']);

/** Every field of a JSON value at any depth ("[]" for array items), with the kinds of its values. */
function shape(value: unknown, at = '', out = new Map<string, Set<string>>()) {
	const add = (kind: string) => out.set(at, (out.get(at) ?? new Set()).add(kind));
	if (Array.isArray(value)) {
		add('array');
		for (const item of value) shape(item, `${at}[]`, out);
	} else if (value !== null && typeof value === 'object') {
		add('object');
		for (const [key, item] of Object.entries(value)) shape(item, `${at}.${key}`, out);
	} else {
		add(value === null ? 'null' : typeof value);
	}
	return out;
}

/** The differences between the server's fields and the mock's. */
function differences(server: unknown, mock: unknown): string[] {
	const want = shape(server);
	const got = shape(mock);
	const optional = (at: string) => OPTIONAL.has(at.slice(at.lastIndexOf('.') + 1));
	// Below an array that is empty on one side, the other side cannot be checked.
	const unchecked = (at: string) =>
		[...want.keys(), ...got.keys()].some(
			(path) =>
				(want.get(path)?.has('array') || got.get(path)?.has('array')) &&
				at.startsWith(`${path}[]`) &&
				!(want.has(`${path}[]`) && got.has(`${path}[]`))
		);
	const out: string[] = [];
	for (const at of new Set([...want.keys(), ...got.keys()])) {
		if (unchecked(at)) continue;
		const w = want.get(at);
		const g = got.get(at);
		if (!w || !g) {
			if (!optional(at))
				out.push(`${at}: ${w ? 'missing in the mock' : 'not sent by the server'}`);
			continue;
		}
		// A nullable field may be null on one side only (parentId, nextCursor).
		const kinds = (s: Set<string>) => [...s].filter((k) => k !== 'null').toSorted();
		const [wk, gk] = [kinds(w), kinds(g)];
		if (wk.length > 0 && gk.length > 0 && wk.join() !== gk.join()) {
			out.push(`${at}: ${gk.join('|')} in the mock, ${wk.join('|')} from the server`);
		}
	}
	return out.toSorted();
}

describe('the Storage mock against the server', () => {
	const api = () => {
		let saved: string | null = null;
		return createMockApi({
			latencyMs: 0,
			preset: 'ready',
			demoCleanup: true,
			storage: { getItem: () => saved, setItem: (_key, value) => (saved = value) }
		});
	};

	it('answers the report with the server’s fields', async () => {
		expect(differences(fixture.report, await api().storageReport({ olderThan: '2y' }))).toEqual(
			[]
		);
	});

	it('answers a folder with the server’s fields', async () => {
		const mock = api();
		const archives = (await mock.storageReport()).folders.find(
			(f) => f.name === 'Archives 2021'
		)!;
		const scans = (await mock.storageFolder(archives.id)).children.find(
			(c) => c.name === 'Scans'
		)!;
		expect(differences(fixture.folder, await mock.storageFolder(scans.id))).toEqual([]);
	});

	it('answers the duplicates with the server’s fields', async () => {
		expect(differences(fixture.duplicates, await api().storageDuplicates())).toEqual([]);
	});

	it('catches a field the mock would drop, rename or change', () => {
		const report = fixture.report as { space: Record<string, unknown>; totalBytes: number };
		const changed = {
			...report,
			space: { ...report.space, kind: undefined, type: 'personal' },
			totalBytes: String(report.totalBytes)
		};
		expect(differences(fixture.report, JSON.parse(JSON.stringify(changed)))).toEqual([
			'.space.kind: missing in the mock',
			'.space.type: not sent by the server',
			'.totalBytes: string in the mock, number from the server'
		]);
	});
});
