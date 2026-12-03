import { flushSync, mount, unmount } from 'svelte';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { api } from '#lib/api/index.ts';
import type { HomeLayout, HomeLayoutRequest, HomeResponse } from '#lib/api/types.ts';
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
 * "Available blocks" in Customize: a drawer over the page from 1100 px (not
 * modal, Escape closes it before it leaves Customize, the focus goes in and
 * comes back), the panel under the header below, as before.
 */
const GB = 1024 ** 3;

function home(): HomeResponse {
	return {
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
}

let mounted: object[] = [];
let sent: HomeLayoutRequest[] = [];
const realMatchMedia = window.matchMedia;

/** A window of `width` px: what `(min-width: N px)` and `(max-width: N px)` answer. */
function windowOf(width: number): void {
	window.matchMedia = ((query: string) => {
		const min = /min-width:\s*(\d+)px/.exec(query);
		const max = /max-width:\s*(\d+)px/.exec(query);
		const matches = min ? width >= Number(min[1]) : max ? width <= Number(max[1]) : false;
		return {
			matches,
			media: query,
			addEventListener() {},
			removeEventListener() {},
			addListener() {},
			removeListener() {},
			dispatchEvent: () => false,
			onchange: null
		};
	}) as unknown as typeof window.matchMedia;
}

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
	vi.restoreAllMocks();
});

async function settle(): Promise<void> {
	for (let i = 0; i < 8; i++) {
		await new Promise((resolve) => setTimeout(resolve, 10));
		flushSync();
	}
}

