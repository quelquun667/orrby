import { flushSync, mount, unmount } from 'svelte';
import { afterEach, describe, expect, it } from 'vitest';
import type { Space } from '#lib/api/types.ts';
import { spaces } from '#lib/files/spaces.svelte.ts';
import Sidebar from './SidebarHost.test-host.svelte';

/*
 * A space with no figure (`usedBytes: null`) gives the storage gauge no number
 * and no bar. The personal space always has its figure on the real server;
 * this is the shape the type allows.
 */
let mounted: object[] = [];

const personal = {
	id: 7,
	kind: 'personal',
	name: 'Alex',
	usedBytes: null,
	quotaBytes: 1000
} as unknown as Space;

afterEach(() => {
	for (const component of mounted) void unmount(component);
	mounted = [];
	document.body.innerHTML = '';
	spaces.list = [];
});

describe('storage gauge without a figure', () => {
	it('shows no size and no bar, and still leads to the Storage page', () => {
		spaces.list = [personal];
		mounted.push(mount(Sidebar, { target: document.body, props: {} }));
		flushSync();
		const gauge = document.querySelector('a[href="/(app)/storage"]')!;
		expect(gauge).not.toBeNull();
		expect(gauge.textContent).not.toMatch(/\d/);
		expect(gauge.querySelector('[role="progressbar"]')).toBeNull();
	});
});
