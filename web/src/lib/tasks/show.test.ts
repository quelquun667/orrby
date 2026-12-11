import { describe, expect, it, vi } from 'vitest';

vi.mock('$app/paths', () => ({
	resolve: (route: string, params: Record<string, string> = {}) =>
		route
			.replace('/(app)', '')
			.replace(/\[(\w+)\]/g, (_, name: string) => params[name])
			.replace(/^$/, '/')
}));

const { resultHref, taskResultHref } = await import('./show.ts');

const spaces = [
	{ id: 1, kind: 'personal' as const },
	{ id: 7, kind: 'mounted' as const }
];

describe('where "Show" leads', () => {
	it('the root of "My files" is /files, not /spaces/1', () => {
		expect(resultHref({ id: 'n1', name: 'a.webp', parentId: null, spaceId: 1 }, spaces)).toBe(
			'/files?select=n1'
		);
	});

	it('the root of another space is its own address', () => {
		expect(resultHref({ id: 'n1', name: 'a.webp', parentId: null, spaceId: 7 }, spaces)).toBe(
			'/spaces/7?select=n1'
		);
	});

	it('a copy to the root of a space leads there, its first item selected (C7)', () => {
		const copy = { kind: 'files.copy', output: null };
		expect(
			taskResultHref(
				{ ...copy, result: { spaceId: 7, items: [{ id: 'c1', name: 'A' }] } },
				spaces
			)
		).toBe('/spaces/7?select=c1');
		expect(taskResultHref({ ...copy, result: { spaceId: 1, items: [] } }, spaces)).toBe(
			'/files'
		);
		expect(taskResultHref({ ...copy, result: {} }, spaces)).toBeNull();
	});

	it('a folder is /files/<id>, and the id of the result is encoded', () => {
		expect(resultHref({ id: 'a b', name: 'a.webp', parentId: 'd1', spaceId: 1 }, spaces)).toBe(
			'/files/d1?select=a%20b'
		);
	});
});
