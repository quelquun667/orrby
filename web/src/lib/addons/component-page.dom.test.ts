import { flushSync, mount, unmount } from 'svelte';
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest';
import { page } from '$app/state';
import { api } from '#lib/api/index.ts';
import { createMockApi } from '#lib/api/mock.ts';
import type { AdminAddon, Api, User } from '#lib/api/types.ts';
import { session } from '#lib/auth/session.svelte.ts';
import { pageScope } from '#lib/components/admin/AddonPage.svelte';
import { pending } from '#lib/forms/pending.svelte.ts';
import * as m from '#lib/paraglide/messages.js';
import Route from '../../routes/(app)/admin/components/[id]/+page.svelte';
import Host from './ComponentPageHost.test-host.svelte';

// The route reads its id from the page state: a reactive map, so a test can go from one id to another.
vi.mock('$app/state', async () => {
	const { SvelteMap } = await import('svelte/reactivity');
	const params = new SvelteMap<string, string>([['id', 'history']]);
	return {
		page: {
			route: { id: '/(app)/admin/components/[id]' },
			url: new URL('http://localhost/admin/components/history'),
			get params() {
				return Object.fromEntries(params);
			},
			testParams: params
		}
	};
});
const params = (page as unknown as { testParams: Map<string, string> }).testParams;

/*
 * The page of a component (Administration > Components > <name>), mounted
 * for real over the in-memory API: an id this version does not have, a
 * component available (its list offered once "Add" is chosen, before the
 * add), one removed with its data kept, the shortcuts to the sections it
 * shows, "has no settings", the number of people, the focus on its title on
 * arrival, the components that need it, and an id followed by another that
 * starts from an empty state.
 */
let instance: object | null = null;
let mock: Api;

function memoryStorage(): Pick<Storage, 'getItem' | 'setItem'> {
	let saved: string | null = null;
	return { getItem: () => saved, setItem: (_key, value) => (saved = value) };
}

async function setup() {
	mock = createMockApi({ latencyMs: 0, preset: 'ready', storage: memoryStorage() });
	vi.spyOn(api, 'adminAddons').mockImplementation(() => mock.adminAddons());
	vi.spyOn(api, 'addonImpact').mockImplementation((id) => mock.addonImpact(id));
	vi.spyOn(api, 'addonSettings').mockImplementation((id) => mock.addonSettings(id));
	vi.spyOn(api, 'saveAddonSettings').mockImplementation((id, body) =>
		mock.saveAddonSettings(id, body)
	);
	vi.spyOn(api, 'applyAddons').mockImplementation((request) => mock.applyAddons(request));
	vi.spyOn(api, 'previewAddonAccess').mockImplementation((id, request) =>
		mock.previewAddonAccess(id, request)
	);
	vi.spyOn(api, 'me').mockImplementation(() => mock.me());
}

async function settle() {
	for (let i = 0; i < 6; i++) {
		await Promise.resolve();
		flushSync();
		await new Promise((resolve) => setTimeout(resolve, 10));
	}
}

async function open(id: string) {
	instance = mount(Host, { target: document.body, props: { id } });
	await settle();
}

const root = () => document.querySelector<HTMLElement>('[data-addon-page]')!;
const section = (id: string) => document.getElementById(id);
const links = () =>
	[...document.querySelectorAll<HTMLAnchorElement>('[data-section-link]')].map(
		(a) => a.dataset.sectionLink
	);
const action = () => root().querySelector<HTMLButtonElement>('button[data-addon-action]')!;

async function click(element: HTMLElement | null | undefined) {
	expect(element).toBeTruthy();
	element!.click();
	await settle();
}

beforeAll(async () => {
	await import('#lib/components/admin/HistorySettingsForm.svelte');
});

beforeEach(() => {
	session.addons = [];
	session.user = { id: 1, username: 'alex', isAdmin: true } as User;
});

afterEach(() => {
	if (instance) void unmount(instance);
	instance = null;
	pending.discard();
	pending.settleWaiting(false);
	session.user = null;
	document.body.innerHTML = '';
	vi.restoreAllMocks();
});

