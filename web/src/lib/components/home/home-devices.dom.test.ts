import { flushSync, mount, unmount } from 'svelte';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { api } from '#lib/api/index.ts';
import type { HomeLayout, HomeLayoutRequest, HomeResponse } from '#lib/api/types.ts';
import { session } from '#lib/auth/session.svelte.ts';
import * as m from '#lib/paraglide/messages.js';
import HomePage from './HomePage.svelte';

// jsdom has no Web Animations: the blocks glide with element.animate.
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
 * The Devices block on the home page: not there, and not offered in
 * Customize, until the Devices component is added; moved, hidden and shown
 * with the same controls as the other blocks; and the place the person gave
 * it kept when a save is made without the component.
 */
const GB = 1024 ** 3;

function home(layout?: HomeLayout): HomeResponse {
	return {
		audience: 'personal',
		usage: {
			categories: [{ category: 'image', bytes: 2 * GB, files: 3 }],
			usedBytes: 2 * GB,
			quotaBytes: 10 * GB
		},
		disk: null,
		spaces: [],
		recent: [],
		...(layout ? { layout } : {})
	};
}

let mounted: object[] = [];
let sent: HomeLayoutRequest[] = [];
const realMatchMedia = window.matchMedia;

beforeEach(() => {
	sent = [];
	vi.spyOn(api, 'listFavorites').mockResolvedValue({ favorites: [] });
	vi.spyOn(api, 'saveHomeLayout').mockImplementation((request) => {
		sent.push(request);
		return Promise.resolve(request as HomeLayout);
	});
});

afterEach(() => {
	for (const component of mounted) void unmount(component);
	mounted = [];
	document.body.innerHTML = '';
	window.matchMedia = realMatchMedia;
	session.addons = [];
	vi.restoreAllMocks();
});

async function settle(): Promise<void> {
	for (let i = 0; i < 8; i++) {
		await new Promise((resolve) => setTimeout(resolve, 10));
		flushSync();
	}
}

async function show(options: { devices: boolean; layout?: HomeLayout }): Promise<void> {
	session.addons = options.devices ? [{ id: 'devices', state: 'added', menu: [] }] : [];
	vi.spyOn(api, 'home').mockResolvedValue(home(options.layout));
	mounted.push(mount(HomePage, { target: document.body }));
	await settle();
}

function button(name: string): HTMLButtonElement {
	const found = [...document.querySelectorAll('button')].find(
		(b) =>
			b.id === name || b.getAttribute('aria-label') === name || b.textContent?.trim() === name
	);
	if (!found) throw new Error(`no button ${name}`);
	return found;
}

async function press(name: string): Promise<void> {
	button(name).click();
	await settle();
}

async function customize(): Promise<void> {
	await press(m.home_customize());
	for (let i = 0; i < 100 && !document.getElementById('home-customize-title'); i++)
		await settle();
}

const blocks = () =>
	[...document.querySelectorAll<HTMLElement>('[data-block]')].map((el) => el.dataset['block']);
const sentOrder = () => sent.at(-1)?.blocks.map((b) => `${b.id}${b.hidden ? ':hidden' : ''}`);

describe('without the Devices component', () => {
	it('draws no Devices block, and loads none of its code', async () => {
		await show({ devices: false });
		expect(blocks()).toEqual(['space', 'recent', 'favorites']);
		expect(document.querySelector('[data-devices-block]')).toBeNull();
	});

	it('does not offer it in Customize, where the other hidden blocks are', async () => {
		await show({ devices: false });
		await customize();
		await press('home-hidden-toggle');
		const text = document.body.textContent ?? '';
		expect(text).not.toContain(m.home_block_devices());
		expect(text).toContain(m.home_block_quota());
	});

	it('keeps the block where it was in a save: the server has the whole layout', async () => {
		await show({ devices: false });
		await customize();
		await press(m.home_block_down_label({ name: m.home_block_space() }));
		await press(m.action_save());
		expect(sentOrder()).toEqual([
			'recent',
			'space',
			'devices',
			'favorites',
			'teamSpaces:hidden',
			'quota:hidden'
		]);
	});

	it('keeps it hidden when the person had hidden it', async () => {
		const layout: HomeLayout = {
			template: 'personal',
			blocks: [
				{ id: 'space', hidden: false },
				{ id: 'devices', hidden: true },
				{ id: 'recent', hidden: false },
				{ id: 'favorites', hidden: false },
				{ id: 'teamSpaces', hidden: true },
				{ id: 'quota', hidden: true }
			]
		};
		await show({ devices: false, layout });
		await customize();
		await press(m.home_block_hide_label({ name: m.home_block_favorites() }));
		await press(m.action_save());
		expect(sentOrder()).toEqual([
			'space',
			'devices:hidden',
			'recent',
			'favorites:hidden',
			'teamSpaces:hidden',
			'quota:hidden'
		]);
	});
});

describe('with the Devices component', () => {
	it('draws the block after the Space block, with its own code loaded on the way', async () => {
		await show({ devices: true });
		expect(blocks()).toEqual(['space', 'devices', 'recent', 'favorites']);
		const block = document.querySelector('[data-block="devices"]');
		expect(block?.querySelector('[data-devices-block]')).not.toBeNull();
		expect(block?.querySelector('h2')?.textContent).toBe(m.home_devices_title());
	});

	it('shares a row with the Space block on a wide screen (4 columns and 2)', async () => {
		await show({ devices: true });
		const cls = (id: string) => document.querySelector(`[data-block="${id}"]`)?.className ?? '';
		expect(cls('space')).toContain('lg:col-span-4');
		expect(cls('devices')).toContain('lg:col-span-2');
	});

	it('is moved, hidden and shown with the controls of every block', async () => {
		await show({ devices: true });
		await customize();
		await press(m.home_block_down_label({ name: m.home_block_devices() }));
		expect(blocks()).toEqual(['space', 'recent', 'devices', 'favorites']);
		await press(m.home_block_hide_label({ name: m.home_block_devices() }));
		expect(blocks()).toEqual(['space', 'recent', 'favorites']);
		await press('home-hidden-toggle');
		expect(document.body.textContent).toContain(m.home_block_devices());
		await press(m.home_block_add_label({ name: m.home_block_devices() }));
		expect(blocks()).toEqual(['space', 'recent', 'devices', 'favorites']);
		await press(m.action_save());
		expect(sentOrder()).toEqual([
			'space',
			'recent',
			'devices',
			'favorites',
			'teamSpaces:hidden',
			'quota:hidden'
		]);
	});

	it('a component in error is not added: no block', async () => {
		session.addons = [{ id: 'devices', state: 'error', menu: [] }];
		vi.spyOn(api, 'home').mockResolvedValue(home());
		mounted.push(mount(HomePage, { target: document.body }));
		await settle();
		expect(blocks()).toEqual(['space', 'recent', 'favorites']);
	});
});
