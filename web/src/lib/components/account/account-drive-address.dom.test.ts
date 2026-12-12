import { flushSync, mount, unmount } from 'svelte';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { session } from '#lib/auth/session.svelte.ts';
import { overwriteGetLocale } from '#lib/paraglide/runtime.js';
import type { User } from '#lib/api/types.ts';
import AccountDrive from './AccountDrive.svelte';

/* Account, "Use Orrby as a drive" (#95): the address is the one Orrby is set to. */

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

function show() {
	overwriteGetLocale(() => 'en');
	session.user = { id: 1, username: 'sam' } as unknown as User;
	session.addons = [
		{ id: 'webdav', state: 'added' } as unknown as (typeof session.addons)[number]
	];
	mounted.push(mount(AccountDrive, { target: document.body }));
	flushSync();
}

describe('the WebDAV address', () => {
	it("is the page's own without an address set", () => {
		show();
		expect(document.body.textContent).toContain(`${location.origin}/api/v1/addons/webdav/`);
	});

	it('is the address Orrby is set to when there is one', () => {
		session.baseUrl = 'https://files.example.com';
		show();
		expect(document.body.textContent).toContain(
			'https://files.example.com/api/v1/addons/webdav/'
		);
		expect(document.body.textContent).not.toContain(location.origin);
	});
});
