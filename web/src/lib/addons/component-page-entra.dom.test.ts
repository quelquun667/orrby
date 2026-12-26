import { mount, unmount } from 'svelte';
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest';
import { page } from '$app/state';
import { api } from '#lib/api/index.ts';
import { createMockApi } from '#lib/api/mock.ts';
import type { Api, User } from '#lib/api/types.ts';
import { session } from '#lib/auth/session.svelte.ts';
import {
	buttonNamed,
	SAVED,
	settle,
	spyClient,
	type as typeInto
} from '#lib/directory/entra-testkit.ts';
import { detailOf } from '#lib/forms/changed-fields.ts';
import { pending } from '#lib/forms/pending.svelte.ts';
import * as m from '#lib/paraglide/messages.js';
import Host from './ComponentPageHost.test-host.svelte';

/*
 * The page of Entra ID with its real settings form (1.13.0): the form's
 * cards (Settings, Test, Synchronization) sit in the page's column, each
 * reached by its shortcut.
 */
let instance: object | null = null;
let mock: Api;

function memoryStorage(): Pick<Storage, 'getItem' | 'setItem'> {
	let saved: string | null = null;
	return { getItem: () => saved, setItem: (_key, value) => (saved = value) };
}

async function openEntra() {
	mock = createMockApi({
		latencyMs: 0,
		preset: 'ready',
		demoEntra: 'ready',
		storage: memoryStorage()
	});
	vi.spyOn(api, 'adminAddons').mockImplementation(() => mock.adminAddons());
	vi.spyOn(api, 'me').mockImplementation(() => mock.me());
	spyClient(SAVED, {});
	instance = mount(Host, { target: document.body, props: { id: 'entra' } });
	await settle(12);
}

const byId = (id: string) => document.getElementById(id)!;
const slot = () => document.querySelector<HTMLElement>('[data-settings-slot]')!;
const barDetail = () =>
	document.querySelector<HTMLElement>('[data-save-bar-detail]')?.textContent?.trim() ?? '';
const titleOf = (anchor: string) => byId(byId(anchor).getAttribute('aria-labelledby')!);

