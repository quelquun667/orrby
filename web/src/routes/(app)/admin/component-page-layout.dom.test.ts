import { createRawSnippet, flushSync, mount, unmount } from 'svelte';
import { SvelteMap } from 'svelte/reactivity';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { componentPageId, tabCurrent } from '#lib/admin/tabs.ts';
import { api } from '#lib/api/index.ts';
import type { User } from '#lib/api/types.ts';
import { session } from '#lib/auth/session.svelte.ts';
import * as m from '#lib/paraglide/messages.js';
import { overwriteGetLocale } from '#lib/paraglide/runtime.js';
import AdminLayout from './+layout.svelte';
import ComponentPage from './components/[id]/+page.svelte';
import appLayout from '../+layout.svelte?raw';

const nav = vi.hoisted(() => {
	// The page state, reactive like SvelteKit's: `at()` after mounting moves the layout to another page.
	const state = { path: '/admin/components', read: (): string => '' };
	return {
		state,
		page: {
			get url() {
				return new URL(`http://localhost${state.read()}`);
			},
			params: {} as Record<string, string>
		}
	};
});
vi.mock('$app/state', () => ({ page: nav.page }));
vi.mock('$app/paths', () => ({ resolve: (path: string) => path.replace('/(app)', '') }));

/*
 * The administration around the page of a component (1.13.0): the
 * Components tab stays current under /admin/components/<id>, the current
 * tab is scrolled into view, and on a phone the page of a component hides
 * the title and the tabs for its own bar back to the components.
 */
const mounted: object[] = [];
let scrolled: Element[] = [];

const here = new SvelteMap<string, string>([['path', '/admin/components']]);
nav.state.read = () => here.get('path') ?? '';

function at(path: string, params: Record<string, string> = {}) {
	here.set('path', path);
	nav.page.params = params;
}

function openLayout() {
	const children = createRawSnippet(() => ({ render: () => '<p>page</p>' }));
	mounted.push(mount(AdminLayout, { target: document.body, props: { children } }));
	flushSync();
}

const tab = (name: string) =>
	[...document.querySelectorAll<HTMLAnchorElement>('nav a')].find(
		(a) => a.textContent?.trim() === name
	)!;
const current = () =>
	[...document.querySelectorAll<HTMLAnchorElement>('nav a[aria-current="page"]')].map((a) =>
		a.textContent?.trim()
	);

beforeEach(() => {
	overwriteGetLocale(() => 'fr');
	session.user = { id: 1, username: 'alex', isAdmin: true } as User;
	vi.spyOn(api, 'me').mockResolvedValue({ user: session.user, addons: [] } as unknown as Awaited<
		ReturnType<typeof api.me>
	>);
	scrolled = [];
	Element.prototype.scrollIntoView = vi.fn(function (this: Element) {
		scrolled.push(this);
	});
});
afterEach(() => {
	while (mounted.length > 0) void unmount(mounted.pop()!);
	document.body.innerHTML = '';
	session.user = null;
	vi.restoreAllMocks();
});

describe('the current tab', () => {
	it('is Components on the catalogue and on the page of a component, and only that tab', () => {
		at('/admin/components/entra', { id: 'entra' });
		openLayout();
		expect(current()).toEqual([m.admin_tab_components()]);
		expect(tab(m.admin_tab_components()).getAttribute('href')).toBe('/admin/components');
	});

	it('is the tab of the page itself elsewhere, never one whose address only starts the same', () => {
		expect(tabCurrent('/admin/components', '/admin/components')).toBe(true);
		expect(tabCurrent('/admin/components/notes', '/admin/components')).toBe(true);
		expect(tabCurrent('/admin/componentsx', '/admin/components')).toBe(false);
		expect(tabCurrent('/admin/users', '/admin/components')).toBe(false);
		at('/admin/users');
		openLayout();
		expect(current()).toEqual([m.admin_tab_users()]);
	});

	it('is scrolled into view again at each change of page, not only once mounted', async () => {
		at('/admin/components', { id: '' });
		openLayout();
		expect(scrolled).toEqual([tab(m.admin_tab_components())]);
		at('/admin/users');
		flushSync();
		await Promise.resolve();
		flushSync();
		expect(current()).toEqual([m.admin_tab_users()]);
		expect(scrolled.at(-1)).toBe(tab(m.admin_tab_users()));
		expect(scrolled).toHaveLength(2);
	});

	it('is scrolled into view once mounted (the tabs scroll on a phone)', () => {
		at('/admin/components/notes', { id: 'notes' });
		openLayout();
		expect(scrolled).toEqual([tab(m.admin_tab_components())]);
	});
});

