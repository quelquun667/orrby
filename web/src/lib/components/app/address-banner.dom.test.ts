import { flushSync, mount, unmount } from 'svelte';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { ApiError, createHttpApi } from '#lib/api/client.ts';
import { session } from '#lib/auth/session.svelte.ts';
import { overwriteGetLocale } from '#lib/paraglide/runtime.js';
import AddressBanner from './AddressBanner.svelte';

/* The band of the app when Orrby is set to another address than the page's (#95). */

let mounted: object[] = [];
const band = () => document.querySelector<HTMLElement>('[data-slot="address-banner"]');

function show(baseUrl: string) {
	session.baseUrl = baseUrl;
	mounted.push(mount(AddressBanner, { target: document.body }));
	flushSync();
}

beforeEach(() => overwriteGetLocale(() => 'en'));
afterEach(() => {
	for (const instance of mounted) void unmount(instance);
	mounted = [];
	document.body.innerHTML = '';
	session.baseUrl = '';
	vi.restoreAllMocks();
});

describe('the address banner', () => {
	it('says where to go when the page is at another address, with a link', () => {
		show('https://files.example.com');
		expect(band()!.textContent).toContain('Orrby is set to https://files.example.com');
		expect(band()!.querySelector('a')!.getAttribute('href')).toBe('https://files.example.com');
	});

	it('stays away without an address, and on the address itself', () => {
		show('');
		expect(band()).toBeNull();
		session.baseUrl = location.origin;
		flushSync();
		expect(band()).toBeNull();
	});

	it('shows up when the address changes while the page is open', () => {
		show('');
		session.baseUrl = 'https://files.example.com';
		flushSync();
		expect(band()).not.toBeNull();
	});
});

describe('a change refused for coming from another address (#97)', () => {
	const refused = (reason?: string) =>
		new Response(
			JSON.stringify({
				error: { code: 'forbidden', message: 'refused', ...(reason ? { reason } : {}) }
			}),
			{ status: 403, headers: { 'Content-Type': 'application/json' } }
		);

	it('reads the session again, only for a write refused with the cross-origin reason', async () => {
		const read = vi.spyOn(session, 'refreshAddonsShared').mockResolvedValue(true);
		const api = createHttpApi(async () => refused('cross_origin'));
		await expect(api.setBaseUrl({ baseUrl: '' })).rejects.toBeInstanceOf(ApiError);
		expect(read).toHaveBeenCalledOnce();
		// A read is never a CSRF refusal; another 403 is another refusal.
		await expect(
			createHttpApi(async () => refused('cross_origin')).adminSettings()
		).rejects.toBeInstanceOf(ApiError);
		await expect(
			createHttpApi(async () => refused()).setBaseUrl({ baseUrl: '' })
		).rejects.toBeInstanceOf(ApiError);
		expect(read).toHaveBeenCalledOnce();
	});
});