beforeAll(async () => {
	await import('#lib/components/admin/EntraSettingsForm.svelte');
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

describe('the page of Entra ID with its form', () => {
	it('stacks the cards of the form in one column, with no card around them', async () => {
		await openEntra();
		const column = slot();
		expect(column.classList.contains('flex')).toBe(true);
		expect(column.classList.contains('flex-col')).toBe(true);
		expect(column.classList.contains('gap-5')).toBe(true);
		for (const anchor of ['reglages', 'test', 'synchronisation']) {
			// Each card is a child of the column itself: the page adds no frame of its own.
			expect(byId(anchor).parentElement).toBe(column);
			expect(titleOf(anchor).tagName).toBe('H3');
		}
		expect(column.classList.contains('border')).toBe(false);
	});

	it('leads each shortcut to its card, the focus on the card title', async () => {
		await openEntra();
		const links = [...document.querySelectorAll<HTMLAnchorElement>('[data-section-link]')].map(
			(a) => a.dataset.sectionLink
		);
		expect(links).toEqual(['reglages', 'test', 'synchronisation', 'retirer']);
		for (const anchor of ['test', 'synchronisation', 'reglages']) {
			const link = document.querySelector<HTMLAnchorElement>(
				`[data-section-link="${anchor}"]`
			)!;
			expect(link.getAttribute('href')).toBe(`#${anchor}`);
			link.click();
			await settle(2);
			expect(document.activeElement).toBe(titleOf(anchor));
			// A focused title is not a control: no ring, as the title of the page.
			expect(titleOf(anchor).classList.contains('outline-none')).toBe(true);
		}
		const remove = document.querySelector<HTMLAnchorElement>('[data-section-link="retirer"]')!;
		remove.click();
		await settle(2);
		expect(document.activeElement?.id).toBe('retirer-title');
		expect(document.activeElement!.classList.contains('outline-none')).toBe(true);
	});

	it('names in the save bar the setting changed, and the secret by its label only', async () => {
		const value = 'not-a-real-secret-4f1c';
		await openEntra();
		expect(barDetail()).toBe('');
		typeInto('entra-intervalMinutes', '45');
		await settle(2);
		expect(barDetail()).toContain(m.addon_entra_interval_label());
		expect(barDetail()).not.toContain(m.addon_entra_secret_label());
		buttonNamed(m.addon_directory_secret_replace())!.click();
		await settle(2);
		typeInto('entra-secret', value);
		await settle(2);
		expect(barDetail()).toContain(m.addon_entra_secret_label());
		expect(barDetail()).toContain(m.addon_entra_interval_label());
		const bar = document.querySelector<HTMLElement>('[data-slot="save-bar"]')!;
		expect(bar.textContent).not.toContain(value);
		// The "Modified" notes under the fields never carry the value either.
		const notes = [...document.querySelectorAll<HTMLElement>('[data-changed]')];
		expect(notes.length).toBeGreaterThanOrEqual(2);
		for (const note of notes) expect(note.textContent).not.toContain(value);
		expect(document.querySelector('[data-changed="secret"]')?.textContent?.trim()).toBe(
			m.addon_form_changed_secret()
		);
	});

	describe('arriving by an address with an anchor', () => {
		const original = Element.prototype.scrollIntoView;
		let scrolled: Element[] = [];
		beforeEach(() => {
			scrolled = [];
			Element.prototype.scrollIntoView = vi.fn(function (this: Element) {
				scrolled.push(this);
			});
		});
		afterEach(() => {
			Element.prototype.scrollIntoView = original;
			page.url = new URL('http://localhost/');
		});

		it('scrolls to the section once its form is loaded, and focuses its title', async () => {
			page.url = new URL('http://localhost/admin/components/entra#synchronisation');
			await openEntra();
			const title = titleOf('synchronisation');
			expect(document.activeElement).toBe(title);
			expect(scrolled).toContain(title);
		});

		it('an anchor this page has no section for: the focus goes to the page title', async () => {
			page.url = new URL('http://localhost/admin/components/entra#nowhere');
			await openEntra();
			expect(document.activeElement?.id).toBe('addon-page-title');
			expect(scrolled).toHaveLength(0);
		});

		it('without an anchor: the page title, nothing scrolled', async () => {
			await openEntra();
			expect(document.activeElement?.id).toBe('addon-page-title');
			expect(scrolled).toHaveLength(0);
		});
	});

	it('says the same in its number and its names: one setting, then two', async () => {
		await openEntra();
		const status = () =>
			document
				.querySelector<HTMLElement>('[data-slot="save-bar"] [role="status"]')!
				.textContent!.trim();
		typeInto('entra-intervalMinutes', '45');
		await settle(2);
		expect(status()).toBe(
			m.addon_form_savebar_detail({ count: 1, detail: m.addon_entra_interval_label() })
		);
		buttonNamed(m.addon_directory_secret_replace())!.click();
		await settle(2);
		typeInto('entra-secret', 'not-a-real-secret-4f1c');
		await settle(2);
		// Two settings named, so two: never "1 modification" over two names.
		expect(status()).toBe(
			m.addon_form_savebar_detail({
				count: 2,
				detail: `${m.addon_entra_secret_label()}, ${m.addon_entra_interval_label()}`
			})
		);
		expect(pending.count).toBe(2);
	});

	it('leaves out a field with no label', () => {
		expect(detailOf([{ body: {}, changed: [{ label: '', before: null }] } as never])).toBe('');
		const change = {
			body: {},
			changed: [
				{ label: '', before: null },
				{ label: 'Cloud', before: 'Mondial' }
			]
		};
		expect(detailOf([change as never])).toBe('Cloud');
	});
});
