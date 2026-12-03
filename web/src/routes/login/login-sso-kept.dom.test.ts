import { flushSync, mount, unmount } from 'svelte';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { api, ApiError } from '#lib/api/index.ts';
import * as m from '#lib/paraglide/messages.js';
import { overwriteGetLocale } from '#lib/paraglide/runtime.js';
import Page from './+page.svelte';

const pageState = vi.hoisted(() => ({ url: new URL('http://localhost/login') }));
vi.mock('$app/navigation', () => ({ goto: vi.fn() }));
vi.mock('$app/paths', () => ({ resolve: (path: string) => path }));
vi.mock('$app/state', () => ({ page: pageState }));

let instance: object | null = null;
async function settle() {
	for (let i = 0; i < 6; i++) {
		await Promise.resolve();
		flushSync();
		await new Promise((r) => setTimeout(r, 10));
	}
}
async function open(info: unknown) {
	vi.spyOn(api.directory, 'ssoInfo').mockImplementation(() =>
		info instanceof Error ? Promise.reject(info) : Promise.resolve(info as never)
	);
	instance = mount(Page, { target: document.body });
	await settle();
}
async function close() {
	if (instance) void unmount(instance);
	instance = null;
	document.body.innerHTML = '';
	vi.restoreAllMocks();
}
afterEach(async () => {
	localStorage.removeItem('orrby.sso');
	await close();
	overwriteGetLocale(() => 'en');
});
const btn = () => document.querySelector<HTMLButtonElement>('[data-sso-button]');

// What the sign-in page keeps of GET /auth/sso (orrby.sso in localStorage),
// and what it makes of a kept value someone tampered with: never a button
// that should not be there, never markup.
describe('the SSO answer kept by the sign-in page', () => {
	it('a 200 that says closed hides the button and updates the kept answer', async () => {
		await open({ enabled: true, label: 'Entra ID' });
		await close();
		await open({ enabled: false, label: '' });
		expect(btn()).toBeNull();
		expect(JSON.parse(localStorage.getItem('orrby.sso')!)).toEqual({
			enabled: false,
			label: ''
		});
		await close();
		await open(new ApiError(429, 'rate_limited', 'x'));
		expect(btn()).toBeNull();
		await close();
		await open(new TypeError('net'));
		expect(btn()).toBeNull();
	});
	it('a 404 hides the button and forgets an open answer kept before', async () => {
		localStorage.setItem('orrby.sso', JSON.stringify({ enabled: true, label: 'X' }));
		await open(new ApiError(404, 'not_found', 'x'));
		expect(btn()).toBeNull();
		expect(JSON.parse(localStorage.getItem('orrby.sso')!)).toEqual({
			enabled: false,
			label: ''
		});
		await close();
		// The SSO component removed, then a 429: the old button does not come back.
		await open(new ApiError(429, 'rate_limited', 'x'));
		expect(btn()).toBeNull();
	});
	for (const [name, raw] of [
		['invalid json', '{not json'],
		['null', 'null'],
		['array', '[1,2]'],
		['string enabled', '{"enabled":"false","label":"A"}'],
		['number', '42'],
		['label number', '{"enabled":true,"label":123}'],
		['label object', '{"enabled":true,"label":{"a":1}}'],
		['proto', '{"__proto__":{"enabled":false},"enabled":true,"label":"P"}']
	] as const) {
		it('a tampered value is read safely: ' + name, async () => {
			localStorage.setItem('orrby.sso', raw);
			await open(new ApiError(429, 'rate_limited', 'x'));
			expect(btn()).not.toBeNull();
			expect(btn()!.textContent).not.toContain('[object');
			expect(document.querySelectorAll('img,script,b').length).toBe(0);
		});
	}
	it('"false" as a string is unreadable, not a provider name: the default text', async () => {
		localStorage.setItem('orrby.sso', '{"enabled":"false","label":"A"}');
		await open(new ApiError(429, 'rate_limited', 'x'));
		expect(btn()!.textContent!.trim()).toBe(m.login_sso_default());
	});
	it('markup in a kept name is text', async () => {
		localStorage.setItem(
			'orrby.sso',
			JSON.stringify({ enabled: true, label: '<img src=x onerror=alert(1)>' })
		);
		await open(new ApiError(503, 'unknown', 'x'));
		expect(document.querySelector('[data-sso-button] img')).toBeNull();
		expect(btn()!.textContent).toContain('<img src=x');
	});
	it('a kept name longer than the server allows (40) is unreadable: the default text', async () => {
		localStorage.setItem('orrby.sso', JSON.stringify({ enabled: true, label: 'A'.repeat(41) }));
		await open(new ApiError(503, 'unknown', 'x'));
		expect(btn()!.textContent!.trim()).toBe(m.login_sso_default());
	});
	it('a storage that throws on read gives the default text', async () => {
		vi.spyOn(Storage.prototype, 'getItem').mockImplementation(() => {
			throw new DOMException('denied', 'SecurityError');
		});
		await open(new ApiError(429, 'rate_limited', 'x'));
		expect(btn()!.textContent!.trim()).toBe(m.login_sso_default());
	});
});
