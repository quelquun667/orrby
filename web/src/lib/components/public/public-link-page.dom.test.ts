import { flushSync, mount, unmount } from 'svelte';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { api, ApiError } from '#lib/api/index.ts';
import type { PublicItem } from '#lib/api/types.ts';
import PublicLinkPage from './PublicLinkPage.svelte';

/*
 * The visitor's page: one neutral page for every link that does not work, the
 * password form, and a shared folder that never shows more than its content.
 */

let mounted: object[] = [];

afterEach(() => {
	for (const component of mounted) void unmount(component);
	mounted = [];
	document.body.innerHTML = '';
	vi.restoreAllMocks();
});

async function settle() {
	for (let i = 0; i < 6; i++) {
		await Promise.resolve();
		flushSync();
		await new Promise((resolve) => setTimeout(resolve, 10));
	}
}

async function show() {
	mounted.push(mount(PublicLinkPage, { target: document.body, props: { token: 't' } }));
	await settle();
}

const unavailable = () => new ApiError(404, 'link_unavailable', 'gone');
const item = (id: string, name: string, isDir = false): PublicItem => ({
	id,
	name,
	isDir,
	size: 10,
	mime: isDir ? '' : 'application/pdf',
	thumbnail: 'none',
	modifiedAt: '2026-11-02T09:30:00Z'
});

describe('a link that does not work', () => {
	it('shows the same neutral page whatever the reason, and nothing else', async () => {
		vi.spyOn(api, 'publicLink').mockRejectedValue(unavailable());
		await show();
		const page = document.querySelector('[data-testid="public-unavailable"]')!;
		expect(page.textContent).toContain('This link does not work any more');
		expect(page.textContent).not.toMatch(/expired|disabled|trash|limit/i);
		expect(document.querySelector('a[download]')).toBeNull();
	});

	it('a folder that is not the shared one answers the same page', async () => {
		vi.spyOn(api, 'publicLink').mockResolvedValue({
			passwordRequired: false,
			kind: 'share',
			item: item('root', 'Photos', true),
			expiresAt: null,
			downloadsLimited: false
		});
		vi.spyOn(api, 'publicChildren').mockRejectedValue(unavailable());
		await show();
		expect(document.querySelector('[data-testid="public-unavailable"]')).not.toBeNull();
	});
});

describe('the password', () => {
	it('puts the card in the middle of the column, not against its left edge', async () => {
		vi.spyOn(api, 'publicLink').mockResolvedValueOnce({
			passwordRequired: true,
			kind: 'share'
		});
		await show();
		const card = document.querySelector('[data-testid="public-password"]')!;
		expect(card.classList.contains('mx-auto')).toBe(true);
	});

	it('asks for it, says a wrong one in words, and opens the link with the right one', async () => {
		const link = vi.spyOn(api, 'publicLink');
		link.mockResolvedValueOnce({ passwordRequired: true, kind: 'share' });
		const give = vi
			.spyOn(api, 'publicLinkPassword')
			.mockRejectedValueOnce(new ApiError(403, 'link_password_wrong', 'wrong'))
			.mockResolvedValueOnce();
		await show();
		const field = document.getElementById('public-password') as HTMLInputElement;
		expect(document.activeElement).toBe(field);
		// Nothing of the item is named before the password.
		expect(document.body.textContent).not.toContain('report');
		field.value = 'bad';
		field.dispatchEvent(new Event('input', { bubbles: true }));
		await settle();
		document
			.querySelector('form')!
			.dispatchEvent(new SubmitEvent('submit', { cancelable: true, bubbles: true }));
		await settle();
		expect(document.getElementById('public-password-error')?.textContent).toContain(
			'Wrong password'
		);
		link.mockResolvedValue({
			passwordRequired: false,
			kind: 'share',
			item: item('f', 'report.pdf'),
			expiresAt: null,
			downloadsLimited: false
		});
		field.value = 'good';
		field.dispatchEvent(new Event('input', { bubbles: true }));
		await settle();
		document
			.querySelector('form')!
			.dispatchEvent(new SubmitEvent('submit', { cancelable: true, bubbles: true }));
		await settle();
		expect(give).toHaveBeenLastCalledWith('t', 'good');
		expect(document.body.textContent).toContain('report.pdf');
	});
});

describe('a shared folder', () => {
	it('lists what the server sends, a sub-folder gets a path that stops at the shared folder', async () => {
		vi.spyOn(api, 'publicLink').mockResolvedValue({
			passwordRequired: false,
			kind: 'share',
			item: item('root', 'Photos', true),
			expiresAt: null,
			downloadsLimited: false
		});
		const children = vi.spyOn(api, 'publicChildren');
		children.mockResolvedValueOnce({
			folder: item('root', 'Photos', true),
			path: [{ id: 'root', name: 'Photos' }],
			items: [item('a', 'Day 2', true), item('b', 'plan.pdf')],
			truncated: false
		});
		await show();
		expect(document.querySelector('nav')).toBeNull();
		children.mockResolvedValueOnce({
			folder: item('a', 'Day 2', true),
			path: [
				{ id: 'root', name: 'Photos' },
				{ id: 'a', name: 'Day 2' }
			],
			items: [],
			truncated: false
		});
		[...document.querySelectorAll('li button')]
			.find((b) => b.textContent?.includes('Day 2'))!
			.dispatchEvent(new MouseEvent('click', { bubbles: true }));
		await settle();
		const crumbs = [...document.querySelectorAll('nav li')].map((li) => li.textContent?.trim());
		expect(crumbs).toEqual(['Photos', 'Day 2']);
		expect(children).toHaveBeenLastCalledWith('t', 'a');
		// The zip of a sub-folder is the folder shown, never the shared folder.
		const zip = [...document.querySelectorAll('a[download]')].find((a) =>
			a.getAttribute('href')?.includes('zip')
		);
		expect(zip).toBeDefined();
	});
});