describe('the page of a component', () => {
	it('an id this version does not have: says so, with a link back, and no section', async () => {
		await setup();
		await open('printer');
		const unknown = document.querySelector<HTMLElement>('[data-unknown]')!;
		expect(unknown.querySelector('[role="alert"]')!.textContent).toBe(
			m.addon_page_unknown({ id: 'printer' })
		);
		const back = unknown.querySelector<HTMLAnchorElement>('a')!;
		expect(back.textContent?.trim()).toBe(m.addon_page_back());
		expect(back.getAttribute('href')).toBe('/(app)/admin/components');
		expect(document.querySelector('[data-sections-nav]')).toBeNull();
		expect(section('retirer')).toBeNull();
		expect(document.activeElement?.id).toBe('addon-page-title');
	});

	it('an id this version does not have: a generic title, the identifier in the sentence only, the way back above', async () => {
		await setup();
		await open('printer');
		const title = document.getElementById('addon-page-title')!;
		expect(title.textContent?.trim()).toBe(m.addon_page_unknown_title());
		expect(title.textContent).not.toContain('printer');
		expect(document.querySelector('[data-unknown]')!.textContent).toContain('printer');
		const crumb = document.querySelector<HTMLElement>('[data-breadcrumb]')!;
		expect(crumb.querySelector('a')!.getAttribute('href')).toBe('/(app)/admin/components');
		expect(crumb.querySelector('[aria-current="page"]')!.textContent?.trim()).toBe(
			m.addon_page_unknown_title()
		);
	});

	it('while the list is read, the title is generic too, never the identifier', async () => {
		await setup();
		vi.spyOn(api, 'adminAddons').mockImplementation(() => new Promise(() => {}));
		await open('printer');
		const title = document.getElementById('addon-page-title')!;
		expect(title.textContent?.trim()).toBe(m.addon_page_generic_title());
		expect(document.querySelector('[data-unknown]')).toBeNull();
	});

	it('while the list is read, a component this version knows keeps its name as the title', async () => {
		await setup();
		vi.spyOn(api, 'adminAddons').mockImplementation(() => new Promise(() => {}));
		await open('notes');
		expect(document.getElementById('addon-page-title')!.textContent?.trim()).toBe(
			m.addon_notes_name()
		);
	});

	it('puts the focus on its title once the list is read, and remembers the page', async () => {
		await setup();
		await open('notes');
		expect(document.activeElement?.id).toBe('addon-page-title');
		expect(document.activeElement?.textContent?.trim()).toBe(m.addon_notes_name());
		const { takeLastOpened } = await import('./last-opened.ts');
		expect(takeLastOpened()).toBe('notes');
	});

	it('a component available: "Add", and "Who can use it" only once Add is chosen, before the add', async () => {
		await setup();
		await open('videopreviews');
		expect(root().dataset.status).toBe('available');
		expect(root().textContent).toContain(m.addon_page_status_available());
		expect(section('ajouter')).not.toBeNull();
		expect(section('acces')).toBeNull();
		expect(section('retirer')).toBeNull();
		expect(action().getAttribute('aria-label')).toBe(
			m.addons_action_add_named({ name: m.addon_videopreviews_name() })
		);
		await click(action());
		expect(root().dataset.status).toBe('will_add');
		expect(section('acces')!.querySelectorAll('input[type="radio"]')).toHaveLength(2);
		// The same button reads Undo, and keeps the focus.
		expect(action().textContent?.trim()).toBe(m.addons_action_undo());
		expect(pending.count).toBe(1);
	});

	it('a component removed with its data kept: its data is kept, Add, and "Erase the data…"', async () => {
		await setup();
		await mock.applyAddons({ changes: [{ id: 'notes', action: 'remove', data: 'keep' }] });
		await open('notes');
		expect(root().dataset.status).toBe('removed');
		expect(root().querySelector('[data-removed-note]')!.textContent).toContain(
			m.addons_removed_note()
		);
		expect(action().textContent?.trim()).toBe(m.addons_action_add());
		const erase =
			section('retirer')!.querySelector<HTMLButtonElement>('[data-action="erase"]')!;
		expect(erase.textContent?.trim()).toBe(m.addon_page_erase_button());
		expect(section('retirer')!.textContent).toContain(m.addon_page_erase_title());
	});

	it('links only to the sections it shows, and a click puts the focus on the section title', async () => {
		await setup();
		await open('history');
		expect(links()).toEqual(['reglages', 'acces', 'retirer']);
		await click(document.querySelector<HTMLElement>('[data-section-link="acces"]'));
		expect(document.activeElement).toBe(document.getElementById('acces-title'));
		await click(document.querySelector<HTMLElement>('[data-section-link="retirer"]'));
		expect(document.activeElement).toBe(document.getElementById('retirer-title'));
	});

	it('a component with no form says it has no settings, and its short page has no shortcuts', async () => {
		await setup();
		await open('notes');
		expect(root().querySelector('[data-no-settings]')!.textContent?.trim()).toBe(
			m.addon_page_no_settings()
		);
		expect(document.querySelector('[data-sections-nav]')).toBeNull();
		expect(section('acces')).not.toBeNull();
		expect(section('retirer')).not.toBeNull();
		await setup();
		void unmount(instance!);
		document.body.innerHTML = '';
		await open('history');
		expect(root().querySelector('[data-no-settings]')).toBeNull();
		expect(root().querySelector('#history-retention')).not.toBeNull();
	});

	it('says how many people can use it, from the rule the server counted, once', async () => {
		await setup();
		const read = mock.adminAddons.bind(mock);
		const chosen = { everyone: false, users: [], groups: [], people: 18 };
		vi.spyOn(api, 'adminAddons').mockImplementation(async () => {
			const list = await read();
			return {
				...list,
				addons: list.addons.map((a) => (a.id === 'notes' ? { ...a, access: chosen } : a))
			};
		});
		await open('notes');
		// The block of the list says the count; the page does not say it a second time.
		const said = [...root().querySelectorAll('#acces p')].filter(
			(p) => p.textContent?.trim() === m.addons_access_count({ count: 18 })
		);
		expect(said).toHaveLength(1);
		expect(said[0].hasAttribute('data-people')).toBe(true);
		expect(root().querySelector('[data-people-count]')).toBeNull();
	});

	it('says that everyone can use it under the block, which says nothing then', async () => {
		await setup();
		await open('notes');
		expect(root().querySelector('#acces [data-people]')).toBeNull();
		expect(root().querySelector('[data-people-count]')!.textContent?.trim()).toBe(
			m.addon_page_everyone()
		);
		// Once a chosen list is drafted, the block speaks for it: "everyone" goes.
		const radios = root().querySelectorAll<HTMLInputElement>('#acces input[type="radio"]');
		radios[1].click();
		await settle();
		expect(root().querySelector('[data-people-count]')).toBeNull();
	});

	it('names the components that need it in Remove, each a link to its page', async () => {
		await setup();
		// The mock has no Calendar: Notes stands for a component that CalDAV needs.
		const read = mock.adminAddons.bind(mock);
		vi.spyOn(api, 'adminAddons').mockImplementation(async () => {
			const list = await read();
			return {
				...list,
				addons: list.addons.map((a) =>
					a.id === 'notes' ? { ...a, requiredBy: ['caldav'] } : a
				)
			};
		});
		await open('notes');
		const box = section('retirer')!.querySelector<HTMLElement>('[data-required-by]')!;
		expect(box.textContent).toContain(m.addon_page_required_by({ count: 1 }));
		const link = box.querySelector<HTMLAnchorElement>('a[data-required-link="caldav"]')!;
		expect(link.textContent?.trim()).toBe(m.addon_caldav_name());
		expect(link.getAttribute('href')).toBe('/(app)/admin/components/[id]');
		// No other component needs History: no such note.
		void unmount(instance!);
		document.body.innerHTML = '';
		await open('history');
		expect(section('retirer')!.querySelector('[data-required-by]')).toBeNull();
	});
});