async function show(width: number): Promise<void> {
	windowOf(width);
	vi.spyOn(api, 'home').mockResolvedValue(home());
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

async function escape(): Promise<void> {
	(document.activeElement ?? document.body).dispatchEvent(
		new KeyboardEvent('keydown', { key: 'Escape', bubbles: true, cancelable: true })
	);
	await settle();
}

const drawer = () => document.querySelector<HTMLElement>('aside#home-hidden-panel');
const panel = () => document.querySelector<HTMLElement>('section#home-hidden-panel');
const focused = () =>
	document.activeElement?.getAttribute('aria-label') ?? document.activeElement?.id ?? '';
const blocks = () =>
	[...document.querySelectorAll<HTMLElement>('[data-block]')].map((el) => el.dataset['block']);

describe('"Available blocks" from 1100 px: a drawer', () => {
	it('opens over the page with its title, its sub-title and one card per hidden block', async () => {
		await show(1440);
		await customize();
		await press('home-hidden-toggle');
		const aside = drawer();
		expect(aside).not.toBeNull();
		expect(panel()).toBeNull();
		expect(aside?.getAttribute('aria-labelledby')).toBe('home-hidden-title');
		expect(aside?.querySelector('h2')?.textContent?.trim()).toBe(m.home_customize_hidden());
		expect(aside?.textContent).toContain(m.home_customize_hidden_body());
		expect(aside?.querySelectorAll('li')).toHaveLength(2);
		for (const name of [m.home_block_team_spaces(), m.home_block_quota()])
			expect(button(m.home_block_add_label({ name }))).toBeTruthy();
		expect(button('home-hidden-toggle').getAttribute('aria-expanded')).toBe('true');
		// Not modal: nothing is inert or hidden behind it.
		expect(aside?.getAttribute('aria-modal')).toBeNull();
		expect(document.querySelector('[inert]')).toBeNull();
	});

	it('takes the focus when it opens: on its title', async () => {
		await show(1440);
		await customize();
		await press('home-hidden-toggle');
		expect(focused()).toBe('home-hidden-title');
	});

	it('Escape closes it first, the focus back on "Available blocks", Customize still open', async () => {
		await show(1440);
		await customize();
		await press('home-hidden-toggle');
		await escape();
		expect(drawer()).toBeNull();
		expect(document.getElementById('home-customize-title')).not.toBeNull();
		expect(focused()).toBe('home-hidden-toggle');
		expect(button('home-hidden-toggle').getAttribute('aria-expanded')).toBe('false');
		// A second Escape leaves Customize.
		await escape();
		expect(document.getElementById('home-customize-title')).toBeNull();
		expect(focused()).toBe('home-customize');
	});

	it('Escape closes it even when the focus is on a block of the page', async () => {
		await show(1440);
		await customize();
		await press('home-hidden-toggle');
		button(m.home_block_hide_label({ name: m.home_block_recent() })).focus();
		await escape();
		expect(drawer()).toBeNull();
		expect(document.getElementById('home-customize-title')).not.toBeNull();
		expect(focused()).toBe('home-hidden-toggle');
	});

	it('the close button closes it and gives the focus back', async () => {
		await show(1440);
		await customize();
		await press('home-hidden-toggle');
		await press(m.home_hidden_close());
		expect(drawer()).toBeNull();
		expect(focused()).toBe('home-hidden-toggle');
	});

	it('the toggle closes it too', async () => {
		await show(1440);
		await customize();
		await press('home-hidden-toggle');
		await press('home-hidden-toggle');
		expect(drawer()).toBeNull();
	});

	it('is no trap: Tab is left alone, and the drawer follows the toggle in the page order', async () => {
		await show(1440);
		await customize();
		await press('home-hidden-toggle');
		const tab = new KeyboardEvent('keydown', { key: 'Tab', bubbles: true, cancelable: true });
		button(m.home_block_add_label({ name: m.home_block_quota() })).dispatchEvent(tab);
		expect(tab.defaultPrevented).toBe(false);
		const order = [...document.querySelectorAll('button')];
		const toggle = order.indexOf(button('home-hidden-toggle'));
		const close = order.indexOf(button(m.home_hidden_close()));
		const hide = order.indexOf(button(m.home_block_hide_label({ name: m.home_block_space() })));
		expect(toggle).toBeLessThan(close);
		expect(close).toBeLessThan(hide);
		for (const b of drawer()?.querySelectorAll('button') ?? [])
			expect(b.getAttribute('tabindex')).toBeNull();
	});

	it('"Add" shows the block on the page, takes the card away and keeps the drawer open', async () => {
		await show(1440);
		await customize();
		await press('home-hidden-toggle');
		await press(m.home_block_add_label({ name: m.home_block_quota() }));
		expect(blocks()).toEqual(['space', 'recent', 'favorites', 'quota']);
		expect(drawer()?.querySelectorAll('li')).toHaveLength(1);
		expect(focused()).toBe(m.home_block_hide_label({ name: m.home_block_quota() }));
		await press(m.home_block_add_label({ name: m.home_block_team_spaces() }));
		expect(drawer()?.querySelectorAll('li')).toHaveLength(0);
		expect(drawer()?.textContent).toContain(m.home_customize_hidden_none());
		await press(m.action_save());
		expect(sent[0]?.blocks.filter((b) => !b.hidden).map((b) => b.id)).toEqual([
			'space',
			'devices',
			'recent',
			'favorites',
			'teamSpaces',
			'quota'
		]);
	});

	it('a block added under the drawer gets room on the page, and is scrolled to', async () => {
		await show(1440);
		await customize();
		await press('home-hidden-toggle');
		const host = document.querySelector<HTMLElement>('[data-home-page]');
		const rect = (left: number, right: number) =>
			({ left, right, top: 200, bottom: 600, width: right - left, height: 400 }) as DOMRect;
		vi.spyOn(Element.prototype, 'getBoundingClientRect').mockImplementation(function (
			this: Element
		) {
			if (this.matches('aside')) return rect(1075, 1415);
			if (this.matches('[data-block="quota"]')) return rect(1040, 1400);
			return rect(0, 0);
		});
		const scroll = vi.spyOn(Element.prototype, 'scrollIntoView');
		await press(m.home_block_add_label({ name: m.home_block_quota() }));
		expect(host?.style.paddingRight).toBe('372px');
		expect(scroll).toHaveBeenCalled();
		await escape();
		expect(host?.style.paddingRight).toBe('');
	});

	it('a block added clear of the drawer leaves the page as it is', async () => {
		await show(1440);
		await customize();
		await press('home-hidden-toggle');
		const host = document.querySelector<HTMLElement>('[data-home-page]');
		const rect = (left: number, right: number) =>
			({ left, right, top: 200, bottom: 600, width: right - left, height: 400 }) as DOMRect;
		vi.spyOn(Element.prototype, 'getBoundingClientRect').mockImplementation(function (
			this: Element
		) {
			return this.matches('aside') ? rect(1075, 1415) : rect(300, 700);
		});
		await press(m.home_block_add_label({ name: m.home_block_quota() }));
		expect(host?.style.paddingRight).toBe('');
	});
});

describe('"Available blocks" under 1100 px: the panel under the header', () => {
	it('stays a panel, as before', async () => {
		await show(1099);
		await customize();
		await press('home-hidden-toggle');
		expect(panel()).not.toBeNull();
		expect(drawer()).toBeNull();
		await press(m.home_block_add_label({ name: m.home_block_quota() }));
		expect(blocks()).toEqual(['space', 'recent', 'favorites', 'quota']);
	});

	it('is a drawer at exactly 1100 px', async () => {
		await show(1100);
		await customize();
		await press('home-hidden-toggle');
		expect(drawer()).not.toBeNull();
		expect(panel()).toBeNull();
	});

	it('Escape with the panel open leaves Customize, as before', async () => {
		await show(1099);
		await customize();
		await press('home-hidden-toggle');
		await escape();
		expect(document.getElementById('home-customize-title')).toBeNull();
	});
});
