import { flushSync, mount, unmount } from 'svelte';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { api, ApiError } from '#lib/api/index.ts';
import type { User } from '#lib/api/types.ts';
import * as m from '#lib/paraglide/messages.js';
import { overwriteGetLocale } from '#lib/paraglide/runtime.js';
import UserAddonsSection from './UserAddonsSection.svelte';

vi.mock('$app/paths', () => ({ resolve: (path: string) => path }));

/*
 * Users page, "Components" (#78): a person's line opens to the components
 * they can use and those they cannot, read when it opens; read only.
 */
let instance: object | null = null;
let userAddons: ReturnType<typeof vi.spyOn>;

const people = [
	{ id: 2, username: 'alex' },
	{ id: 3, username: 'sam' }
] as User[];

async function settle() {
	for (let i = 0; i < 6; i++) {
		await Promise.resolve();
		flushSync();
	}
}

beforeEach(() => {
	overwriteGetLocale(() => 'fr');
	userAddons = vi.spyOn(api, 'userAddons').mockImplementation(async (id) => ({
		addons:
			id === 3
				? [
						{ id: 'calendar', allowed: true },
						{ id: 'notes', allowed: false },
						{ id: 'reminders', allowed: false }
					]
				: [{ id: 'notes', allowed: true }]
	}));
	instance = mount(UserAddonsSection, { target: document.body, props: { users: people } });
	flushSync();
});

afterEach(() => {
	if (instance) void unmount(instance);
	instance = null;
	document.body.innerHTML = '';
	vi.restoreAllMocks();
	overwriteGetLocale(() => 'en');
});

const line = (id: number) => document.querySelector<HTMLElement>(`[data-user-addons="${id}"]`)!;

async function open(id: number) {
	const details = line(id).querySelector('details')!;
	details.open = true;
	details.dispatchEvent(new Event('toggle'));
	await settle();
}

describe('the components of a person on the Users page', () => {
	it('reads nothing until a line is opened', () => {
		expect(userAddons).not.toHaveBeenCalled();
		expect(line(3).textContent).toContain('sam');
	});

	it('says what the person can use and what they cannot', async () => {
		await open(3);
		expect(userAddons).toHaveBeenCalledWith(3);
		expect(line(3).querySelector('[data-can]')?.textContent?.trim()).toBe(
			m.users_addons_can({ names: m.addon_calendar_name() })
		);
		expect(line(3).querySelector('[data-cannot]')?.textContent?.trim()).toBe(
			m.users_addons_cannot({
				names: `${m.addon_notes_name()}, ${m.addon_reminders_name()}`
			})
		);
	});

	it('links to Components to change the list, and has nothing to save', async () => {
		await open(2);
		const link = line(2).querySelector<HTMLAnchorElement>('a')!;
		expect(link.textContent?.trim()).toBe(m.users_addons_change());
		expect(link.getAttribute('href')).toBe('/(app)/admin/components');
		expect(line(2).querySelector('[data-cannot]')).toBeNull();
		expect(line(2).querySelector('input, select, textarea')).toBeNull();
	});

	it('says so when the person cannot be read', async () => {
		userAddons.mockRejectedValueOnce(new ApiError(500, 'internal', 'boom'));
		await open(2);
		expect(line(2).querySelector('[role="alert"]')?.textContent).toContain(
			m.users_addons_error()
		);
	});

	it('says so when no component for people is added', async () => {
		userAddons.mockResolvedValueOnce({ addons: [] });
		await open(2);
		expect(line(2).textContent).toContain(m.users_addons_none());
	});

	it('names a component by its message key, and an unknown one by its id', async () => {
		userAddons.mockResolvedValueOnce({
			addons: [
				{ id: 'webdav', allowed: true },
				{ id: 'ldap', allowed: true },
				{ id: 'brandnew', allowed: false }
			]
		});
		await open(2);
		expect(line(2).querySelector('[data-can]')?.textContent?.trim()).toBe(
			m.users_addons_can({ names: `${m.addon_webdav_name()}, ${m.addon_ldap_name()}` })
		);
		expect(line(2).querySelector('[data-cannot]')?.textContent?.trim()).toBe(
			m.users_addons_cannot({ names: 'brandnew' })
		);
	});

	it('offers to try again after an error, and shows the list when the second read works', async () => {
		userAddons.mockRejectedValueOnce(new ApiError(500, 'internal', 'boom'));
		await open(2);
		const retry = line(2).querySelector<HTMLButtonElement>('button')!;
		expect(retry.textContent?.trim()).toBe(m.action_retry());
		retry.click();
		await settle();
		expect(userAddons).toHaveBeenCalledTimes(2);
		expect(line(2).querySelector('[role="alert"]')).toBeNull();
		expect(line(2).querySelector('[data-can]')?.textContent).toContain(m.addon_notes_name());
	});

	it('announces the loading as a status', async () => {
		userAddons.mockImplementationOnce(() => new Promise(() => {}));
		await open(2);
		const status = line(2).querySelector('[role="status"]');
		expect(status?.textContent).toContain(m.users_addons_loading());
	});
});