describe('the page of a component on a phone', () => {
	it('hides the title and the tabs under md, on that page only', () => {
		at('/admin/components/entra', { id: 'entra' });
		openLayout();
		const header = document.querySelector('header')!;
		const tabs = document.querySelector(`nav[aria-label="${m.admin_tabs_label()}"]`)!;
		expect(header.classList.contains('hidden')).toBe(true);
		expect(header.classList.contains('md:block')).toBe(true);
		expect(tabs.classList.contains('hidden')).toBe(true);
		expect(tabs.classList.contains('md:flex')).toBe(true);
		void unmount(mounted.pop()!);
		document.body.innerHTML = '';

		at('/admin/components');
		openLayout();
		expect(document.querySelector('header')!.classList.contains('hidden')).toBe(false);
		expect(
			document
				.querySelector(`nav[aria-label="${m.admin_tabs_label()}"]`)!
				.classList.contains('hidden')
		).toBe(false);
	});

	it('draws no app top bar (menu and title) above it on a phone: its own bar takes that place', () => {
		// The app shell is too wide to mount here: its source says when the phone's top bar is drawn.
		expect(appLayout).toMatch(
			/const onComponentPage = \$derived\(componentPageId\(page\.url\.pathname\) !== null\);/
		);
		expect(appLayout).toMatch(/\{#if shell\.isPhone && !onComponentPage\}\s*<PhoneTopBar/);
		expect(componentPageId('/admin/components/entra')).toBe('entra');
		expect(componentPageId('/admin/users')).toBeNull();
	});

	it('shows a bar back to the components, with the name, for phones only', () => {
		at('/admin/components/entra', { id: 'entra' });
		mounted.push(mount(ComponentPage, { target: document.body }));
		flushSync();
		const bar = document.querySelector<HTMLElement>('[data-phone-back]')!;
		expect(bar.classList.contains('md:hidden')).toBe(true);
		const link = bar.querySelector('a')!;
		expect(link.getAttribute('href')).toBe('/admin/components');
		expect(link.textContent?.trim()).toBe(m.addon_entra_name());
		// The accessible name holds the visible text (WCAG 2.5.3) and says where the link leads.
		expect(link.getAttribute('aria-label')).toBe(
			m.addon_page_back_named({ name: m.addon_entra_name() })
		);
		expect(link.getAttribute('aria-label')).toContain(link.textContent!.trim());
		expect(document.querySelector('h2[tabindex="-1"]')?.textContent?.trim()).toBe(
			m.addon_entra_name()
		);
	});

	it('an id this version does not have: the bar says "Components", not the identifier', () => {
		at('/admin/components/printer', { id: 'printer' });
		mounted.push(mount(ComponentPage, { target: document.body }));
		flushSync();
		const link = document.querySelector<HTMLAnchorElement>('[data-phone-back] a')!;
		expect(link.textContent?.trim()).toBe(m.addons_title());
		expect(link.textContent).not.toContain('printer');
		expect(link.getAttribute('aria-label')).toBe(
			m.addon_page_back_named({ name: m.addons_title() })
		);
	});

	it('reads which page is a component page', () => {
		expect(componentPageId('/admin/components/entra')).toBe('entra');
		expect(componentPageId('/admin/components/entra/')).toBe('entra');
		expect(componentPageId('/admin/components')).toBeNull();
		expect(componentPageId('/admin/components/')).toBeNull();
		expect(componentPageId('/admin/users/3')).toBeNull();
		expect(componentPageId('/admin/components/a/b')).toBeNull();
	});
});
