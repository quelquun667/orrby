import { flushSync, mount, unmount } from 'svelte';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { api } from '#lib/api/index.ts';
import { createMockApi } from '#lib/api/mock.ts';
import type {
	AdminAddon,
	AdminAddonsResponse,
	Api,
	ApplyAddonsRequest,
	EntraStatus,
	User
} from '#lib/api/types.ts';
import { session } from '#lib/auth/session.svelte.ts';
import { pending } from '#lib/forms/pending.svelte.ts';
import * as m from '#lib/paraglide/messages.js';
import { overwriteGetLocale } from '#lib/paraglide/runtime.js';
import Page from '../../routes/(app)/admin/components/+page.svelte';
import { rememberOpened, takeLastOpened } from './last-opened.ts';

/*
 * The catalogue of Administration > Components (1.13.0), mounted for real: the
 * groups and their counts, the search and the chips (and the address that
 * keeps them), the compact card (a link to the page of an added component, a
 * button to add the others), the focus coming and going, and the Entra ID
 * notes. Removing and erasing live on each component's page.
 */
const router = vi.hoisted(() => ({
	page: { url: new URL('http://localhost/admin/components'), state: {} },
	replaceState: vi.fn()
}));
vi.mock('$app/state', () => ({ page: router.page }));
vi.mock('$app/navigation', () => ({
	goto: vi.fn(),
	beforeNavigate: vi.fn(),
	replaceState: router.replaceState
}));
vi.mock('$app/paths', () => ({
	resolve: (path: string, params?: { id?: string }) =>
		path.replace('/(app)', '').replace('[id]', params?.id ?? '')
}));

let instance: object | null = null;

const IDS = [
	'notes',
	'calendar',
	'reminders',
	'caldav',
	'history',
	'devices',
	'webdav',
	'sso',
	'entra',
	'ldap',
	'ntfsimport',
	'videopreviews',
	'convert'
] as const;
const ADDED = ['notes', 'calendar', 'caldav', 'history', 'sso'];

const addon = (id: string, patch: Partial<AdminAddon> = {}): AdminAddon => ({
	id,
	nameKey: `addon_${id}_name`,
	descriptionKey: `addon_${id}_description`,
	version: '1.0.0',
	state: ADDED.includes(id) ? 'added' : null,
	lastError: null,
	idleCost: { memoryBytes: 0, tasks: 0 },
	needsTools: false,
	addedAt: ADDED.includes(id) ? '2026-12-01T10:00:00Z' : null,
	audience: 'people',
	access: null,
	...patch
});
/** The 13 components: Notes, Calendar, CalDAV, History and SSO added; `patch` changes some. */
const list = (patch: Record<string, Partial<AdminAddon>> = {}): AdminAddonsResponse => ({
	addons: IDS.map((id) => addon(id, patch[id])),
	toolsAvailable: true,
	toolsChecking: false,
	toolsUnneeded: false
});

async function settle() {
	for (let i = 0; i < 6; i++) {
		await Promise.resolve();
		flushSync();
		await new Promise((resolve) => setTimeout(resolve, 10));
	}
}

/** The page over a list read in these states. */
async function open(response: AdminAddonsResponse = list()) {
	vi.spyOn(api, 'adminAddons').mockResolvedValue(response);
	instance = mount(Page, { target: document.body });
	await settle();
}

/** The page over the in-memory server (Notes and History added): what a save answers is real. */
let mock: Api;
let apply: ReturnType<typeof vi.fn>;
async function openMock() {
	let saved: string | null = null;
	mock = createMockApi({
		latencyMs: 0,
		preset: 'ready',
		storage: { getItem: () => saved, setItem: (_key, value) => (saved = value) }
	});
	apply = vi.fn((request: ApplyAddonsRequest) => mock.applyAddons(request));
	vi.spyOn(api, 'adminAddons').mockImplementation(() => mock.adminAddons());
	vi.spyOn(api, 'applyAddons').mockImplementation(apply as never);
	vi.spyOn(api, 'me').mockImplementation(() => mock.me());
	instance = mount(Page, { target: document.body });
	await settle();
}

const card = (id: string) => document.querySelector<HTMLElement>(`[data-addon="${id}"]`);
const cards = () =>
	[...document.querySelectorAll<HTMLElement>('[data-addon]')].map((c) => c.dataset.addon);
