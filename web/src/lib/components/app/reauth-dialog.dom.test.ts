import { flushSync, mount, unmount } from 'svelte';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { api, ApiError } from '#lib/api/index.ts';
import { confirmation } from '#lib/auth/confirm.svelte.ts';
import { session } from '#lib/auth/session.svelte.ts';
import { pending } from '#lib/forms/pending.svelte.ts';
import * as m from '#lib/paraglide/messages.js';
import ReauthDialog from './ReauthDialog.svelte';

/*
 * The window of the confirmed mode (#329): the fields it shows, the keyboard,
 * the errors of the contract in the window, and the departure to the provider.
 */
let instance: object | null = null;
let opener: HTMLButtonElement;

async function settle() {
	for (let i = 0; i < 6; i++) {
		await Promise.resolve();
		flushSync();
		await new Promise((resolve) => setTimeout(resolve, 10));
	}
}

/** Mounts the window and asks it, as the client does after a 403 `confirm_required`. */
async function ask(how: { method: 'password' | 'sso'; needsCode: boolean }) {
	vi.spyOn(api.directory, 'ssoInfo').mockResolvedValue({ enabled: true, label: 'Dex' });
	instance = mount(ReauthDialog, { target: document.body });
	opener.focus();
	const outcome = confirmation.ask(how);
	await settle();
	return { outcome };
}

function field(id: string): HTMLInputElement | null {
	return document.getElementById(id) as HTMLInputElement | null;
}

function type(id: string, value: string) {
	const input = field(id)!;
	input.value = value;
	input.dispatchEvent(new Event('input', { bubbles: true }));
	flushSync();
}

async function submit() {
	document.querySelector<HTMLFormElement>('[data-reauth] form')!.requestSubmit();
	await settle();
}

const isOpen = () => document.querySelector('[data-reauth]') !== null;
const problem = () => document.querySelector('[data-reauth-error]')?.textContent ?? '';

beforeEach(() => {
	opener = document.createElement('button');
	document.body.append(opener);
});

afterEach(() => {
	confirmation.settle(false);
	if (instance) void unmount(instance);
	instance = null;
	document.body.innerHTML = '';
	vi.restoreAllMocks();
	vi.unstubAllGlobals();
	pending.leaving = false;
});

