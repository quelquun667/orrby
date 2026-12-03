import { flushSync, mount, unmount } from 'svelte';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { api, ApiError } from '#lib/api/index.ts';
import type { AccountSso as Status } from '#lib/api/types.ts';
import * as m from '#lib/paraglide/messages.js';
import AccountSso from './AccountSso.svelte';

const pageState = vi.hoisted(() => ({ url: new URL('http://localhost/account') }));
vi.mock('$app/state', () => ({ page: pageState }));

/*
 * Account > Single sign-on (v0.7, plan §1.7.5): hidden when it is off, the
 * state, the dialog that asks the password (and the code), the messages of
 * the return.
 */
let instance: object | null = null;

const base: Status = {
	enabled: true,
	label: 'Dex',
	linked: false,
	canLink: true,
	canUnlink: false,
	needsCode: false,
	passwordOff: false
};

async function settle() {
	for (let i = 0; i < 6; i++) {
		await Promise.resolve();
		flushSync();
		await new Promise((resolve) => setTimeout(resolve, 10));
	}
}

async function open(status: Partial<Status>, url = 'http://localhost/account') {
	pageState.url = new URL(url);
	vi.spyOn(api.directory, 'accountSso').mockResolvedValue({ ...base, ...status });
	instance = mount(AccountSso, { target: document.body });
	await settle();
}

function type(id: string, value: string) {
	const input = document.getElementById(id) as HTMLInputElement;
	input.value = value;
	input.dispatchEvent(new Event('input', { bubbles: true }));
	flushSync();
}

async function submit() {
	document.querySelector('form')!.requestSubmit();
	await settle();
}

afterEach(() => {
	if (instance) void unmount(instance);
	instance = null;
	document.body.innerHTML = '';
	vi.restoreAllMocks();
});