const addButton = (id: string) => card(id)!.querySelector<HTMLButtonElement>('button')!;
const settingsLink = (id: string) => card(id)!.querySelector<HTMLAnchorElement>('a[href]');
const field = () => document.querySelector<HTMLInputElement>('input[type="search"]')!;
const chip = (value: string) =>
	document.querySelector<HTMLButtonElement>(`[data-category="${value}"]`)!;
const results = () => document.querySelector<HTMLElement>('[data-results-status]')!;
const heading = (group: string) => document.getElementById(`addons-${group}`);

function search(value: string) {
	field().value = value;
	field().dispatchEvent(new Event('input', { bubbles: true }));
	flushSync();
}
async function click(node: HTMLElement | null | undefined) {
	expect(node).toBeTruthy();
	node!.click();
	await settle();
}

beforeEach(() => {
	overwriteGetLocale(() => 'fr');
	session.user = { id: 1, username: 'admin', isAdmin: true } as User;
	session.addons = [];
	router.page.url = new URL('http://localhost/admin/components');
	router.replaceState.mockClear();
	vi.spyOn(session, 'refreshAddons').mockResolvedValue(true);
	takeLastOpened();
});
afterEach(() => {
	if (instance) void unmount(instance);
	instance = null;
	pending.discard();
	pending.settleWaiting(false);
	session.user = null;
	document.body.innerHTML = '';
	vi.restoreAllMocks();
	overwriteGetLocale(() => 'en');
});

describe('the groups', () => {
	it('shows Added and Available with their counts', async () => {
		await open();
		expect(heading('added')!.textContent).toMatch(/Ajoutés\s*·\s*5/);
		expect(heading('available')!.textContent).toMatch(/Disponibles\s*·\s*8/);
		expect(cards()).toHaveLength(13);
		expect(card('notes')!.closest('section')!.getAttribute('aria-labelledby')).toBe(
			'addons-added'
		);
		expect(card('ldap')!.closest('section')!.getAttribute('aria-labelledby')).toBe(
			'addons-available'
		);
	});

	it('hides a group with nothing in it while a search or a chip is on, and counts what is left', async () => {
		await open();
		search('ldap');
		expect(cards()).toEqual(['ldap']);
		expect(heading('added')).toBeNull();
		expect(heading('available')!.textContent).toMatch(/Disponibles\s*·\s*1/);
		search('');
		await click(chip('tools'));
		expect(cards()).toEqual(['videopreviews', 'convert']);
		expect(heading('added')).toBeNull();
	});
});

