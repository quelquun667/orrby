import { flushSync, mount, unmount } from 'svelte';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { api } from '#lib/api/index.ts';
import { ApiError } from '#lib/api/client.ts';
import type { AdminSettings } from '#lib/api/types.ts';
import { session } from '#lib/auth/session.svelte.ts';
import { pending } from '#lib/forms/pending.svelte.ts';
import * as m from '#lib/paraglide/messages.js';
import { overwriteGetLocale } from '#lib/paraglide/runtime.js';
import SaveBar from '#lib/forms/SaveBar.svelte';
import SecurityAddress from './SecurityAddress.svelte';

/*
 * Administration > Security, "Orrby's address" (#95): a draft until "Save",
 * a confirmation that warns, the field read-only when ORRBY_BASE_URL is set.
 */

let mounted: object[] = [];
let setBaseUrl: ReturnType<typeof vi.spyOn>;

const free: AdminSettings = {
	homeDiskForQuotaUsers: false,
	baseUrl: '',
	baseUrlSaved: '',
	baseUrlFromEnv: false
};

async function settle() {
	for (let i = 0; i < 6; i++) {
		await Promise.resolve();
		flushSync();
		await new Promise((resolve) => setTimeout(resolve, 5));
	}
}

async function show(settings: AdminSettings = free) {
	vi.spyOn(api, 'adminSettings').mockResolvedValue(settings);
	mounted.push(mount(SecurityAddress, { target: document.body }));
	await settle();
}

const field = () => document.querySelector<HTMLInputElement>('#address-field')!;
const button = (label: string) =>
	[...document.querySelectorAll('button')].find((b) => b.textContent?.trim() === label);
const dialog = () => document.querySelector<HTMLElement>('[data-slot="address-confirm"]');
const warnings = (root: ParentNode = document) =>
	[...root.querySelectorAll('[data-address-warning]')].map((n) =>
		n.getAttribute('data-address-warning')
	);

function type(value: string) {
	field().value = value;
	field().dispatchEvent(new Event('input', { bubbles: true }));
	flushSync();
}

beforeEach(() => {
	overwriteGetLocale(() => 'en');
	session.addons = [];
	setBaseUrl = vi.spyOn(api, 'setBaseUrl').mockImplementation(async ({ baseUrl }) => ({
		baseUrl,
		baseUrlSaved: baseUrl,
		baseUrlFromEnv: false
	}));
	vi.spyOn(api, 'me').mockRejectedValue(new Error('unused'));
});

afterEach(() => {
	for (const instance of mounted) void unmount(instance);
	mounted = [];
	pending.settleWaiting(false);
	pending.discard();
	document.body.innerHTML = '';
	vi.restoreAllMocks();
});

describe('the field', () => {
	it('is empty without an address, with a button that puts this page in it', async () => {
		await show();
		expect(field().value).toBe('');
		expect(field().readOnly).toBe(false);
		button('Use this page’s address')!.click();
		flushSync();
		expect(field().value).toBe(location.origin);
		expect(pending.count).toBe(1);
	});

	it('shows the saved address, and nothing is pending', async () => {
		await show({
			...free,
			baseUrl: 'https://files.example.com',
			baseUrlSaved: 'https://files.example.com'
		});
		expect(field().value).toBe('https://files.example.com');
		expect(button('Use this page’s address')).toBeUndefined();
		expect(pending.count).toBe(0);
	});

	it('W7: is read-only when ORRBY_BASE_URL is set, says so, and names the saved address', async () => {
		await show({
			...free,
			baseUrl: 'https://files.example.com',
			baseUrlSaved: 'https://drive.example.org',
			baseUrlFromEnv: true
		});
		expect(field().readOnly).toBe(true);
		expect(field().value).toBe('https://files.example.com');
		expect(document.querySelector('[data-address-env]')!.textContent).toContain(
			'ORRBY_BASE_URL'
		);
		expect(document.querySelector('[data-address-env-saved]')!.textContent).toContain(
			'https://drive.example.org'
		);
		expect(button('Use this page’s address')).toBeUndefined();
		expect(pending.count).toBe(0);
	});

	it('warns under the field that over http Orrby cannot be installed as an app', async () => {
		await show();
		type('http://192.168.1.5:8080');
		expect(warnings()).toEqual(['http_features']);
		// Copying works over http since the Copy buttons fix: only the app is left.
		const text = document.querySelector('[data-address-warning="http_features"]')!.textContent;
		expect(text).toContain('installed as an app');
		expect(text).not.toContain('clipboard');
		type('https://files.example.com');
		expect(warnings()).toEqual([]);
	});
});

