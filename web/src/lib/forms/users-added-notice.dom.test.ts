import { flushSync, mount, unmount } from 'svelte';
import { toast } from 'svelte-sonner';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { api } from '#lib/api/index.ts';
import * as m from '#lib/paraglide/messages.js';
import UsersPage from './UsersPageHost.test-host.svelte';
import { pending } from './pending.svelte.ts';

vi.mock('svelte-sonner', () => ({
	toast: Object.assign(vi.fn(), { error: vi.fn(), success: vi.fn() })
}));

/*
 * Administration > Users: "Add the user" only puts the account on the
 * pending list. The person is told so (toast), and the save bar draws the
 * eye, because nothing exists yet.
 */
let instance: object | null = null;

beforeEach(() => {
	vi.spyOn(api, 'listUsers').mockResolvedValue({ users: [] } as never);
	vi.mocked(toast).mockClear();
});

afterEach(() => {
	if (instance) void unmount(instance);
	instance = null;
	pending.discard();
	document.body.innerHTML = '';
	vi.restoreAllMocks();
});

function type(input: HTMLInputElement, value: string) {
	input.value = value;
	input.dispatchEvent(new Event('input', { bubbles: true }));
	flushSync();
}

const buttonNamed = (name: string) =>
	[...document.querySelectorAll<HTMLButtonElement>('button')].find(
		(button) => button.textContent?.trim() === name
	);

describe('adding a user', () => {
	it('tells that Save is still to press, and makes the bar draw the eye', async () => {
		instance = mount(UsersPage, { target: document.body });
		flushSync();
		await vi.waitFor(() => expect(buttonNamed(m.admin_add_user())).toBeDefined());
		buttonNamed(m.admin_add_user())!.click();
		flushSync();
		await vi.waitFor(() => expect(document.getElementById('new-username')).not.toBeNull());
		type(document.getElementById('new-username') as HTMLInputElement, 'alex');
		type(
			document.getElementById('new-password') as HTMLInputElement,
			'a long and steady sentence'
		);
		const nudges = pending.nudges;
		buttonNamed(m.admin_create_submit())!.click();
		flushSync();

		expect(toast).toHaveBeenCalledWith(m.admin_user_added_pending(), expect.anything());
		expect(m.admin_user_added_pending()).toContain('Save');
		expect(pending.nudges).toBe(nudges + 1);
		expect(pending.count).toBe(1);
	});

	it('says nothing when the form is refused', async () => {
		instance = mount(UsersPage, { target: document.body });
		flushSync();
		await vi.waitFor(() => expect(buttonNamed(m.admin_add_user())).toBeDefined());
		buttonNamed(m.admin_add_user())!.click();
		flushSync();
		await vi.waitFor(() => expect(document.getElementById('new-username')).not.toBeNull());
		buttonNamed(m.admin_create_submit())!.click();
		flushSync();
		expect(toast).not.toHaveBeenCalled();
		expect(pending.count).toBe(0);
	});
});