describe('search and chips', () => {
	it('presses one chip at a time, and the counts follow the search', async () => {
		await open();
		expect(chip('all').getAttribute('aria-pressed')).toBe('true');
		expect(chip('accounts').getAttribute('aria-pressed')).toBe('false');
		expect(chip('accounts').getAttribute('aria-label')).toBe(
			m.addons_catalog_chip({ name: 'Comptes et connexion', count: 4 })
		);
		search('sync');
		expect(chip('all').getAttribute('aria-label')).toBe(
			m.addons_catalog_chip({ name: 'Tous', count: 3 })
		);
		expect(chip('personal').getAttribute('aria-label')).toBe(
			m.addons_catalog_chip({ name: 'Personnel', count: 1 })
		);
		expect(chip('accounts').getAttribute('aria-label')).toBe(
			m.addons_catalog_chip({ name: 'Comptes et connexion', count: 2 })
		);
		await click(chip('accounts'));
		expect(chip('accounts').getAttribute('aria-pressed')).toBe('true');
		expect(chip('all').getAttribute('aria-pressed')).toBe('false');
		// The chip and the search together (AND): CalDAV is Personal, so it goes.
		expect(cards()).toEqual(['entra', 'ldap']);
		expect(chip('accounts').parentElement!.getAttribute('role')).toBe('group');
	});

	it('finds by name, description or keyword, says which, and marks the words found', async () => {
		await open();
		search('CAL');
		const name = card('calendar')!.querySelector('[data-addon-name] mark')!;
		expect(name.textContent).toBe('Cal');
		search('markdown');
		const description = card('notes')!.querySelector<HTMLElement>('[data-addon-description]')!;
		expect(description.querySelector('mark')!.textContent).toBe('Markdown');
		// A description that matched is shown whole: not cut to two lines.
		expect(description.classList.contains('line-clamp-2')).toBe(false);
		search('');
		expect(
			card('notes')!
				.querySelector('[data-addon-description]')!
				.classList.contains('line-clamp-2')
		).toBe(true);
		search('azure');
		const found = card('entra')!.querySelector('[data-found-by-keyword]')!;
		expect(found.textContent).toContain('Trouvé par le mot-clé');
		expect(found.querySelector('mark')!.textContent).toBe('Azure');
		expect(card('entra')!.querySelector('[data-addon-name] mark')).toBeNull();
	});

	it('says when nothing matches, and "Clear the search" empties the field and takes the focus', async () => {
		await open();
		search('imprimante');
		expect(cards()).toEqual([]);
		const none = document.querySelector<HTMLElement>('[data-no-result]')!;
		expect(none.textContent).toContain(m.addons_catalog_no_result({ query: 'imprimante' }));
		await click(
			[...none.querySelectorAll('button')].find((b) =>
				b.textContent?.includes(m.addons_catalog_search_clear())
			)
		);
		expect(field().value).toBe('');
		expect(document.activeElement).toBe(field());
		expect(cards()).toHaveLength(13);
		expect(document.querySelector('[data-no-result]')).toBeNull();
	});

	it('keeps a status region from the first draw, filled 300 ms after the last change', async () => {
		await open();
		expect(results().getAttribute('role')).toBe('status');
		expect(results().textContent).toBe('');
		vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] });
		try {
			search('sync');
			vi.advanceTimersByTime(299);
			flushSync();
			expect(results().textContent).toBe('');
			vi.advanceTimersByTime(1);
			flushSync();
			expect(results().textContent).toBe(m.addons_catalog_results({ count: 3 }));
			// Each change starts the wait again: the first count is not read out.
			search('sync');
			search('');
			vi.advanceTimersByTime(299);
			flushSync();
			expect(results().textContent).toBe(m.addons_catalog_results({ count: 3 }));
			vi.advanceTimersByTime(1);
			flushSync();
			expect(results().textContent).toBe(m.addons_catalog_results({ count: 13 }));
		} finally {
			vi.useRealTimers();
		}
	});

	it('writes the search and the chip in the address, and drops them when emptied', async () => {
		await open();
		search('sync');
		const url = () => router.replaceState.mock.lastCall![0] as URL;
		expect(url().searchParams.get('q')).toBe('sync');
		await click(chip('accounts'));
		expect(url().searchParams.get('q')).toBe('sync');
		expect(url().searchParams.get('cat')).toBe('accounts');
		search('');
		expect(url().searchParams.has('q')).toBe(false);
		await click(chip('all'));
		expect(url().searchParams.has('cat')).toBe(false);
	});

	it('reads ?q and ?cat on arrival', async () => {
		router.page.url = new URL('http://localhost/admin/components?q=sync&cat=accounts');
		await open();
		expect(field().value).toBe('sync');
		expect(chip('accounts').getAttribute('aria-pressed')).toBe('true');
		expect(cards()).toEqual(['entra', 'ldap']);
	});
});

