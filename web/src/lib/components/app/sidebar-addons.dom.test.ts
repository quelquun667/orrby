import { flushSync, mount, unmount } from 'svelte';
import { afterEach, beforeEach, describe, expect, it } from 'vitest';
import { useFrontends } from '#lib/addons/registry.ts';
import { session } from '#lib/auth/session.svelte.ts';
import Sidebar from './SidebarHost.test-host.svelte';

/*
 * The menu entries of the added components (GET /auth/me) appear in the
 * sidebar only for a running component the web app has screens for, and
 * disappear as soon as the session's list says it is gone.
 */
let mounted: object[] = [];
let restore: (() => void) | null = null;

const entry = { id: 'notes', labelKey: 'addon_notes_menu', path: '/a/notes', icon: 'notebook-pen' };

beforeEach(() => {
	restore = useFrontends([
		{
			id: 'notes',
			screen: async () => ({ default: (() => {}) as never }),
			menuLabels: { addon_notes_menu: () => 'Notes' }
		}
	]);
});

afterEach(() => {
	for (const component of mounted) void unmount(component);
	mounted = [];
	document.body.innerHTML = '';
	session.addons = [];
	restore?.();
});

function links(): string[] {
	return [...document.querySelectorAll('nav a')].map((a) => a.getAttribute('href') ?? '');
}

describe('the sidebar menu of components', () => {
	it('has no entry when nothing is added', () => {
		mounted.push(mount(Sidebar, { target: document.body }));
		flushSync();
		expect(links().some((href) => href.startsWith('/a/'))).toBe(false);
	});

	it('shows the entry of a running component, and drops it when it is removed', () => {
		session.addons = [{ id: 'notes', state: 'added', menu: [entry] }];
		mounted.push(mount(Sidebar, { target: document.body }));
		flushSync();
		const link = document.querySelector('nav a[href="/a/notes"]');
		expect(link?.textContent?.trim()).toBe('Notes');
		session.addons = [];
		flushSync();
		expect(document.querySelector('nav a[href="/a/notes"]')).toBeNull();
	});

	it('shows nothing for a component in error', () => {
		session.addons = [{ id: 'notes', state: 'error', menu: [entry] }];
		mounted.push(mount(Sidebar, { target: document.body }));
		flushSync();
		expect(document.querySelector('nav a[href="/a/notes"]')).toBeNull();
	});
});