describe('the route of a component page', () => {
	it('starts each id from an empty state: a draft of one never reaches the next', async () => {
		await setup();
		params.set('id', 'history');
		instance = mount(Route, { target: document.body });
		await settle();
		const retention = document.querySelector<HTMLInputElement>('#history-retention')!;
		retention.value = '45';
		retention.dispatchEvent(new Event('input', { bubbles: true }));
		await settle();
		expect(pending.count).toBe(1);
		params.set('id', 'notes');
		await settle();
		expect(document.querySelector('[data-addon-page="notes"]')).not.toBeNull();
		expect(pending.count).toBe(0);
		// The phone bar leads back to the catalogue, with the name of the component.
		const back = document.querySelector<HTMLAnchorElement>('[data-phone-back] a')!;
		expect(back.getAttribute('href')).toBe('/(app)/admin/components');
		expect(back.textContent?.trim()).toBe(m.addon_notes_name());
	});
});

describe('what the page holds and names', () => {
	const addon = (id: string, state: AdminAddon['state']) => ({ id, state }) as AdminAddon;

	it('holds its own id only, and adds only while the component is not added', () => {
		let list = [addon('notes', 'added'), addon('sso', null)];
		const scope = pageScope(
			() => 'notes',
			() => list
		);
		expect(scope.ids('notes')).toBe(true);
		expect(scope.ids('sso')).toBe(false);
		expect(scope.actions).toEqual(['remove', 'erase']);
		list = [addon('notes', 'removed'), addon('sso', null)];
		expect(scope.actions).toEqual(['add', 'remove', 'erase']);
	});
});