describe('the single sign-on of the account', () => {
	it('is hidden when single sign-on is off', async () => {
		await open({ enabled: false, canLink: false });
		expect(document.querySelector('[data-account-sso]')).toBeNull();
	});

	it('links with the password, never without it', async () => {
		const link = vi
			.spyOn(api.directory, 'linkSso')
			.mockRejectedValueOnce(new ApiError(403, 'wrong_password', 'no'));
		await open({});
		expect(document.querySelector('[data-sso-state]')!.textContent).toContain(
			m.account_sso_not_linked()
		);
		document.querySelector<HTMLButtonElement>('[data-sso-link]')!.click();
		await settle();
		expect(document.getElementById('sso-code')).toBeNull();
		await submit();
		expect(link).not.toHaveBeenCalled();
		expect(document.querySelector('[data-sso-error]')!.textContent).toBe(
			m.account_sso_err_password()
		);
		type('sso-password', 'wrong');
		await submit();
		expect(link).toHaveBeenCalledWith('wrong', undefined);
		expect(document.querySelector('[data-sso-error]')!.textContent).toBe(
			m.account_sso_err_password()
		);
	});

	it('asks the code when two-step sign-in is on', async () => {
		const link = vi
			.spyOn(api.directory, 'linkSso')
			.mockRejectedValue(new ApiError(403, 'invalid_code', 'no'));
		await open({ needsCode: true });
		document.querySelector<HTMLButtonElement>('[data-sso-link]')!.click();
		await settle();
		type('sso-password', 'pw');
		type('sso-code', '123456');
		await submit();
		expect(link).toHaveBeenCalledWith('pw', '123456');
		expect(document.querySelector('[data-sso-error]')!.textContent).toBe(
			m.account_sso_err_code()
		);
	});

	it('shows the link and offers to unlink it, with the password', async () => {
		const unlink = vi.spyOn(api.directory, 'unlinkSso').mockResolvedValue();
		await open({
			linked: true,
			linkedAt: '2026-11-27T08:00:00Z',
			canLink: false,
			canUnlink: true
		});
		expect(document.querySelector('[data-sso-link]')).toBeNull();
		expect(document.querySelector('[data-sso-state]')!.textContent).toContain('Dex');
		document.querySelector<HTMLButtonElement>('[data-sso-unlink]')!.click();
		await settle();
		type('sso-password', 'pw');
		await submit();
		expect(unlink).toHaveBeenCalledWith('pw');
		expect(document.querySelector('[data-sso-back]')!.textContent).toContain(
			m.account_sso_back_unlinked()
		);
	});

	it('shows which identity is linked', async () => {
		await open({
			linked: true,
			linkedAt: '2026-11-27T08:00:00Z',
			identity: 'alex@dex.example',
			canLink: false,
			canUnlink: true
		});
		expect(document.querySelector('[data-sso-identity]')!.textContent).toContain(
			m.account_sso_identity({ identity: 'alex@dex.example' })
		);
		void unmount(instance!);
		document.body.innerHTML = '';
		await open({ linked: true, canLink: false, canUnlink: true });
		expect(document.querySelector('[data-sso-identity]')).toBeNull();
	});

	it('asks the code to unlink when two-step sign-in is on', async () => {
		const unlink = vi
			.spyOn(api.directory, 'unlinkSso')
			.mockRejectedValue(new ApiError(403, 'invalid_code', 'no'));
		await open({ linked: true, canLink: false, canUnlink: true, needsCode: true });
		document.querySelector<HTMLButtonElement>('[data-sso-unlink]')!.click();
		await settle();
		type('sso-password', 'pw');
		type('sso-code', '654321');
		await submit();
		expect(unlink).toHaveBeenCalledWith('pw', '654321');
		expect(document.querySelector('[data-sso-error]')!.textContent).toBe(
			m.account_sso_err_code()
		);
	});

	it('tells a stale sign-in at the provider', async () => {
		await open({}, 'http://localhost/account?sso=stale_login');
		expect(document.querySelector('[data-sso-back]')!.textContent).toContain(
			m.account_sso_back_stale()
		);
	});

	// #325: the sso component's option "linked accounts no longer sign in
	// with a password".
	it('says a linked account signs in through the provider only, without "Unlink"', async () => {
		await open({ linked: true, canLink: false, canUnlink: false, passwordOff: true });
		expect(document.querySelector('[data-sso-unlink]')).toBeNull();
		expect(document.querySelector('[data-sso-intro]')!.textContent!.trim()).toBe(
			m.account_sso_password_off({ name: 'Dex' })
		);
	});

	it('warns before a link that the password will stop working', async () => {
		await open({ passwordOff: true });
		expect(document.querySelector('[data-sso-link]')).not.toBeNull();
		expect(document.querySelector('[data-sso-intro]')!.textContent!.trim()).toBe(
			m.account_sso_intro_password_off({ name: 'Dex' })
		);
	});

	it('tells an unlink refused by the option', async () => {
		vi.spyOn(api.directory, 'unlinkSso').mockRejectedValue(
			new ApiError(403, 'sso_required', 'no')
		);
		await open({ linked: true, canLink: false, canUnlink: true });
		document.querySelector<HTMLButtonElement>('[data-sso-unlink]')!.click();
		await settle();
		type('sso-password', 'pw');
		await submit();
		expect(document.querySelector('[data-sso-error]')!.textContent).toBe(
			m.account_sso_err_sso_required()
		);
	});

	it('offers neither for an account the SSO created', async () => {
		await open({ linked: true, canLink: false, canUnlink: false });
		expect(document.querySelector('[data-sso-link]')).toBeNull();
		expect(document.querySelector('[data-sso-unlink]')).toBeNull();
		expect(document.querySelector('[data-account-sso]')!.textContent).toContain(
			m.account_sso_sso_only({ name: 'Dex' })
		);
	});

	it('tells the return from the provider', async () => {
		await open(
			{ linked: true, canLink: false, canUnlink: true },
			'http://localhost/account?sso=linked'
		);
		expect(document.querySelector('[data-sso-back]')!.getAttribute('role')).toBe('status');
		expect(document.querySelector('[data-sso-back]')!.textContent).toContain(
			m.account_sso_back_linked()
		);
		void unmount(instance!);
		document.body.innerHTML = '';
		await open({}, 'http://localhost/account?sso=taken');
		expect(document.querySelector('[data-sso-back]')!.getAttribute('role')).toBe('alert');
		expect(document.querySelector('[data-sso-back]')!.textContent).toContain(
			m.account_sso_back_taken()
		);
	});
});
