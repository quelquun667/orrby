import { flushSync, mount, unmount } from 'svelte';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { ApiError } from '#lib/api/index.ts';
import { session } from '#lib/auth/session.svelte.ts';
import { overwriteGetLocale } from '#lib/paraglide/runtime.js';
import Page from './+page.svelte';

vi.mock('$app/navigation', () => ({ goto: vi.fn() }));
vi.mock('$app/paths', () => ({ resolve: (path: string) => path }));
vi.mock('$app/state', () => ({ page: { url: new URL('http://localhost/login') } }));

/*
 * The 429 `rate_limited` of a sign-in also answers a person who never failed
 * (successful sign-ins are limited too): its message must not say "failed".
 */

let mounted: object[] = [];

afterEach(() => {
	for (const instance of mounted) void unmount(instance);
	mounted = [];
	document.body.innerHTML = '';
	vi.restoreAllMocks();
	overwriteGetLocale(() => 'en');
});

/** Mounts the page and submits a sign-in that the server answers with a 429. */
async function limited(retryAfter: number) {
	vi.spyOn(session, 'login').mockRejectedValue(
		new ApiError(429, 'rate_limited', 'slow down', { retryAfter })
	);
	mounted.push(mount(Page, { target: document.body }));
	await settle();
	type('login-username', 'alex');
	type('login-password', 'right-password');
	document
		.querySelector('form')!
		.dispatchEvent(new SubmitEvent('submit', { cancelable: true, bubbles: true }));
	await settle();
	return document.getElementById('login-error')!;
}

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

describe('the sign-in page, when the server limits it', () => {
	it('says the sign-ins were too many, not that they failed, and names the wait', async () => {
		vi.spyOn(session, 'login').mockRejectedValue(
			new ApiError(429, 'rate_limited', 'slow down', { retryAfter: 872 })
		);
		mounted.push(mount(Page, { target: document.body }));
		await settle();
		type('login-username', 'alex');
		type('login-password', 'right-password');
		document
			.querySelector('form')!
			.dispatchEvent(new SubmitEvent('submit', { cancelable: true, bubbles: true }));
		await settle();
		const alert = document.getElementById('login-error')!;
		expect(alert.textContent).toContain(
			'Too many sign-in attempts. Wait a moment before trying again.'
		);
		expect(alert.textContent).not.toMatch(/fail|wrong/i);
		// The button still counts the wait down.
		expect(document.querySelector('button[type="submit"]')!.textContent).toMatch(
			/Try again in 14 min/
		);
	});

	it('says it in French, the button counting the seconds under a minute', async () => {
		overwriteGetLocale(() => 'fr');
		const alert = await limited(24);
		expect(alert.textContent).toContain(
			'Trop de tentatives de connexion. Patientez un moment avant de réessayer.'
		);
		expect(document.querySelector('button[type="submit"]')!.textContent).toMatch(
			/Réessayez dans (23|24) s/
		);
	});

	it('writes the message once: the countdown of the button does not touch the alert', async () => {
		const alert = await limited(872);
		const changes: MutationRecord[] = [];
		const watcher = new MutationObserver((records) => changes.push(...records));
		watcher.observe(alert, {
			subtree: true,
			childList: true,
			characterData: true,
			attributes: true
		});
		const button = document.querySelector('button[type="submit"]')!;
		const before = button.textContent;
		await new Promise((resolve) => setTimeout(resolve, 1400));
		flushSync();
		watcher.disconnect();
		// The button moved on (it counts down)...
		expect(button.textContent).not.toBe(before);
		// ...the alert, which a screen reader reads at once, did not.
		expect(changes).toEqual([]);
		expect(alert.getAttribute('role')).toBe('alert');
	});
});