describe('the compact card', () => {
	it('links an added component to its page and gives an available one an Add button', async () => {
		await open();
		const link = settingsLink('calendar')!;
		expect(link.getAttribute('href')).toBe('/admin/components/calendar');
		expect(link.getAttribute('aria-label')).toBe(
			m.addons_catalog_settings_named({ name: m.addon_calendar_name() })
		);
		expect(card('calendar')!.querySelector('button')).toBeNull();
		// Not added: the name leads to the page (1.13.0, #153); it is not a "Settings" link.
		expect(settingsLink('convert')!.getAttribute('href')).toBe('/admin/components/convert');
		expect(settingsLink('convert')!.hasAttribute('data-addon-settings')).toBe(false);
		expect(addButton('convert').getAttribute('aria-label')).toBe(
			m.addons_action_add_named({ name: m.addon_convert_name() })
		);
	});

	it('on a phone, one link covers an added card, its chevron is hidden from readers, no button inside', async () => {
		await open();
		for (const id of ADDED) {
			const links = card(id)!.querySelectorAll('a');
			expect(links, id).toHaveLength(1);
			expect(card(id)!.querySelectorAll('button'), id).toHaveLength(0);
			// Stretched over the card below `md`, with only the chevron showing.
			expect(links[0].className).toContain('max-md:after:absolute');
			expect(links[0].className).toContain('max-md:after:inset-0');
			expect(links[0].querySelector('svg')!.getAttribute('aria-hidden')).toBe('true');
			expect(links[0].querySelector('span')!.className).toContain('max-md:sr-only');
		}
		// An available card is not clickable as a whole: its name is a link (not stretched), its button stays beside it.
		expect(card('convert')!.querySelectorAll('a')).toHaveLength(1);
		expect(settingsLink('convert')!.className).not.toContain('after:absolute');
		expect(card('convert')!.querySelectorAll('button')).toHaveLength(1);
	});

	it('a removed component says its data is kept, and Add brings it back', async () => {
		await openMock();
		await mock.applyAddons({ changes: [{ id: 'notes', action: 'remove', data: 'keep' }] });
		void unmount(instance!);
		document.body.innerHTML = '';
		instance = mount(Page, { target: document.body });
		await settle();
		const removed = card('notes')!;
		expect(removed.dataset.status).toBe('removed');
		expect(removed.textContent).toContain(m.addons_removed_note());
		await click(addButton('notes'));
		await pending.save();
		await settle();
		expect(apply).toHaveBeenLastCalledWith({ changes: [{ id: 'notes', action: 'add' }] });
		expect(card('notes')!.dataset.status).toBe('running');
	});

	it('locks the buttons while a save runs', async () => {
		await openMock();
		await click(addButton('videopreviews'));
		let release: () => void = () => {};
		apply.mockImplementationOnce(
			(request: ApplyAddonsRequest) =>
				new Promise((resolve) => {
					release = () => resolve(mock.applyAddons(request));
				})
		);
		const saving = pending.save();
		await settle();
		expect(addButton('videopreviews').disabled).toBe(true);
		expect(addButton('ntfsimport').disabled).toBe(true);
		release();
		await saving;
		await settle();
		expect(card('ntfsimport') && addButton('ntfsimport').disabled).toBe(false);
	});
});

describe('the focus', () => {
	it('goes to the card of the page we come back from, once', async () => {
		rememberOpened('calendar');
		await open();
		expect(document.activeElement).toBe(settingsLink('calendar'));
		expect(takeLastOpened()).toBeNull();
	});

	it('is not moved when no page was opened before', async () => {
		await open();
		expect(document.activeElement).toBe(document.body);
	});

	it('goes to the Settings link of the component just added, when only one was', async () => {
		await openMock();
		await click(addButton('devices'));
		expect(pending.count).toBe(1);
		await pending.save();
		await settle();
		expect(card('devices')!.dataset.status).toBe('running');
		expect(document.activeElement).toBe(settingsLink('devices'));
	});

	it('stays where it is when several components were added', async () => {
		await openMock();
		await click(addButton('devices'));
		await click(addButton('videopreviews'));
		await pending.save();
		await settle();
		expect(document.activeElement).not.toBe(settingsLink('devices'));
		expect(document.activeElement).not.toBe(settingsLink('videopreviews'));
	});
});

