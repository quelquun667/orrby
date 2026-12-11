import { flushSync, mount, unmount } from 'svelte';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { ApiError } from '#lib/api/index.ts';
import { session } from '#lib/auth/session.svelte.ts';
import * as m from '#lib/paraglide/messages.js';
import { overwriteGetLocale } from '#lib/paraglide/runtime.js';
import Page from './+page.svelte';

vi.mock('$app/navigation', () => ({ goto: vi.fn() }));
vi.mock('$app/paths', () => ({ resolve: (path: string) => path }));
vi.mock('$app/state', () => ({ page: { url: new URL('http://localhost/login') } }));

/*
 * #90: behind a reverse proxy that does not pass the Host header, without
 * ORRBY_BASE_URL, the server refuses the sign-in as a cross-origin request
 * (403 `forbidden`). The page says so in words, with its own address,
 * instead of "Something went wrong".
 */

const refused = () =>
	new ApiError(403, 'forbidden', 'Cross-origin request refused.', {
		details: { reason: 'cross_origin' }
	});
/** A server before the reason existed (1.7.0): the same refusal without it. */
const refusedByOldServer = () => new ApiError(403, 'forbidden', 'Cross-origin request refused.');
const help =
	'https://github.com/quelquun667/orrby/blob/main/docs/installation.md#nginx-proxy-manager';

let mounted: object[] = [];

afterEach(() => {
	for (const instance of mounted) void unmount(instance);
	mounted = [];
	document.body.innerHTML = '';
	vi.restoreAllMocks();
	overwriteGetLocale(() => 'en');
});

async function settle() {
	for (let i = 0; i < 6; i++) {
		await Promise.resolve();
		flushSync();
		await new Promise((resolve) => setTimeout(resolve, 10));
	}
}

function type(id: string, value: string) {
	const field = document.getElementById(id) as HTMLInputElement;
	field.value = value;
	field.dispatchEvent(new Event('input', { bubbles: true }));
}

async function submit() {
	document
		.querySelector('form')!
		.dispatchEvent(new SubmitEvent('submit', { cancelable: true, bubbles: true }));
	await settle();
}

async function signIn() {
	mounted.push(mount(Page, { target: document.body }));
	await settle();
	type('login-username', 'alex');
	type('login-password', 'right-password');
	await submit();
}

describe('a sign-in refused as cross-origin', () => {
	it('says the address of the page is not the one the server receives, and what to set', async () => {
		vi.spyOn(session, 'login').mockRejectedValue(refused());
		await signIn();
		const text = document.getElementById('login-error')?.textContent?.trim() ?? '';
		expect(text).toBe(m.err_origin_refused({ address: location.origin, help }));
		expect(text).toContain(location.origin);
		expect(text).toContain('ORRBY_BASE_URL');
		expect(text).toContain('docker-compose.override.yml');
		expect(text).toContain('systemd');
		expect(text).toContain('restart Orrby');
		expect(text).toContain(help);
		expect(text).not.toContain(m.err_generic());
	});

	it('a server without the reason (1.7.0 and before) is read the same way', async () => {
		vi.spyOn(session, 'login').mockRejectedValue(refusedByOldServer());
		await signIn();
		expect(document.getElementById('login-error')?.textContent?.trim()).toBe(
			m.err_origin_refused({ address: location.origin, help })
		);
	});

	it('a 403 forbidden with another reason is not read as this refusal', async () => {
		vi.spyOn(session, 'login').mockRejectedValue(
			new ApiError(403, 'forbidden', 'No.', { details: { reason: 'something_else' } })
		);
		await signIn();
		expect(document.getElementById('login-error')?.textContent?.trim()).toBe(m.err_generic());
	});

	it('in French, with the formal address', async () => {
		overwriteGetLocale(() => 'fr');
		vi.spyOn(session, 'login').mockRejectedValue(refused());
		await signIn();
		expect(document.getElementById('login-error')?.textContent?.trim()).toBe(
			`Orrby a refusé la connexion\u00a0: l’adresse de cette page (${location.origin}) n’est pas ` +
				'celle que le serveur reçoit, souvent à cause d’un proxy. Réglez ORRBY_BASE_URL sur cette adresse ' +
				'(dans le Compose, dans un docker-compose.override.yml ou dans l’unité systemd), puis redémarrez ' +
				`Orrby. Pour en savoir plus\u00a0: ${help}`
		);
	});

	it('only for 403 forbidden: another failure keeps the general message', async () => {
		vi.spyOn(session, 'login').mockRejectedValue(new ApiError(500, 'internal', 'boom'));
		await signIn();
		expect(document.getElementById('login-error')?.textContent?.trim()).toBe(m.err_generic());
	});

	it('at the code step of a sign-in with two-step verification', async () => {
		vi.spyOn(session, 'login').mockResolvedValue({ token: 't' } as never);
		vi.spyOn(session, 'loginCode').mockRejectedValue(refused());
		await signIn();
		type('login-code', '123456');
		await submit();
		expect(document.getElementById('login-code-error')?.textContent?.trim()).toBe(
			m.err_origin_refused({ address: location.origin, help })
		);
	});
});
