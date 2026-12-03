import { flushSync, mount, unmount } from 'svelte';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { toast } from 'svelte-sonner';
import { api } from '#lib/api/index.ts';
import type { HomeLayout, HomeLayoutRequest, HomeResponse } from '#lib/api/types.ts';
import { HOME_TEMPLATES } from '#lib/api/types.ts';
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
 * "Customize" on the home page (#138), on a wide screen: each change starts
 * from an account that never saved a layout and waits for "Save" (one PUT
 * /home/layout), and the keyboard and the focus never get lost.
 */
const GB = 1024 ** 3;

function home(over: Partial<HomeResponse> = {}): HomeResponse {
	return {
		audience: 'personal',
		usage: {
			categories: [{ category: 'image', bytes: 2 * GB, files: 3 }],
			usedBytes: 2 * GB,
			quotaBytes: 10 * GB
		},
		disk: null,
		spaces: [{ id: 2, name: 'Atelier', kind: 'shared', usedBytes: GB }],
		recent: [],
		...over
	};
}

let mounted: object[] = [];
let sent: HomeLayoutRequest[] = [];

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
	vi.restoreAllMocks();
	vi.mocked(toast.error).mockClear();
});

async function settle(): Promise<void> {
	for (let i = 0; i < 8; i++) {
		await new Promise((resolve) => setTimeout(resolve, 10));
		flushSync();
	}
}

async function show(data: HomeResponse = home()): Promise<void> {
	vi.spyOn(api, 'home').mockResolvedValue(data);
	mounted.push(mount(HomePage, { target: document.body }));
	await settle();
}

/** The blocks of the page, in order. */
function blocks(): string[] {
	return [...document.querySelectorAll<HTMLElement>('[data-block]')].map(
		(el) => el.dataset['block'] ?? ''
	);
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
	// The first opening loads Customize: wait for it.
	for (let i = 0; i < 100 && !document.getElementById('home-customize-title'); i++)
		await settle();
}

async function save(): Promise<void> {
	await press(m.action_save());
}

const focused = () =>
	document.activeElement?.getAttribute('aria-label') ?? document.activeElement?.id ?? '';

describe('each change, from an account that never saved a layout', () => {
	it('moves a block: the page follows at once, the server only on Save', async () => {
		await show();
		expect(blocks()).toEqual(['space', 'recent', 'favorites']);
		await customize();
		await press(m.home_block_down_label({ name: m.home_block_space() }));
		expect(blocks()).toEqual(['recent', 'space', 'favorites']);
		expect(sent).toEqual([]);
		expect(pending.count).toBe(1);
		await save();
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
	});

	it('hides a block', async () => {
		await show();
		await customize();
		await press(m.home_block_hide_label({ name: m.home_block_favorites() }));
		expect(blocks()).toEqual(['space', 'recent']);
		await save();
		expect(sent[0]?.blocks.find((b) => b.id === 'favorites')).toEqual({
			id: 'favorites',
			hidden: true
		});
	});

	it('shows a hidden block from "Available blocks"', async () => {
		await show();
		await customize();
		await press('home-hidden-toggle');
		await press(m.home_block_add_label({ name: m.home_block_quota() }));
		expect(blocks()).toEqual(['space', 'recent', 'favorites', 'quota']);
		expect(document.body.textContent).toContain(m.home_quota_title());
		await save();
		expect(sent[0]?.blocks.at(-1)).toEqual({ id: 'quota', hidden: false });
	});

	it('resets to the team template', async () => {
		await show();
		await customize();
		await press(m.home_template_team());
		expect(button(m.home_template_team()).getAttribute('aria-pressed')).toBe('true');
		expect(blocks()).toEqual(['teamSpaces', 'quota', 'recent', 'favorites']);
		await save();
		expect(sent).toEqual([{ template: 'team', blocks: HOME_TEMPLATES.team }]);
	});

	it('draws the saved layout of the account at the next opening', async () => {
		await show(
			home({
				layout: {
					template: 'team',
					blocks: [
						{ id: 'favorites', hidden: false },
						{ id: 'recent', hidden: false },
						{ id: 'space', hidden: true },
						{ id: 'teamSpaces', hidden: true },
						{ id: 'quota', hidden: false }
					]
				}
			})
		);
		expect(blocks()).toEqual(['favorites', 'recent', 'quota']);
	});

	it('keeps the changes when the save fails, and says so', async () => {
		vi.mocked(api.saveHomeLayout).mockRejectedValue(new Error('offline'));
		await show();
		await customize();
		await press(m.home_block_hide_label({ name: m.home_block_space() }));
		await save();
		expect(toast.error).toHaveBeenCalledWith(m.home_customize_save_failed());
		expect(pending.count).toBe(1);
		expect(blocks()).toEqual(['recent', 'favorites']);
	});
});

