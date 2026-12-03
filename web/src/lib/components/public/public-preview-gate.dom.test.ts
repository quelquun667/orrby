import { flushSync, mount, unmount } from 'svelte';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { api } from '#lib/api/index.ts';
import type { PublicItem } from '#lib/api/types.ts';
import PublicLinkPage from './PublicLinkPage.svelte';

/*
 * The page of a shared file whose link has a limit of downloads: opening it
 * must not count a download by itself (the preview does), so the preview
 * waits behind a button that says so.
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

const picture: PublicItem = {
	id: 'pic',
	name: 'beach.jpg',
	isDir: false,
	size: 10,
	mime: 'image/jpeg',
	thumbnail: 'ready',
	modifiedAt: '2026-11-02T09:30:00Z'
};
const srcs = () => [...document.querySelectorAll('img')].map((img) => img.getAttribute('src'));
const link = (downloadsLimited: boolean) =>
	({
		passwordRequired: false,
		kind: 'share',
		item: picture,
		expiresAt: null,
		downloadsLimited
	}) as const;

describe('a shared file with a limit of downloads', () => {
	it('does not fetch the preview by itself: the thumbnail, and a button that says it counts', async () => {
		vi.spyOn(api, 'publicLink').mockResolvedValue(link(true));
		await show();
		expect(srcs().some((src) => src?.includes('/content'))).toBe(false);
		expect(srcs().some((src) => src?.includes('/thumbnail'))).toBe(true);
		const gate = document.querySelector('[data-testid="public-preview-gate"]')!;
		expect(gate.textContent).toContain('counts as one download');
		const showButton = [...gate.querySelectorAll('button')].find((b) =>
			b.textContent?.includes('Show the preview')
		)!;
		expect(showButton.getAttribute('type')).toBe('button');
		showButton.dispatchEvent(new MouseEvent('click', { bubbles: true }));
		await settle();
		expect(srcs().some((src) => src?.includes('/content'))).toBe(true);
		expect(document.querySelector('[data-testid="public-preview-gate"]')).toBeNull();
	});

	it('shows the preview at once on a link without a limit', async () => {
		vi.spyOn(api, 'publicLink').mockResolvedValue(link(false));
		await show();
		expect(srcs().some((src) => src?.includes('/content'))).toBe(true);
		expect(document.querySelector('[data-testid="public-preview-gate"]')).toBeNull();
	});
});
