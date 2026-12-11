import { flushSync, mount, unmount } from 'svelte';
import { toast } from 'svelte-sonner';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { api } from '#lib/api/index.ts';
import { ApiError } from '#lib/api/client.ts';
import * as m from '#lib/paraglide/messages.js';
import UsersPage from './UsersPageHost.test-host.svelte';
import { pending } from './pending.svelte.ts';

vi.mock('svelte-sonner', () => ({
	toast: Object.assign(vi.fn(), { error: vi.fn(), success: vi.fn() })
}));

/*
 * Administration > Users: the server refuses an account password that holds
 * the username, that repeats the same characters, or that is one of the most
 * used. The refusal comes when Save runs (creation and change by an
 * administrator): the row says why, in words, not "something went wrong".
 */
let instance: object | null = null;

const sam = {
	id: 7,
	username: 'sam',
	isAdmin: false,
	disabled: false,
	source: 'local',
	quotaBytes: null,
	usedBytes: 0,
	createdAt: '2026-12-01T10:00:00Z',
	lastLoginAt: null
};

const refusal = (code: string) =>
	new ApiError(422, 'validation', 'Some fields are invalid.', { fields: { password: code } });

const wording: Record<string, () => string> = {
	common: () => m.err_password_common(),
	has_username: () => m.err_password_has_username(),
	repetitive: () => m.err_password_repetitive({ min: 5 })
};

beforeEach(() => {
	vi.spyOn(api, 'listUsers').mockResolvedValue({ users: [sam] } as never);
	vi.mocked(toast.error).mockClear();
});

afterEach(() => {
	if (instance) void unmount(instance);
	instance = null;
	pending.discard();
	document.body.innerHTML = '';
	vi.restoreAllMocks();
});

function type(id: string, value: string) {
	const input = document.getElementById(id) as HTMLInputElement;
	input.value = value;
	input.dispatchEvent(new Event('input', { bubbles: true }));
	flushSync();
}

const buttonNamed = (name: string) =>
	[...document.querySelectorAll<HTMLButtonElement>('button')].find(
		(button) => button.textContent?.trim() === name || button.getAttribute('aria-label') === name
	);

async function open() {
	instance = mount(UsersPage, { target: document.body });
	flushSync();
	await vi.waitFor(() => expect(buttonNamed(m.admin_add_user())).toBeDefined());
}

async function save() {
	buttonNamed(m.action_save())!.click();
	flushSync();
	await vi.waitFor(() => expect(vi.mocked(toast.error)).toHaveBeenCalled());
}

describe('Users: a password the server refuses', () => {
	it.each(['common', 'has_username', 'repetitive'])(
		'says why a new account is refused (%s)',
		async (code) => {
			vi.spyOn(api, 'createUser').mockRejectedValue(refusal(code));
			await open();
			buttonNamed(m.admin_add_user())!.click();
			flushSync();
			await vi.waitFor(() => expect(document.getElementById('new-username')).not.toBeNull());
			type('new-username', 'alex');
			type('new-password', 'a long and steady sentence');
			buttonNamed(m.admin_create_submit())!.click();
			flushSync();
			await save();
			expect(document.body.textContent).toContain(wording[code]());
		}
	);

	it.each(['common', 'has_username', 'repetitive'])(
		'says why a new password set by an administrator is refused (%s)',
		async (code) => {
			vi.spyOn(api, 'updateUser').mockRejectedValue(refusal(code));
			await open();
			await vi.waitFor(() => expect(buttonNamed(m.admin_action_reset())).toBeDefined());
			buttonNamed(m.admin_action_reset())!.click();
			flushSync();
			await vi.waitFor(() => expect(document.getElementById('reset-password')).not.toBeNull());
			type('reset-password', 'a long and steady sentence');
			// The row's button carries the same words: the dialog's is the submit one.
			document
				.querySelector<HTMLButtonElement>('[data-slot="dialog-content"] button[type="submit"]')!
				.click();
			flushSync();
			await save();
			expect(document.body.textContent).toContain(wording[code]());
		}
	);
});