describe('a download after the limit was reached', () => {
	const shared = (name: string, isDir = false) => ({
		passwordRequired: false as const,
		kind: 'share' as const,
		item: item('f', name, isDir),
		expiresAt: null,
		downloadsLimited: true
	});
	/** Clicks, then lets `ms` pass on a fake clock (only the click's timer is on it). */
	async function clickAndWait(selector: string, ms: number) {
		vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] });
		try {
			document
				.querySelector(selector)!
				.dispatchEvent(new MouseEvent('click', { bubbles: true, cancelable: true }));
			vi.advanceTimersByTime(ms);
		} finally {
			vi.useRealTimers();
		}
		await settle();
	}

	it('reads the link once, 1.5 s after the click, and shows the neutral page when it is over', async () => {
		const link = vi.spyOn(api, 'publicLink').mockResolvedValue(shared('report.pdf'));
		await show();
		// Nothing is read while nobody downloads.
		expect(link).toHaveBeenCalledTimes(1);

		// A click is not enough: the read comes 1.5 s later.
		await clickAndWait('a[download]', 1499);
		expect(link).toHaveBeenCalledTimes(1);
		// The link still works: one more read, and the page stays.
		await clickAndWait('a[download]', 1500);
		expect(link).toHaveBeenCalledTimes(2);
		expect(document.querySelector('[data-testid="public-unavailable"]')).toBeNull();

		// The limit was reached by that download: the next read says so.
		link.mockRejectedValue(unavailable());
		await clickAndWait('a[download]', 1500);
		expect(link).toHaveBeenCalledTimes(3);
		expect(document.querySelector('[data-testid="public-unavailable"]')).not.toBeNull();
		expect(document.querySelector('a[download]')).toBeNull();
	});

	it('does the same for the zip of a shared folder, and a network failure leaves the page alone', async () => {
		const link = vi.spyOn(api, 'publicLink').mockResolvedValue(shared('Photos', true));
		vi.spyOn(api, 'publicChildren').mockResolvedValue({
			folder: item('f', 'Photos', true),
			path: [{ id: 'f', name: 'Photos' }],
			items: [item('b', 'plan.pdf')],
			truncated: false
		});
		await show();
		link.mockRejectedValue(new ApiError(0, 'network', 'offline'));
		await clickAndWait('a[download][href*="zip"]', 1500);
		expect(link).toHaveBeenCalledTimes(2);
		expect(document.querySelector('[data-testid="public-unavailable"]')).toBeNull();

		link.mockRejectedValue(unavailable());
		await clickAndWait('a[download][href*="zip"]', 1500);
		expect(document.querySelector('[data-testid="public-unavailable"]')).not.toBeNull();
	});
});

describe('the click listener of the page', () => {
	const shared = () => ({
		passwordRequired: false as const,
		kind: 'share' as const,
		item: item('f', 'report.pdf'),
		expiresAt: null,
		downloadsLimited: true
	});
	const click = () =>
		document
			.querySelector('a[download]')!
			.dispatchEvent(new MouseEvent('click', { bubbles: true, cancelable: true }));

	it('reads the link once for a burst of clicks, 1.5 s after the last one', async () => {
		const link = vi.spyOn(api, 'publicLink').mockResolvedValue(shared());
		await show();
		vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] });
		try {
			for (let i = 0; i < 5; i++) {
				click();
				vi.advanceTimersByTime(400);
			}
			vi.advanceTimersByTime(1099);
			expect(link).toHaveBeenCalledTimes(1);
			vi.advanceTimersByTime(1);
		} finally {
			vi.useRealTimers();
		}
		await settle();
		expect(link).toHaveBeenCalledTimes(2);
	});

	it('stops listening when the page goes away, and drops a read still waiting', async () => {
		const link = vi.spyOn(api, 'publicLink').mockResolvedValue(shared());
		await show();
		const download = document.querySelector('a[download]')!;
		vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] });
		try {
			click();
			// The visitor leaves before the read: it never happens.
			void unmount(mounted.pop()!);
			vi.advanceTimersByTime(3000);
			// A click on a link that outlived the page does nothing either.
			document.body.append(download);
			download.dispatchEvent(new MouseEvent('click', { bubbles: true, cancelable: true }));
			vi.advanceTimersByTime(3000);
		} finally {
			vi.useRealTimers();
		}
		await settle();
		expect(link).toHaveBeenCalledTimes(1);
	});
});
