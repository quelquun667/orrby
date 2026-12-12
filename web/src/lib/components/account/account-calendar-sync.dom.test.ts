import { flushSync, mount, unmount } from 'svelte';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { session } from '#lib/auth/session.svelte.ts';
import { overwriteGetLocale } from '#lib/paraglide/runtime.js';
import type { User } from '#lib/api/types.ts';
import AccountCalendarSync from './AccountCalendarSync.svelte';

/* Account, "Sync your calendar" (#68): shown while CalDAV and one of its two sources run. */

let mounted: object[] = [];
afterEach(() => {
	for (const c of mounted) void unmount(c);
	mounted = [];
	document.body.innerHTML = '';
	session.addons = [];
	session.user = null;
	session.baseUrl = '';
	overwriteGetLocale(() => 'en');
	vi.restoreAllMocks();
});

const running = (...ids: string[]) =>
	ids.map((id) => ({ id, state: 'added' }) as unknown as (typeof session.addons)[number]);

async function show(ids: string[], language: 'en' | 'fr' = 'en') {
	overwriteGetLocale(() => language);
	session.user = { id: 1, username: 'sam' } as unknown as User;
	session.addons = running(...ids);
	mounted.push(mount(AccountCalendarSync, { target: document.body }));
	await Promise.resolve();
	flushSync();
}
const block = () => document.querySelector<HTMLElement>('[data-slot="calendar-sync"]');

describe('the block', () => {
	it('shows when CalDAV runs with the Calendar, or with the Reminders', async () => {
		await show(['caldav', 'calendar']);
		expect(block()).not.toBeNull();
		for (const c of mounted) void unmount(c);
		mounted = [];
		document.body.innerHTML = '';
		await show(['caldav', 'reminders']);
		expect(block()).not.toBeNull();
	});

	it('stays away without CalDAV, or with CalDAV and neither source', async () => {
		await show(['calendar', 'reminders']);
		expect(block()).toBeNull();
		for (const c of mounted) void unmount(c);
		mounted = [];
		await show(['caldav', 'webdav']);
		expect(block()).toBeNull();
	});

	it('gives the address, the user name, the tokens and the address of each kind of device', async () => {
		await show(['caldav', 'calendar']);
		const text = block()!.textContent!;
		expect(text).toContain('Sync your calendar');
		expect(text).toContain(`${location.origin}/api/v1/addons/caldav/`);
		expect(text).toContain('sam');
		expect(text).toContain('A personal API token');
		expect(block()!.querySelector<HTMLAnchorElement>('a')!.getAttribute('href')).toBe(
			'#tokens-title'
		);
		expect(text).toContain(`server: ${location.host}`);
		expect(text).toContain('DAVx⁵');
		expect(text).toContain('Thunderbird');
		expect(text).toContain('A read-only token gives a read-only calendar.');
	});

	it('speaks French, and says that Apple wants https only on an http page', async () => {
		await show(['caldav', 'calendar'], 'fr');
		expect(block()!.textContent).toContain('Synchroniser votre agenda');
		expect(block()!.textContent).toContain('Un jeton d’API personnel');
		expect(block()!.textContent).toContain(
			location.protocol === 'http:' ? 'adresse en https' : 'Réglages > Calendrier'
		);
		expect(location.protocol === 'http:').toBe(
			block()!.textContent!.includes('adresse en https')
		);
	});
});

describe("Orrby's address in effect (#95)", () => {
	it('W8: gives the address Orrby is set to, not the one the page was opened with', async () => {
		session.baseUrl = 'https://files.example.com';
		await show(['caldav', 'calendar']);
		const text = block()!.textContent!;
		expect(text).toContain('https://files.example.com/api/v1/addons/caldav/');
		expect(text).toContain('server: files.example.com');
		expect(text).not.toContain(location.origin);
		// The note about Apple's https follows the address, not the page.
		expect(text.includes('Apple')).toBe(false);
	});
});

describe("Orrby's address in effect (#95)", () => {
	it('W8: gives the address Orrby is set to, not the one the page was opened with', async () => {
		session.baseUrl = 'https://files.example.com';
		await show(['caldav', 'calendar']);
		const text = block()!.textContent!;
		expect(text).toContain('https://files.example.com/api/v1/addons/caldav/');
		expect(text).toContain('server: files.example.com');
		expect(text).not.toContain(location.origin);
		// The note about Apple's https follows the address, not the page.
		expect(text).not.toContain('Apple devices ask for an https address.');
	});
});
