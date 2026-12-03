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
 * The sign-in page with single sign-on (#306): the button only when the
 * provider is set up, the returns of the callback (`?sso=failed`), and the
 * 503 `directory_unavailable` that is not a wrong password.
 */
let instance: object | null = null;

async function settle() {
	for (let i = 0; i < 6; i++) {
		await Promise.resolve();
		flushSync();
		await new Promise((resolve) => setTimeout(resolve, 10));
	}
}

async function open(
	url = 'http://localhost/login',
	info: unknown = { enabled: true, label: 'Entra ID' }
) {
	pageState.url = new URL(url);
	vi.spyOn(api.directory, 'ssoInfo').mockImplementation(() =>
		info instanceof Error ? Promise.reject(info) : Promise.resolve(info as never)
	);
	instance = mount(Page, { target: document.body });
	await settle();
}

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

const ssoButton = () => document.querySelector<HTMLButtonElement>('[data-sso-button]');

describe('the sign-in page with single sign-on', () => {
	it('writes the button around the provider name, in the language of the page', async () => {
		overwriteGetLocale(() => 'fr');
		await open();
		expect(ssoButton()!.textContent!.trim()).toBe('Se connecter avec Entra ID');
		document.body.innerHTML = '';
		void unmount(instance!);
		overwriteGetLocale(() => 'en');
		await open();
		expect(ssoButton()!.textContent!.trim()).toBe('Sign in with Entra ID');
	});

	it('shows the default text when the settings name none', async () => {
		overwriteGetLocale(() => 'fr');
		await open('http://localhost/login', { enabled: true, label: '' });
		expect(ssoButton()!.textContent!.trim()).toBe(m.login_sso_default());
	});

	it('has no button when the provider is not set up (404) or disabled', async () => {
		await open('http://localhost/login', new ApiError(404, 'not_found', 'no'));
		expect(ssoButton()).toBeNull();
		document.body.innerHTML = '';
		void unmount(instance!);
		await open('http://localhost/login', { enabled: false, label: '' });
		expect(ssoButton()).toBeNull();
	});

	it('keeps the button on a 429, a network error or a 5xx, with the kept answer', async () => {
		await open();
		expect(JSON.parse(localStorage.getItem('orrby.sso')!)).toEqual({
			enabled: true,
			label: 'Entra ID'
		});
		document.body.innerHTML = '';
		void unmount(instance!);
		for (const error of [
			new ApiError(429, 'rate_limited', 'slow'),
			new ApiError(503, 'directory_unavailable', 'down'),
			new TypeError('network')
		]) {
			await open('http://localhost/login', error);
			expect(ssoButton()!.textContent!.trim()).toBe('Sign in with Entra ID');
			document.body.innerHTML = '';
			void unmount(instance!);
		}
	});

	it('shows the button with its default text on an error when nothing is kept', async () => {
		await open('http://localhost/login', new ApiError(429, 'rate_limited', 'slow'));
		expect(ssoButton()!.textContent!.trim()).toBe(m.login_sso_default());
	});

	it('keeps no button on an error when the last answer said the SSO is off', async () => {
		await open('http://localhost/login', { enabled: false, label: '' });
		document.body.innerHTML = '';
		void unmount(instance!);
		await open('http://localhost/login', new ApiError(429, 'rate_limited', 'slow'));
		expect(ssoButton()).toBeNull();
	});

	it('works when the storage is blocked', async () => {
		vi.spyOn(Storage.prototype, 'getItem').mockImplementation(() => {
			throw new Error('blocked');
		});
		vi.spyOn(Storage.prototype, 'setItem').mockImplementation(() => {
			throw new Error('blocked');
		});
		await open();
		expect(ssoButton()!.textContent!.trim()).toBe('Sign in with Entra ID');
		document.body.innerHTML = '';
		void unmount(instance!);
		await open('http://localhost/login', new ApiError(429, 'rate_limited', 'slow'));
		expect(ssoButton()!.textContent!.trim()).toBe(m.login_sso_default());
	});

	it('writes the button text with dir="auto"', async () => {
		await open();
		expect(ssoButton()!.querySelector('[dir="auto"]')).not.toBeNull();
	});

	it('explains the errors of the start, never a JSON page (v0.7)', async () => {
		for (const [code, message] of [
			['off', m.login_sso_off()],
			['config', m.login_sso_config()],
			['unavailable', m.login_sso_unavailable()]
		]) {
			await open(`http://localhost/login?sso=${code}`);
			expect(document.getElementById('login-error')!.textContent, code).toContain(message);
			void unmount(instance!);
			instance = null;
			document.body.innerHTML = '';
			vi.restoreAllMocks();
		}
	});

	it('tells a refusal that comes back from the provider, with one message', async () => {
		await open('http://localhost/login?sso=failed');
		expect(document.getElementById('login-error')!.textContent).toContain(m.login_sso_failed());
	});

	it('says the directory does not answer (503 directory_unavailable), not a wrong password', async () => {
		await open();
		vi.spyOn(session, 'login').mockRejectedValue(
			new ApiError(503, 'directory_unavailable', 'down')
		);
		for (const [id, value] of [
			['login-username', 'alexandre'],
			['login-password', 'whatever-password']
		]) {
			const input = document.getElementById(id) as HTMLInputElement;
			input.value = value;
			input.dispatchEvent(new Event('input', { bubbles: true }));
		}
		document
			.querySelector('form')!
			.dispatchEvent(new SubmitEvent('submit', { cancelable: true, bubbles: true }));
		await settle();
		const alert = document.getElementById('login-error')!.textContent!;
		expect(alert).toContain(m.login_error_directory());
		expect(alert).not.toContain(m.login_error_credentials());
	});
});
