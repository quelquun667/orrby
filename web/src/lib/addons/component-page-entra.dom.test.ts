import { mount, unmount } from 'svelte';
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest';
import { api } from '#lib/api/index.ts';
import { createMockApi } from '#lib/api/mock.ts';
import type { Api, User } from '#lib/api/types.ts';
import { session } from '#lib/auth/session.svelte.ts';
import { SAVED, settle, spyClient } from '#lib/directory/entra-testkit.ts';
import { pending } from '#lib/forms/pending.svelte.ts';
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
		}
	});
});