describe('the confirmation window, with a password', () => {
	it('opens on the password, without a code field when none is asked', async () => {
		await ask({ method: 'password', needsCode: false });
		expect(isOpen()).toBe(true);
		expect(document.activeElement).toBe(field('reauth-password'));
		expect(field('reauth-code')).toBeNull();
		expect(document.querySelector('[data-reauth]')!.textContent).toContain(
			m.confirm_text_password()
		);
	});

	it('shows the code field only when two-step sign-in is on', async () => {
		await ask({ method: 'password', needsCode: true });
		expect(field('reauth-code')).not.toBeNull();
	});

	it('confirms with Enter, sends the password, closes and lets the request go on', async () => {
		const confirm = vi.spyOn(api, 'confirm').mockResolvedValue(undefined);
		const { outcome } = await ask({ method: 'password', needsCode: false });
		type('reauth-password', 'Tr0ub4dor&3xyz');
		await submit();
		expect(confirm).toHaveBeenCalledExactlyOnceWith({ password: 'Tr0ub4dor&3xyz' });
		await expect(outcome).resolves.toBe(true);
		expect(isOpen()).toBe(false);
	});

	it('sends the code with the password when it is asked, and asks for both', async () => {
		const confirm = vi.spyOn(api, 'confirm').mockResolvedValue(undefined);
		await ask({ method: 'password', needsCode: true });
		type('reauth-password', 'Tr0ub4dor&3xyz');
		await submit();
		expect(confirm).not.toHaveBeenCalled();
		type('reauth-code', ' 123456 ');
		await submit();
		expect(confirm).toHaveBeenCalledExactlyOnceWith({
			password: 'Tr0ub4dor&3xyz',
			code: '123456'
		});
	});

	it('shows a wrong password in the window, keeps it open, then accepts the next try', async () => {
		const confirm = vi
			.spyOn(api, 'confirm')
			.mockRejectedValueOnce(new ApiError(403, 'wrong_password', 'no'))
			.mockResolvedValueOnce(undefined);
		const { outcome } = await ask({ method: 'password', needsCode: false });
		type('reauth-password', 'nope');
		await submit();
		expect(isOpen()).toBe(true);
		expect(problem()).toBe(m.confirm_err_password());
		expect(field('reauth-password')!.value).toBe('');
		expect(document.activeElement).toBe(field('reauth-password'));
		type('reauth-password', 'Tr0ub4dor&3xyz');
		await submit();
		expect(confirm).toHaveBeenCalledTimes(2);
		await expect(outcome).resolves.toBe(true);
	});

	it('shows a wrong code on the code field', async () => {
		vi.spyOn(api, 'confirm').mockRejectedValueOnce(new ApiError(403, 'invalid_code', 'no'));
		await ask({ method: 'password', needsCode: true });
		type('reauth-password', 'Tr0ub4dor&3xyz');
		type('reauth-code', '000000');
		await submit();
		expect(problem()).toBe(m.confirm_err_code());
		expect(document.activeElement).toBe(field('reauth-code'));
		expect(field('reauth-password')!.value).toBe('Tr0ub4dor&3xyz');
	});

	it('tells the wait of a 429', async () => {
		vi.spyOn(api, 'confirm').mockRejectedValueOnce(
			new ApiError(429, 'rate_limited', 'slow', { retryAfter: 30 })
		);
		await ask({ method: 'password', needsCode: false });
		type('reauth-password', 'x');
		await submit();
		expect(problem()).toBe(m.confirm_err_rate({ seconds: 30 }));
	});

	it('goes back to the sign-in when the session is gone (401)', async () => {
		vi.spyOn(api, 'confirm').mockRejectedValueOnce(new ApiError(401, 'unauthenticated', 'no'));
		const expire = vi.spyOn(session, 'expire').mockImplementation(() => {});
		const { outcome } = await ask({ method: 'password', needsCode: false });
		type('reauth-password', 'x');
		await submit();
		expect(expire).toHaveBeenCalledOnce();
		await expect(outcome).resolves.toBe(false);
		expect(isOpen()).toBe(false);
	});

	it('cancels with Escape and gives the focus back to the button that was used', async () => {
		const { outcome } = await ask({ method: 'password', needsCode: false });
		field('reauth-password')!.dispatchEvent(
			new KeyboardEvent('keydown', { key: 'Escape', bubbles: true })
		);
		await settle();
		await expect(outcome).resolves.toBe(false);
		expect(isOpen()).toBe(false);
		expect(document.activeElement).toBe(opener);
	});

	it('gives the focus back to a button that was disabled while its request ran', async () => {
		vi.spyOn(api.directory, 'ssoInfo').mockResolvedValue({ enabled: true, label: 'Dex' });
		instance = mount(ReauthDialog, { target: document.body });
		opener.focus();
		// The button disables itself while it waits: the focus falls back to body.
		opener.disabled = true;
		opener.blur();
		expect(document.activeElement).toBe(document.body);
		const outcome = confirmation.ask({ method: 'password', needsCode: false });
		await settle();
		field('reauth-password')!.dispatchEvent(
			new KeyboardEvent('keydown', { key: 'Escape', bubbles: true })
		);
		await settle();
		await expect(outcome).resolves.toBe(false);
		// The request fails as cancelled and the button is enabled again a little later.
		opener.disabled = false;
		await new Promise((resolve) => setTimeout(resolve, 120));
		expect(document.activeElement).toBe(opener);
	});

	it('cancels with the Cancel button', async () => {
		const { outcome } = await ask({ method: 'password', needsCode: false });
		const cancel = [
			...document.querySelectorAll<HTMLButtonElement>('[data-reauth] button')
		].find((button) => button.textContent?.trim() === m.confirm_cancel())!;
		expect(cancel.type).toBe('button');
		cancel.click();
		await settle();
		await expect(outcome).resolves.toBe(false);
	});

	it('shares one window between two refused requests', async () => {
		vi.spyOn(api, 'confirm').mockResolvedValue(undefined);
		const { outcome: first } = await ask({ method: 'password', needsCode: false });
		const second = confirmation.ask({ method: 'password', needsCode: false });
		await settle();
		expect(document.querySelectorAll('[data-reauth]')).toHaveLength(1);
		type('reauth-password', 'x');
		await submit();
		await expect(Promise.all([first, second])).resolves.toEqual([true, true]);
	});

	it('moves to the provider when the server says the account confirms there', async () => {
		vi.spyOn(api, 'confirm').mockRejectedValueOnce(new ApiError(403, 'confirm_by_sso', 'sso'));
		await ask({ method: 'password', needsCode: false });
		type('reauth-password', 'x');
		await submit();
		expect(field('reauth-password')).toBeNull();
		expect(document.querySelector('[data-reauth-leave]')).not.toBeNull();
	});
});