describe('keyboard and focus in Customize', () => {
	it('puts the focus on the heading when it opens', async () => {
		await show();
		await customize();
		expect(focused()).toBe('home-customize-title');
	});

	it('keeps the focus on "Move up", or on "Move down" once the block is at the top', async () => {
		await show();
		await customize();
		const up = m.home_block_up_label({ name: m.home_block_favorites() });
		await press(up);
		expect(focused()).toBe(up);
		await press(up);
		expect(blocks()).toEqual(['favorites', 'space', 'recent']);
		expect(focused()).toBe(m.home_block_down_label({ name: m.home_block_favorites() }));
	});

	it('moves the block with Alt + arrow, the focus staying where it was', async () => {
		await show();
		await customize();
		const hide = button(m.home_block_hide_label({ name: m.home_block_space() }));
		hide.focus();
		hide.dispatchEvent(
			new KeyboardEvent('keydown', { key: 'ArrowDown', altKey: true, bubbles: true })
		);
		await settle();
		expect(blocks()).toEqual(['recent', 'space', 'favorites']);
		expect(focused()).toBe(m.home_block_hide_label({ name: m.home_block_space() }));
	});

	it('after "Hide", goes to the next block, then to "Available blocks" when none is left', async () => {
		await show();
		await customize();
		await press(m.home_block_hide_label({ name: m.home_block_space() }));
		expect(focused()).toBe(m.home_block_hide_label({ name: m.home_block_recent() }));
		await press(m.home_block_hide_label({ name: m.home_block_recent() }));
		await press(m.home_block_hide_label({ name: m.home_block_favorites() }));
		expect(blocks()).toEqual([]);
		expect(focused()).toBe('home-hidden-toggle');
	});

	it('after "Add", goes to the block added', async () => {
		await show();
		await customize();
		await press('home-hidden-toggle');
		await press(m.home_block_add_label({ name: m.home_block_team_spaces() }));
		expect(focused()).toBe(m.home_block_hide_label({ name: m.home_block_team_spaces() }));
	});

	it('leaves with Escape or "Done", back on "Customize", the changes still pending', async () => {
		await show();
		await customize();
		await press(m.home_block_hide_label({ name: m.home_block_space() }));
		document.activeElement?.dispatchEvent(
			new KeyboardEvent('keydown', { key: 'Escape', bubbles: true })
		);
		await settle();
		expect(focused()).toBe('home-customize');
		expect(pending.count).toBe(1);
		await customize();
		await press(m.home_customize_done());
		expect(focused()).toBe('home-customize');
	});

	it('"Cancel" goes back to the saved layout, the focus on the heading', async () => {
		await show();
		await customize();
		await press(m.home_block_down_label({ name: m.home_block_space() }));
		await press(m.action_cancel());
		expect(blocks()).toEqual(['space', 'recent', 'favorites']);
		expect(focused()).toBe('home-customize-title');
		expect(pending.count).toBe(0);
	});

	it('"Save" leaves Customize and puts the focus back on "Customize"', async () => {
		await show();
		await customize();
		await press(m.home_block_hide_label({ name: m.home_block_recent() }));
		await save();
		expect(focused()).toBe('home-customize');
		expect(document.getElementById('home-customize-title')).toBeNull();
	});
});
