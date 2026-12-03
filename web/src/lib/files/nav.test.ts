import { describe, expect, it, vi } from 'vitest';

vi.mock('$app/paths', () => ({
	resolve: (route: string, params: Record<string, string> = {}) =>
		route
			.replace('/(app)', '')
			.replace(/\[(\w+)\]/g, (_, name: string) => params[name])
			.replace(/^$/, '/')
}));

const { EXPLORER_ROUTES, openFileHref, placeHref, spaceHref } = await import('./nav.ts');

/* "/" is the home page; "My files" lives at /files since the home page came. */
describe('addresses of the explorer', () => {
	it('"My files" is /files, not the home page', () => {
		expect(spaceHref(null)).toBe('/files');
		expect(spaceHref({ id: 1, kind: 'personal' })).toBe('/files');
		expect(placeHref({ id: 1, kind: 'personal' }, null)).toBe('/files');
	});

	it('another space and a folder keep their own address', () => {
		expect(spaceHref({ id: 7, kind: 'mounted' })).toBe('/spaces/7');
		expect(placeHref({ id: 1, kind: 'personal' }, 'abc')).toBe('/files/abc');
	});

	it('a recent file opens in its folder, or in "My files" at the root', () => {
		expect(openFileHref({ id: 1, kind: 'personal' }, { id: 'f 1', parentId: null })).toBe(
			'/files?open=f%201'
		);
		expect(openFileHref({ id: 1, kind: 'personal' }, { id: 'f', parentId: 'd' })).toBe(
			'/files/d?open=f'
		);
	});

	it('the home page is not an explorer route (Backspace and arrows do nothing there)', () => {
		expect(EXPLORER_ROUTES).not.toContain('/(app)');
		expect(EXPLORER_ROUTES).toContain('/(app)/files');
	});
});