describe('the confirmation window, at the provider', () => {
	function stubLocation() {
		const assign = vi.fn();
		vi.stubGlobal('location', {
			href: 'http://localhost/admin/users?tab=new&confirm=failed#x',
			assign
		});
		return assign;
	}

	it('offers the provider by name, with the warning about the reload, and no password field', async () => {
		await ask({ method: 'sso', needsCode: false });
		expect(field('reauth-password')).toBeNull();
		const text = document.querySelector('[data-reauth]')!.textContent!;
		expect(text).toContain(m.confirm_sso_go({ name: 'Dex' }));
		expect(text).toContain(m.confirm_sso_leave());
		expect(document.activeElement?.textContent).toContain(m.confirm_sso_go({ name: 'Dex' }));
	});

	it('starts from the current page and sends the browser to the provider', async () => {
		const assign = stubLocation();
		const start = vi
			.spyOn(api, 'confirmSso')
			.mockResolvedValue({ url: 'https://idp.example/authorize?x=1' });
		await ask({ method: 'sso', needsCode: false });
		await submit();
		expect(start).toHaveBeenCalledExactlyOnceWith({ return: '/admin/users?tab=new' });
		expect(assign).toHaveBeenCalledExactlyOnceWith('https://idp.example/authorize?x=1');
		// The leave guard stays quiet: this window already told that the changes are lost.
		expect(pending.leaving).toBe(true);
	});

	it('asks the code first when two-step sign-in is on, and sends it', async () => {
		const assign = stubLocation();
		const start = vi
			.spyOn(api, 'confirmSso')
			.mockResolvedValue({ url: 'https://idp.example/a' });
		await ask({ method: 'sso', needsCode: true });
		expect(document.activeElement).toBe(field('reauth-code'));
		await submit();
		expect(start).not.toHaveBeenCalled();
		type('reauth-code', '123456');
		await submit();
		expect(start).toHaveBeenCalledExactlyOnceWith({
			return: '/admin/users?tab=new',
			code: '123456'
		});
		expect(assign).toHaveBeenCalledOnce();
	});

	it('stays in the window, with a message, when the start is refused', async () => {
		const assign = stubLocation();
		vi.spyOn(api, 'confirmSso').mockRejectedValueOnce(new ApiError(404, 'sso_off', 'off'));
		await ask({ method: 'sso', needsCode: false });
		await submit();
		expect(problem()).toBe(m.confirm_err_sso_off());
		expect(assign).not.toHaveBeenCalled();
		expect(pending.leaving).toBe(false);
	});
});
