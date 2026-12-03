import { flushSync, mount, unmount } from 'svelte';
import { afterEach, beforeEach, describe, expect, it } from 'vitest';
import type { Space } from '#lib/api/types.ts';
import { spaces } from '#lib/files/spaces.svelte.ts';
import Sidebar from './SidebarHost.test-host.svelte';

/*
 * The sidebar leads nowhere dead: no link to a page that does not exist,
 * and the storage gauge is a link to the Storage page that follows the bytes used.
 */
let mounted: object[] = [];

const personal = {
	id: 7,
	kind: 'personal',
	name: 'Alex',
	usedBytes: 0,
	quotaBytes: null
} as unknown as Space;

beforeEach(() => {
	spaces.list = [personal];
});

afterEach(() => {
	for (const component of mounted) void unmount(component);
	mounted = [];
	document.body.innerHTML = '';
	spaces.list = [];
});

/** The label, with the no-break spaces of the number format as plain spaces. */
const label = (el: Element) => el.getAttribute('aria-label')!.replace(/[\u00a0\u202f]/g, ' ');

function render(props: { collapsed?: boolean; drawer?: boolean } = {}) {
	mounted.push(mount(Sidebar, { target: document.body, props }));
	flushSync();
}

describe('Sidebar', () => {
	it.each([{}, { drawer: true }, { collapsed: true }])(
		'has no link to a page that does not exist (%o)',
		(props) => {
			render(props);
			const hrefs = [...document.querySelectorAll('a')].map((a) => a.getAttribute('href'));
			expect(hrefs.filter((href) => href?.startsWith('#'))).toEqual([]);
			expect(hrefs.length).toBeGreaterThanOrEqual(3);
		}
	);

	it('shows the storage as a link to the Storage page, and it follows the bytes used', () => {
		render();
		const gauge = document.querySelector('a[aria-label^="Storage:"]')!;
		expect(gauge.tagName).toBe('A');
		expect(gauge.getAttribute('href')).toBe('/(app)/storage');
		expect(label(gauge)).toBe('Storage: 0 B used');
		spaces.list = [{ ...personal, usedBytes: 3_000_050 }];
		flushSync();
		expect(label(gauge)).toBe('Storage: 2.9 MB used');
	});
});
