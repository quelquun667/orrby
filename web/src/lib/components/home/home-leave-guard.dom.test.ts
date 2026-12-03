import { flushSync, mount, unmount } from 'svelte';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { beforeNavigate, goto } from '$app/navigation';
import { api } from '#lib/api/index.ts';
import type { HomeLayout, HomeLayoutRequest, HomeResponse, User } from '#lib/api/types.ts';
import { session } from '#lib/auth/session.svelte.ts';
import LeaveGuard from '#lib/forms/LeaveGuard.svelte';
import { pending } from '#lib/forms/pending.svelte.ts';
import * as m from '#lib/paraglide/messages.js';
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

vi.mock('svelte-sonner', () => ({ toast: { success: vi.fn(), error: vi.fn() } }));

/*
 * Customize on the home page and the leave guard of the app shell (#138):
 * a click on a link of the app while a layout waits for "Save" is held back,
 * and each of the three buttons does what it says.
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
	spaces: [],
	recent: []
};

let mounted: object[] = [];
let sent: HomeLayoutRequest[] = [];

beforeEach(() => {
	sent = [];
	// "Save and leave" goes on only while the session lives.
	session.user = { id: 1, username: 'alex' } as User;
	vi.mocked(goto).mockClear();
	vi.spyOn(api, 'home').mockResolvedValue(structuredClone(data));
	vi.spyOn(api, 'listFavorites').mockResolvedValue({ favorites: [] });
	vi.spyOn(api, 'saveHomeLayout').mockImplementation((request) => {
		sent.push(request);
		return Promise.resolve(request as HomeLayout);
	});
});

afterEach(() => {
	for (const component of mounted) void unmount(component);
	mounted = [];
	pending.settleWaiting(false);
	session.user = null;
	document.body.innerHTML = '';
	vi.restoreAllMocks();
});

async function settle(): Promise<void> {
	for (let i = 0; i < 8; i++) {
		await new Promise((resolve) => setTimeout(resolve, 10));
		flushSync();
	}
}

function blocks(): string[] {
	return [...document.querySelectorAll<HTMLElement>('[data-block]')].map(
		(el) => el.dataset['block'] ?? ''
	);
}

function button(name: string, within: ParentNode = document): HTMLElement {
	const found = [...within.querySelectorAll<HTMLElement>('button')].find(
		(b) =>
			b.id === name || b.getAttribute('aria-label') === name || b.textContent?.trim() === name
	);
	if (!found) throw new Error(`no button ${name}`);
	return found;
}

async function press(name: string, within?: ParentNode): Promise<void> {
	button(name, within).click();
	await settle();
}

const guard = () => document.querySelector<HTMLElement>('[role="dialog"]');

/** The home page in the shell, with "Space" moved down in Customize and not saved. */
async function withPendingLayout(): Promise<void> {
	mounted.push(mount(LeaveGuard, { target: document.body }));
	mounted.push(mount(HomePage, { target: document.body }));
	await settle();
	await press(m.home_customize());
	for (let i = 0; i < 100 && !document.getElementById('home-customize-title'); i++)
		await settle();
	await press(m.home_block_down_label({ name: m.home_block_space() }));
	expect(blocks()).toEqual(['recent', 'space', 'favorites']);
	expect(pending.count).toBe(1);
}

/** A click on a link of the app, as SvelteKit's router reports it to beforeNavigate. */
async function clickLink(path: string): Promise<ReturnType<typeof vi.fn>> {
	const callback = vi.mocked(beforeNavigate).mock.calls.at(-1)?.[0];
	if (!callback) throw new Error('the leave guard did not register');
	const cancel = vi.fn();
	callback({
		type: 'link',
		from: { url: new URL('http://localhost/') },
		to: { url: new URL(`http://localhost${path}`) },
		willUnload: false,
		cancel
	} as unknown as Parameters<typeof callback>[0]);
	await settle();
	return cancel;
}

describe('a link clicked while a layout waits for "Save"', () => {
	it('is held back by the three-button dialog, the focus on "Stay"', async () => {
		await withPendingLayout();
		const cancel = await clickLink('/files');
		expect(cancel).toHaveBeenCalledOnce();
		expect(guard()).not.toBeNull();
		await vi.waitFor(() =>
			expect(document.activeElement?.textContent?.trim()).toBe(m.leave_stay())
		);
	});

	it('"Stay": nothing sent, nowhere to go, the layout still pending', async () => {
		await withPendingLayout();
		await clickLink('/files');
		await press(m.leave_stay(), guard() ?? document);
		await vi.waitFor(() => expect(guard()).toBeNull());
		expect(goto).not.toHaveBeenCalled();
		expect(sent).toEqual([]);
		expect(pending.count).toBe(1);
		expect(blocks()).toEqual(['recent', 'space', 'favorites']);
	});

	it('"Leave without saving": nothing sent, the layout dropped, then the link', async () => {
		await withPendingLayout();
		await clickLink('/files');
		await press(m.leave_discard(), guard() ?? document);
		expect(sent).toEqual([]);
		expect(pending.count).toBe(0);
		expect(blocks()).toEqual(['space', 'recent', 'favorites']);
		expect(goto).toHaveBeenCalledWith(new URL('http://localhost/files'));
	});

	it('"Save and leave": one PUT with the layout, then the link', async () => {
		await withPendingLayout();
		await clickLink('/files');
		await press(m.leave_save(), guard() ?? document);
		expect(sent).toEqual([
			{
				template: 'personal',
				blocks: [
					{ id: 'recent', hidden: false },
					{ id: 'space', hidden: false },
					{ id: 'devices', hidden: false },
					{ id: 'favorites', hidden: false },
					{ id: 'teamSpaces', hidden: true },
					{ id: 'quota', hidden: true }
				]
			}
		]);
		expect(pending.count).toBe(0);
		expect(goto).toHaveBeenCalledWith(new URL('http://localhost/files'));
	});

	it('"Save and leave" that fails: the person stays, the layout still pending', async () => {
		await withPendingLayout();
		vi.mocked(api.saveHomeLayout).mockRejectedValue(new Error('offline'));
		await clickLink('/files');
		await press(m.leave_save(), guard() ?? document);
		await vi.waitFor(() => expect(guard()).toBeNull());
		expect(goto).not.toHaveBeenCalled();
		expect(pending.count).toBe(1);
		expect(blocks()).toEqual(['recent', 'space', 'favorites']);
	});
});
