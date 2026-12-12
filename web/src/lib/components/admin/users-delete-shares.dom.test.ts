import { flushSync, mount, unmount } from 'svelte';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { api } from '#lib/api/index.ts';
import type { User } from '#lib/api/index.ts';
import * as m from '#lib/paraglide/messages.js';
import UserDialogs from './UserDialogs.svelte';

/*
 * Administration > Users > Delete: the box says what the account shares
 * (calendars and lists, and with how many people), because deleting the account
 * deletes them for those people too. Nothing at 0, and the box still opens when
 * the route does not answer.
 */
const sam = { id: 2, username: 'sam' } as User;
let instance: object | null = null;

afterEach(() => {
	if (instance) void unmount(instance);
	instance = null;
	document.body.innerHTML = '';
	vi.restoreAllMocks();
});

async function openFor(user: User) {
	instance = mount(UserDialogs, {
		target: document.body,
		props: {
			createOpen: false,
			resetFor: null,
			deleteFor: user,
			isNameTaken: () => false,
			oncreate: () => {},
			onpassword: () => {},
			ondelete: () => {}
		}
	});
	for (let i = 0; i < 4; i++) {
		await new Promise((resolve) => setTimeout(resolve, 5));
		flushSync();
	}
	return document.querySelector<HTMLElement>('[role="dialog"]')!;
}

describe('deleting an account that shares calendars or lists', () => {
	it('says how many it shares and with how many people', async () => {
		const spy = vi.spyOn(api, 'userShares').mockResolvedValue({ objects: 2, people: 4 });
		const dialog = await openFor(sam);
		expect(spy).toHaveBeenCalledWith(2);
		expect(dialog.querySelector('[data-slot="delete-shares"]')?.textContent).toBe(
			m.users_delete_shares({ name: 'sam', objects: 2, people: 4 })
		);
	});

	it('says nothing when it shares nothing', async () => {
		vi.spyOn(api, 'userShares').mockResolvedValue({ objects: 0, people: 0 });
		const dialog = await openFor(sam);
		expect(dialog.querySelector('[data-slot="delete-shares"]')).toBeNull();
		expect(dialog.textContent).toContain(m.admin_delete_text());
	});

	it('still opens when the figures cannot be read', async () => {
		vi.spyOn(api, 'userShares').mockRejectedValue(new Error('no route'));
		const dialog = await openFor(sam);
		expect(dialog.querySelector('[data-slot="delete-shares"]')).toBeNull();
		expect(dialog.textContent).toContain(m.admin_delete_text());
	});
});

describe('the sentence counts the people in the singular and the plural', () => {
	it('says "1 person", then "4 people"', () => {
		expect(m.users_delete_shares({ name: 'sam', objects: 1, people: 1 })).toContain(
			'with 1 person:'
		);
		expect(m.users_delete_shares({ name: 'sam', objects: 2, people: 4 })).toContain(
			'with 4 people:'
		);
		expect(m.users_delete_shares({ name: 'sam', objects: 1, people: 1 })).not.toContain(
			'1 people'
		);
	});
});