describe('Save', () => {
	it('W9: a typed address is a pending change, so leaving asks first', async () => {
		await show();
		type('https://files.example.com');
		expect(pending.count).toBe(1);
		const leave = vi.fn();
		pending.askBeforeLeaving(leave);
		expect(pending.waiting).not.toBeNull();
		expect(leave).not.toHaveBeenCalled();
		pending.discard();
		flushSync();
		expect(field().value).toBe('');
		expect(pending.count).toBe(0);
	});

	it('W6: opens the confirmation, with the page-not-there warning and "Save anyway", and sends the address once confirmed', async () => {
		await show();
		type('https://files.example.com/');
		const saving = pending.save();
		await settle();
		expect(setBaseUrl).not.toHaveBeenCalled();
		expect(dialog()).not.toBeNull();
		expect(warnings(dialog()!)).toEqual(['other_page', 'https_from_http']);
		expect(dialog()!.textContent).toContain('orrby admin reset-address');
		expect(dialog()!.textContent).toContain('docker exec orrby orrby admin reset-address');
		// A command breaks at its spaces only (or scrolls), never inside a word.
		for (const code of dialog()!.querySelectorAll('[data-address-command]')) {
			expect(code.className).not.toMatch(/break-all|break-words/);
		}
		button('Save anyway')!.click();
		await saving;
		await settle();
		expect(setBaseUrl).toHaveBeenCalledExactlyOnceWith({
			baseUrl: 'https://files.example.com'
		});
		expect(pending.count).toBe(0);
		expect(field().value).toBe('https://files.example.com');
	});

	it('A1: sends the address the way the server keeps it, and the window shows that one', async () => {
		await show();
		type('https://files.example.com:0443/');
		const saving = pending.save();
		await settle();
		expect(dialog()!.textContent).toContain('https://files.example.com');
		expect(dialog()!.textContent).not.toContain(':0443');
		[...dialog()!.querySelectorAll('button')]
			.find((b) => ['Save', 'Save anyway'].includes(b.textContent?.trim() ?? ''))!
			.click();
		await saving;
		expect(setBaseUrl).toHaveBeenCalledExactlyOnceWith({
			baseUrl: 'https://files.example.com'
		});
	});

	it('C6: after "Save" the focus is on the field of the address, not on the page', async () => {
		await show();
		type('https://files.example.com');
		const saving = pending.save();
		await settle();
		const confirm = [...dialog()!.querySelectorAll('button')].find(
			(b) => b.textContent?.trim() === 'Save' || b.textContent?.trim() === 'Save anyway'
		)!;
		confirm.click();
		await saving;
		await settle();
		expect(pending.count).toBe(0);
		expect(document.activeElement).toBe(field());
	});

	it('shows no wheel on the bar while the confirmation window waits, only while the server is called', async () => {
		await show();
		mounted.push(mount(SaveBar, { target: document.body }));
		type('https://files.example.com');
		const wheel = () =>
			[...document.querySelectorAll('[data-slot="save-bar"] button')].some((b) =>
				b.textContent?.includes(m.state_loading())
			);
		let release: () => void = () => {};
		setBaseUrl.mockImplementation(
			({ baseUrl }: { baseUrl: string }) =>
				new Promise((resolve) => {
					release = () =>
						resolve({ baseUrl, baseUrlSaved: baseUrl, baseUrlFromEnv: false });
				})
		);
		const saving = pending.save();
		await settle();
		expect(dialog()).not.toBeNull();
		expect(pending.saving).toBe(true);
		expect(pending.askingPerson).toBe(true);
		expect(wheel()).toBe(false);
		[...dialog()!.querySelectorAll('button')]
			.find((b) => ['Save', 'Save anyway'].includes(b.textContent?.trim() ?? ''))!
			.click();
		await settle();
		expect(pending.askingPerson).toBe(false);
		expect(pending.saving).toBe(true);
		expect(wheel()).toBe(true);
		release();
		await saving;
		expect(pending.saving).toBe(false);
	});

	it('shows each reset command as a block on the whole width, above its Copy button', async () => {
		await show();
		type('https://files.example.com');
		void pending.save();
		await settle();
		const blocks = [...dialog()!.querySelectorAll('[data-command-block]')];
		expect(blocks).toHaveLength(2);
		for (const block of blocks) {
			const code = block.querySelector('code')!;
			expect(code.className).toMatch(/\bw-full\b/);
			expect(code.className).toMatch(/\bwhitespace-nowrap\b/);
			expect(code.className).toMatch(/\boverflow-x-auto\b/);
			expect(code.className).not.toMatch(/break-all|break-words/);
			expect(block.firstElementChild).toBe(code);
			expect(block.querySelector('button')!.textContent).toContain('Copy');
		}
	});

	it('asks nothing special when the page is at the address, and a plain "Save" confirms', async () => {
		await show();
		type(location.origin);
		const saving = pending.save();
		await settle();
		expect(warnings(dialog()!)).toEqual(
			location.protocol === 'http:' ? [] : ['https_from_http']
		);
		expect(button('Save anyway')).toBeUndefined();
		const confirm = [...dialog()!.querySelectorAll('button')].find(
			(b) => b.textContent?.trim() === 'Save'
		)!;
		confirm.click();
		await saving;
		expect(setBaseUrl).toHaveBeenCalledOnce();
	});

	it('keeps the change pending and sends nothing when the confirmation is cancelled', async () => {
		await show();
		type('https://files.example.com');
		const saving = pending.save();
		await settle();
		button('Cancel')!.click();
		await saving;
		await settle();
		expect(setBaseUrl).not.toHaveBeenCalled();
		expect(pending.count).toBe(1);
		expect(field().value).toBe('https://files.example.com');
	});

	it('clearing the address says that any address is accepted again', async () => {
		await show({
			...free,
			baseUrl: 'https://files.example.com',
			baseUrlSaved: 'https://files.example.com'
		});
		type('');
		const saving = pending.save();
		await settle();
		expect(dialog()!.textContent).toContain('Orrby will accept any address again.');
		expect(warnings(dialog()!)).toEqual(['leaving_https']);
		const confirm = [...dialog()!.querySelectorAll('button')].find(
			(b) => b.textContent?.trim() === 'Save'
		)!;
		confirm.click();
		await saving;
		expect(setBaseUrl).toHaveBeenCalledExactlyOnceWith({ baseUrl: '' });
	});

	it('tells, for the single sign-on component, where the provider must send people back', async () => {
		session.addons = [
			{ id: 'sso', state: 'added' } as unknown as (typeof session.addons)[number]
		];
		await show();
		type('https://files.example.com');
		void pending.save();
		await settle();
		expect(warnings(dialog()!)).toContain('sso_redirect');
		expect(dialog()!.textContent).toContain(
			'https://files.example.com/api/v1/auth/sso/callback'
		);
	});

	it('refuses a path before asking anything, without calling the server', async () => {
		await show();
		type('https://files.example.com/orrby');
		await expect(pending.save()).rejects.toThrow('invalid');
		await settle();
		expect(dialog()).toBeNull();
		expect(setBaseUrl).not.toHaveBeenCalled();
		expect(document.querySelector('#address-field-error')).not.toBeNull();
		expect(pending.count).toBe(1);
	});

	it('shows the error of the server under the field and keeps the change pending', async () => {
		setBaseUrl.mockRejectedValueOnce(
			new ApiError(422, 'validation', 'bad', { fields: { baseUrl: 'invalid' } })
		);
		await show();
		type('https://files.example.com');
		const saving = pending.save().catch((e: unknown) => e);
		await settle();
		button('Save anyway')!.click();
		await saving;
		await settle();
		expect(document.querySelector('#address-field-error')).not.toBeNull();
		expect(pending.count).toBe(1);
	});
});
