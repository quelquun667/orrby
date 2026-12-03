import { flushSync, mount, unmount } from 'svelte';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { api } from '#lib/api/index.ts';
import type { HomeResponse } from '#lib/api/types.ts';
import { shell } from '#lib/shell/shell.svelte.ts';
import HomePage from './HomePage.svelte';

// jsdom has no Web Animations: the blocks move with animate:flip.
Element.prototype.getAnimations ??= () => [];
Element.prototype.animate ??= function () {
	const animation = {
		onfinish: null as null | (() => void),
		cancel() {},
		finish() {},
		play() {},
		pause() {}
	};
	setTimeout(() => animation.onfinish?.(), 0);
	return animation as unknown as Animation;
};

// jsdom lays nothing out: every element gets a box, so the sheet's focus trap works.
Element.prototype.getClientRects = function () {
	return [{ width: 10, height: 10 }] as unknown as DOMRectList;
};

vi.mock('svelte-sonner', () => ({ toast: { success: vi.fn(), error: vi.fn() } }));

/*
 * The sheet of a phone closes on its own with Escape (the library reports it
 * through onOpenChange). The page must follow: if it kept "editing" true,
 * pressing "Customize" again would change nothing and the sheet could not
 * be reopened.
 */
const GB = 1024 ** 3;

const data: HomeResponse = {
	audience: 'personal',
	usage: {
		categories: [{ category: 'image', bytes: 2 * GB, files: 3 }],
		usedBytes: 2 * GB,
		quotaBytes: 10 * GB
	},
	disk: null,
	spaces: [{ id: 2, name: 'Atelier', kind: 'shared', usedBytes: GB }],
	recent: []
};

let mounted: object[] = [];

beforeEach(() => {
	vi.spyOn(shell, 'isPhone', 'get').mockReturnValue(true);
	vi.spyOn(api, 'listFavorites').mockResolvedValue({ favorites: [] });
	vi.spyOn(api, 'home').mockResolvedValue(data);
});

afterEach(() => {
	for (const component of mounted) void unmount(component);
	mounted = [];
	document.body.innerHTML = '';
	vi.restoreAllMocks();
});

async function settle(): Promise<void> {
	for (let i = 0; i < 8; i++) {
		await new Promise((resolve) => setTimeout(resolve, 10));
		flushSync();
	}
}

const sheet = () => document.querySelector<HTMLElement>('[role="dialog"]');
const customizeButton = () => document.getElementById('home-customize') as HTMLElement;

async function openSheet(): Promise<void> {
	const open = customizeButton();
	open.focus();
	open.click();
	for (let i = 0; i < 100 && !sheet()?.querySelector('li'); i++) await settle();
	await settle();
}

describe('the sheet of a phone, closed by the library', () => {
	it('Escape, then "Customize" opens the sheet again, twice in a row', async () => {
		mounted.push(mount(HomePage, { target: document.body }));
		await settle();

		for (let round = 0; round < 2; round++) {
			await openSheet();
			expect(sheet()?.querySelector('li')).not.toBeNull();

			(document.activeElement ?? document.body).dispatchEvent(
				new KeyboardEvent('keydown', { key: 'Escape', bubbles: true, cancelable: true })
			);
			flushSync();
			await settle();
			await vi.waitFor(() => expect(sheet()).toBeNull());
		}
	});
});