describe('Entra ID', () => {
	const status = (fields: Partial<EntraStatus>) =>
		({ secretSet: true, secretExpiresOn: '', secretExpiry: '', ...fields }) as EntraStatus;
	const ENTRA_ADDED = { entra: { state: 'added' as const, addedAt: '2026-12-01T10:00:00Z' } };

	it('asks for the single sign-on while it is neither added nor being added, without greying Add', async () => {
		await open(list({ sso: { state: null, addedAt: null } }));
		const note = card('entra')!.querySelector('[data-needs-sso]')!;
		expect(note.textContent).toContain(m.addons_catalog_entra_needs_sso());
		expect(addButton('entra').disabled).toBe(false);
		// Choosing the single sign-on takes the sentence away.
		await click(addButton('sso'));
		expect(card('entra')!.querySelector('[data-needs-sso]')).toBeNull();
		await click(addButton('sso'));
		expect(card('entra')!.querySelector('[data-needs-sso]')).not.toBeNull();
	});

	it('does not ask when the single sign-on is already added', async () => {
		await open();
		expect(card('entra')!.querySelector('[data-needs-sso]')).toBeNull();
	});

	it('shows the badge and the warning of a secret that expires soon, or has expired', async () => {
		const read = vi
			.spyOn(api.directory, 'entraStatus')
			.mockResolvedValue(status({ secretExpiry: 'soon', secretExpiresOn: '2026-12-26' }));
		await open(list(ENTRA_ADDED));
		expect(read).toHaveBeenCalledOnce();
		expect(card('entra')!.textContent).toContain(m.addons_catalog_secret_badge());
		const warning = card('entra')!.querySelector('[data-secret-warning]')!;
		expect(warning.getAttribute('data-secret-warning')).toBe('soon');
		expect(warning.textContent).toContain('26 décembre 2026');
		expect(warning.textContent).toContain(
			m.addons_catalog_secret_soon({ date: '26 décembre 2026' })
		);
		// Only Entra ID carries it.
		expect(card('notes')!.textContent).not.toContain(m.addons_catalog_secret_badge());

		void unmount(instance!);
		document.body.innerHTML = '';
		read.mockResolvedValue(status({ secretExpiry: 'expired', secretExpiresOn: '2026-12-01' }));
		instance = mount(Page, { target: document.body });
		await settle();
		expect(card('entra')!.querySelector('[data-secret-warning]')!.textContent).toContain(
			m.addons_catalog_secret_expired({ date: '1 décembre 2026' })
		);
	});

	it('shows nothing for a secret that is fine, and asks only for an administrator when Entra ID is added', async () => {
		const read = vi.spyOn(api.directory, 'entraStatus').mockResolvedValue(status({}));
		await open(list(ENTRA_ADDED));
		expect(card('entra')!.querySelector('[data-secret-warning]')).toBeNull();
		expect(card('entra')!.textContent).not.toContain(m.addons_catalog_secret_badge());
		expect(read).toHaveBeenCalledOnce();

		void unmount(instance!);
		document.body.innerHTML = '';
		read.mockClear();
		await open(list());
		expect(read).not.toHaveBeenCalled();
		void unmount(instance!);
		document.body.innerHTML = '';
		session.user = { id: 2, username: 'alex', isAdmin: false } as User;
		await open(list(ENTRA_ADDED));
		expect(read).not.toHaveBeenCalled();
	});
});

describe('the way to a component that is not added (A1 = B1)', () => {
	it.each([
		['an available one', list(), 'videopreviews', 'available'],
		[
			'a removed one',
			list({ videopreviews: { state: 'removed', addedAt: null } }),
			'videopreviews',
			'removed'
		]
	])(
		'%s has a link to its page on its name, and Add is not inside it',
		async (_name, response, id, state) => {
			await open(response);
			const row = card(id)!;
			expect(row.dataset.status).toBe(state);
			const links = row.querySelectorAll('a');
			expect(links).toHaveLength(1);
			const link = links[0];
			expect(link.getAttribute('href')).toBe(`/admin/components/${id}`);
			// The name of the link is the name of the component, and it is the card's title.
			expect(link.getAttribute('aria-label')).toBeNull();
			expect(link.textContent!.replace(/\s+/g, ' ').trim()).toBe(
				m.addon_videopreviews_name()
			);
			expect(link.closest('[data-addon-name]')).not.toBeNull();
			// Never a button inside a link: Add stays beside it.
			expect(link.querySelector('button')).toBeNull();
			expect(addButton(id).closest('a')).toBeNull();
		}
	);

	it('keeps one link on an added card, which is not the name', async () => {
		await open();
		expect(card('notes')!.querySelectorAll('a')).toHaveLength(1);
		expect(card('notes')!.querySelector('[data-addon-name] a')).toBeNull();
	});

	it('marks the words found inside the name link', async () => {
		await open();
		search('Convert');
		expect(card('convert')!.querySelector('a mark')).not.toBeNull();
	});

	it('takes the focus back on the name link of an available card', async () => {
		rememberOpened('videopreviews');
		await open();
		expect(document.activeElement).toBe(settingsLink('videopreviews'));
		expect(document.activeElement!.tagName).toBe('A');
	});
});

