import { flushSync, mount, unmount } from 'svelte';
import { afterEach, beforeEach, describe, expect, it } from 'vitest';
import { page } from '$app/state';
import type { User } from '#lib/api/types.ts';
import { reopenPasswordNotice } from '#lib/auth/password-notice.ts';
import { session } from '#lib/auth/session.svelte.ts';
import * as m from '#lib/paraglide/messages.js';
import PasswordNotice from './PasswordNotice.svelte';

/* The notice about a password that no longer follows the rules shows on every page of the app but Account. */

let mounted: object[] = [];

function person(asked: boolean): User {
	return {
		id: 1,
		username: 'sam',
		isAdmin: false,
		source: 'local',
		passwordChangeAsked: asked
	} as unknown as User;
}

function open(asked: boolean, route: typeof page.route.id = '/(app)/files/[id]') {
	page.route.id = route;
	session.user = person(asked);
	mounted.push(mount(PasswordNotice, { target: document.body }));
	flushSync();
}

const notice = () => document.querySelector('[data-password-notice]');

beforeEach(() => reopenPasswordNotice());

afterEach(() => {
	for (const component of mounted) void unmount(component);
	mounted = [];
	document.body.innerHTML = '';
	session.user = null;
	reopenPasswordNotice();
});

describe('the password notice', () => {
	it('shows when the server asks for a new password, with a link to Account', () => {
		open(true);
		expect(notice()?.textContent).toContain(m.password_notice_text());
		const link = notice()?.querySelector('a');
		expect(link?.textContent?.trim()).toBe(m.password_notice_change());
		expect(link?.getAttribute('href')).toMatch(/\/account#account-password-title$/);
		expect(document.querySelector('[role="status"]')).not.toBeNull();
	});

	it('is absent when nothing is asked', () => {
		open(false);
		expect(notice()).toBeNull();
	});

	it('is absent on the Account page, which has its own notice', () => {
		open(true, '/(app)/account');
		expect(notice()).toBeNull();
	});

	it('stays closed once closed, also for a new page of the same tab', () => {
		open(true);
		(notice()?.querySelector('button') as HTMLButtonElement).click();
		flushSync();
		expect(notice()).toBeNull();
		for (const component of mounted) void unmount(component);
		mounted = [];
		open(true);
		expect(notice()).toBeNull();
	});

	it('comes back after a new sign-in', () => {
		open(true);
		(notice()?.querySelector('button') as HTMLButtonElement).click();
		flushSync();
		reopenPasswordNotice();
		for (const component of mounted) void unmount(component);
		mounted = [];
		open(true);
		expect(notice()).not.toBeNull();
	});

	it('goes away once the password is changed', () => {
		open(true);
		expect(notice()).not.toBeNull();
		// What AccountPassword does after a successful change.
		session.user = { ...(session.user as User), passwordChangeAsked: false };
		flushSync();
		expect(notice()).toBeNull();
	});
});
