import { flushSync, mount, unmount } from 'svelte';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { api, ApiError } from '#lib/api/index.ts';
import { session } from '#lib/auth/session.svelte.ts';
import * as m from '#lib/paraglide/messages.js';
import { overwriteGetLocale } from '#lib/paraglide/runtime.js';
import Page from './+page.svelte';

const pageState = vi.hoisted(() => ({ url: new URL('http://localhost/login') }));
vi.mock('$app/navigation', () => ({ goto: vi.fn() }));
vi.mock('$app/paths', () => ({ resolve: (path: string) => path }));
vi.mock('$app/state', () => ({ page: pageState }));

/*
 * The sign-in page when the sso component's option refuses the right
 * password of a linked account (#325): 403 `sso_required` says the account
 * signs in through single sign-on and puts the SSO button first; a wrong
 * password keeps its own message.
 */
let instance: object | null = null;

async function settle() {
	for (let i = 0; i < 6; i++) {
		await Promise.resolve();
		flushSync();
		await new Promise((resolve) => setTimeout(resolve, 10));
	}
}

async function signIn(error: ApiError) {
	pageState.url = new URL('http://localhost/login');
	vi.spyOn(api.directory, 'ssoInfo').mockResolvedValue({ enabled: true, label: 'Entra ID' });
	instance = mount(Page, { target: document.body });
	await settle();
	vi.spyOn(session, 'login').mockRejectedValue(error);
	for (const [id, value] of [
		['login-username', 'alex'],
		['login-password', 'right-password-1']
	]) {
		const input = document.getElementById(id) as HTMLInputElement;
		input.value = value;
		input.dispatchEvent(new Event('input', { bubbles: true }));
	}
	document
		.querySelector('form')!
		.dispatchEvent(new SubmitEvent('submit', { cancelable: true, bubbles: true }));
	await settle();
}

const ssoButton = () => document.querySelector<HTMLButtonElement>('[data-sso-button]')!;
const submitButton = () => document.querySelector<HTMLButtonElement>('form button[type="submit"]')!;

afterEach(() => {
	try {
		localStorage.removeItem('orrby.sso');
	} catch {
		// not available
	}
	if (instance) void unmount(instance);
	instance = null;
	document.body.innerHTML = '';
	vi.restoreAllMocks();
	overwriteGetLocale(() => 'en');
});

describe('the sign-in page when single sign-on is required', () => {
	it('says the account signs in through single sign-on and puts its button first', async () => {
		overwriteGetLocale(() => 'fr');
		await signIn(new ApiError(403, 'sso_required', 'sso'));
		const alert = document.getElementById('login-error')!.textContent!;
		expect(alert).toContain('Ce compte se connecte par la connexion unique');
		expect(alert).not.toContain(m.login_error_credentials());
		// The SSO button takes the main colour; "Se connecter" steps back.
		expect(ssoButton().className).toContain('bg-primary');
		expect(submitButton().className).toContain('bg-secondary');
		expect(submitButton().className).not.toContain('bg-primary');
		expect(document.body.textContent).not.toContain(m.login_code_expired());
	});

	it('keeps the usual message and the plain button for a wrong password', async () => {
		await signIn(new ApiError(401, 'invalid_credentials', 'no'));
		const alert = document.getElementById('login-error')!.textContent!;
		expect(alert).toContain(m.login_error_credentials());
		expect(alert).not.toContain(m.login_error_sso_required());
		expect(ssoButton().className).not.toContain('bg-primary');
		expect(submitButton().className).toContain('bg-primary');
	});

	it('gives the main colour back to the sign-in button before any refusal', async () => {
		pageState.url = new URL('http://localhost/login');
		vi.spyOn(api.directory, 'ssoInfo').mockResolvedValue({ enabled: true, label: 'Entra ID' });
		instance = mount(Page, { target: document.body });
		await settle();
		expect(submitButton().className).toContain('bg-primary');
		expect(ssoButton().className).toContain('bg-secondary');
	});
});