describe('the focus goes to the link of the card, never to the first control (B2)', () => {
	it('is the link, not "Copy", on a card waiting for the Tools service', async () => {
		rememberOpened('videopreviews');
		await open(
			list({
				videopreviews: {
					state: 'waiting_tools',
					needsTools: true,
					addedAt: '2026-12-01T10:00:00Z'
				}
			})
		);
		const row = card('videopreviews')!;
		expect(row.dataset.status).toBe('waiting_tools');
		// The trap: the first control of the card, in the document order, is "Copy".
		expect(row.querySelector('a[href], button:not([disabled])')!.tagName).toBe('BUTTON');
		expect(document.activeElement).toBe(row.querySelector('a[data-addon-link]'));
	});

	it('is the Settings link after a save that added one component, on a card that waits for Tools', async () => {
		await openMock();
		await click(addButton('videopreviews'));
		await pending.save();
		await settle();
		const row = card('videopreviews')!;
		expect(document.activeElement).toBe(row.querySelector('a[data-addon-link]'));
	});
});

describe('on a phone, the stretched link leaves what must stay clickable (B3)', () => {
	it('lifts the "Copy" button and the error text above it', async () => {
		await open(
			list({
				videopreviews: {
					state: 'waiting_tools',
					needsTools: true,
					addedAt: '2026-12-01T10:00:00Z'
				},
				convert: { state: 'error', lastError: 'boom', addedAt: '2026-12-01T10:00:00Z' }
			})
		);
		const copy = card('videopreviews')!.querySelector('button')!;
		const alert = card('convert')!.querySelector('[role="alert"]')!;
		const stretched = card('convert')!.querySelector('a')!;
		expect(stretched.className).toContain('max-md:after:absolute');
		for (const node of [copy, alert]) {
			expect(node.className).toContain('relative');
			expect(node.className).toContain('z-10');
		}
	});
});

describe('the headings go down one level at a time (B4)', () => {
	it('is h2 for the page, h3 for the groups, h4 for each card', async () => {
		await open();
		const levels = [...document.querySelectorAll('h1,h2,h3,h4,h5,h6')].map((h) =>
			Number(h.tagName[1])
		);
		expect(levels.slice(0, 3)).toEqual([2, 3, 4]);
		expect(levels.filter((level) => level === 3)).toHaveLength(2);
		expect(levels.filter((level) => level === 4)).toHaveLength(13);
		levels.forEach((level, index) => {
			if (index > 0) expect(level - levels[index - 1]).toBeLessThanOrEqual(1);
		});
		for (const name of document.querySelectorAll('[data-addon-name]')) {
			expect(name.tagName).toBe('H4');
		}
	});
});

describe('the chip of an empty category (B9)', () => {
	it('is greyed for a search that finds nothing there, and the chip pressed stays free', async () => {
		await open();
		search('zzzzzz');
		expect(chip('personal').disabled).toBe(true);
		expect(chip('tools').disabled).toBe(true);
		expect(chip('all').disabled).toBe(false);
	});

	it('stays free when it is the one pressed', async () => {
		await open();
		await click(chip('tools'));
		search('zzzzzz');
		expect(chip('tools').disabled).toBe(false);
		expect(chip('personal').disabled).toBe(true);
	});
});

describe('the demo of all the components, without the Entra ID demo (captures 1)', () => {
	it('opens, with the 13 cards, when Entra ID is added but has no data', async () => {
		let saved: string | null = null;
		const all = createMockApi({
			latencyMs: 0,
			preset: 'ready',
			demoAddons: 'all',
			storage: { getItem: () => saved, setItem: (_key, value) => (saved = value) }
		});
		vi.spyOn(api, 'adminAddons').mockImplementation(() => all.adminAddons());
		const status = vi
			.spyOn(api.directory, 'entraStatus')
			.mockImplementation(() => all.directory.entraStatus());
		instance = mount(Page, { target: document.body });
		await settle();
		expect(status).toHaveBeenCalled();
		expect(cards()).toHaveLength(13);
		expect(card('entra')!.dataset.status).toBe('running');
		expect(card('entra')!.querySelector('[data-secret-warning]')).toBeNull();
	});
});
