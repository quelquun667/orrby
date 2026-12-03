import { flushSync, mount, unmount } from 'svelte';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { api } from '#lib/api/index.ts';
import type { HomeLayout, HomeLayoutRequest, HomeResponse } from '#lib/api/types.ts';
import { pending } from '#lib/forms/pending.svelte.ts';
import * as m from '#lib/paraglide/messages.js';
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

// jsdom lays nothing out, so the focus trap of the sheet would find no
// visible control to cycle through: every element gets a box.
Element.prototype.getClientRects = function () {
	return [{ width: 10, height: 10 }] as unknown as DOMRectList;
};

vi.mock('svelte-sonner', () => ({ toast: { success: vi.fn(), error: vi.fn() } }));

/*
 * "Customize" on a phone (#138): a bottom sheet lists every block, hidden
 * ones included, with "Move up", "Move down" and a switch. The focus goes
 * into the sheet and stays there, Escape and "Done" close it with the focus
 * back on "Customize", and every change still waits for "Save".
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
	vi.spyOn(shell, 'isPhone', 'get').mockReturnValue(true);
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

const sheet = () => document.querySelector<HTMLElement>('[role="dialog"]');

/** The rows of the sheet, in order: each block's name. */
function rows(): string[] {
	return [...(sheet()?.querySelectorAll('li') ?? [])].map(
		(li) => li.querySelector('.font-semibold')?.textContent?.trim() ?? ''
	);
}

function button(name: string): HTMLElement {
	const found = [...document.querySelectorAll<HTMLElement>('button')].find(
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

/** Opens the sheet the way a keyboard does: the focus on "Customize", then activation. */
async function customize(): Promise<void> {
	const open = button('home-customize');
	open.focus();
	open.click();
	for (let i = 0; i < 100 && !sheet()?.querySelector('li'); i++) await settle();
	await settle();
}

function key(key: string, init: KeyboardEventInit = {}): void {
	(document.activeElement ?? document.body).dispatchEvent(
		new KeyboardEvent('keydown', { key, bubbles: true, cancelable: true, ...init })
	);
	flushSync();
}

/** The controls of the sheet a Tab can reach, in order. */
function tabbable(): HTMLElement[] {
	return [
		...(sheet()?.querySelectorAll<HTMLElement>(
			'button:not([disabled]), [href], input:not([disabled]), [tabindex]:not([tabindex="-1"])'
		) ?? [])
	];
}

const focused = () =>
	document.activeElement?.getAttribute('aria-label') ?? document.activeElement?.id ?? '';

describe('the sheet of a phone: keyboard and focus', () => {
	it('opens as a dialog with the focus inside it', async () => {
		await show();
		expect(button('home-customize').getAttribute('aria-haspopup')).toBe('dialog');
		await customize();
		expect(sheet()).not.toBeNull();
		await vi.waitFor(() => expect(sheet()?.contains(document.activeElement)).toBe(true));
		// The page is not drawn as in-place editing behind it.
		expect(document.getElementById('home-customize-title')).toBeNull();
		expect(rows()).toEqual([
			m.home_block_space(),
			m.home_block_recent(),
			m.home_block_favorites(),
			m.home_block_team_spaces(),
			m.home_block_quota()
		]);
	});

	it('keeps Tab and Shift + Tab inside the sheet', async () => {
		await show();
		await customize();
		const inside = tabbable();
		expect(inside.length).toBeGreaterThan(3);
		const first = inside[0] as HTMLElement;
		const last = inside.at(-1) as HTMLElement;

		last.focus();
		key('Tab');
		await settle();
		expect(sheet()?.contains(document.activeElement)).toBe(true);
		expect(document.activeElement).toBe(first);

		first.focus();
		key('Tab', { shiftKey: true });
		await settle();
		expect(document.activeElement).toBe(last);

		// A focus that lands behind the sheet comes back into it.
		button('home-customize').focus();
		await settle();
		expect(sheet()?.contains(document.activeElement)).toBe(true);
	});

	it('closes with Escape, back on "Customize", the changes still pending', async () => {
		await show();
		await customize();
		await press(m.home_block_down_label({ name: m.home_block_space() }));
		expect(pending.count).toBe(1);
		key('Escape');
		await settle();
		await vi.waitFor(() => expect(sheet()).toBeNull());
		expect(focused()).toBe('home-customize');
		expect(pending.count).toBe(1);
		expect(blocks()).toEqual(['recent', 'space', 'favorites']);
		expect(sent).toEqual([]);
	});

	it('closes with "Done", back on "Customize"', async () => {
		await show();
		await customize();
		await press(m.home_customize_done());
		await vi.waitFor(() => expect(sheet()).toBeNull());
		expect(focused()).toBe('home-customize');
	});

	it('keeps the focus on "Move down", then on "Move up" once the block is at the bottom', async () => {
		await show();
		await customize();
		const down = m.home_block_down_label({ name: m.home_block_favorites() });
		await press(down);
		expect(rows()[3]).toBe(m.home_block_favorites());
		expect(focused()).toBe(down);
		await press(down);
		expect(rows().at(-1)).toBe(m.home_block_favorites());
		expect(focused()).toBe(m.home_block_up_label({ name: m.home_block_favorites() }));
		expect(sheet()?.contains(document.activeElement)).toBe(true);
	});

	it('moves a block with Alt + arrow, hidden ones included', async () => {
		await show();
		await customize();
		const up = button(m.home_block_up_label({ name: m.home_block_quota() }));
		up.focus();
		key('ArrowUp', { altKey: true });
		await settle();
		expect(rows().slice(3)).toEqual([m.home_block_quota(), m.home_block_team_spaces()]);
		expect(focused()).toBe(m.home_block_up_label({ name: m.home_block_quota() }));
	});
});

describe('the sheet of a phone: settings', () => {
	it('shows and hides with the switch, the page following at once', async () => {
		await show();
		await customize();
		const quota = m.home_block_show_label({ name: m.home_block_quota() });
		expect(button(quota).getAttribute('aria-checked')).toBe('false');
		await press(quota);
		expect(button(quota).getAttribute('aria-checked')).toBe('true');
		await press(m.home_block_show_label({ name: m.home_block_recent() }));
		expect(blocks()).toEqual(['space', 'favorites', 'quota']);
		expect(pending.count).toBe(2);
		expect(sent).toEqual([]);
	});

	it('resets to the team template', async () => {
		await show();
		await customize();
		await press(m.home_template_team());
		expect(button(m.home_template_team()).getAttribute('aria-pressed')).toBe('true');
		expect(rows()).toEqual([
			m.home_block_team_spaces(),
			m.home_block_quota(),
			m.home_block_recent(),
			m.home_block_favorites(),
			m.home_block_space()
		]);
		expect(blocks()).toEqual(['teamSpaces', 'quota', 'recent', 'favorites']);
	});

	it('saves with "Save": one PUT, the sheet closed, the focus on "Customize"', async () => {
		await show();
		await customize();
		await press(m.home_block_down_label({ name: m.home_block_space() }));
		await press(m.home_block_show_label({ name: m.home_block_quota() }));
		// The save bar sits outside the sheet: the person closes the sheet first.
		await press(m.home_customize_done());
		await vi.waitFor(() => expect(sheet()).toBeNull());
		await press(m.action_save());
		expect(sent).toEqual([
			{
				template: 'personal',
				blocks: [
					{ id: 'recent', hidden: false },
					{ id: 'space', hidden: false },
					{ id: 'devices', hidden: false },
					{ id: 'favorites', hidden: false },
					{ id: 'teamSpaces', hidden: true },
					{ id: 'quota', hidden: false }
				]
			}
		]);
		expect(pending.count).toBe(0);
		expect(focused()).toBe('home-customize');
	});
});

describe('the tap on Customize (#174)', () => {
	it('paints the button busy first, then opens the sheet', async () => {
		await show();
		// Its code is already there, as once the page was idle.
		await import('./customize/index.ts');
		const frames: FrameRequestCallback[] = [];
		vi.stubGlobal('requestAnimationFrame', (callback: FrameRequestCallback) => {
			frames.push(callback);
			return frames.length;
		});
		try {
			button('home-customize').click();
			for (let i = 0; i < 3; i++) await new Promise((resolve) => setTimeout(resolve, 10));
			flushSync();
			// No frame painted yet: the button says it is busy, the sheet waits.
			expect(button('home-customize').getAttribute('aria-busy')).toBe('true');
			expect(sheet()).toBeNull();
			for (const frame of frames.splice(0)) frame(0);
		} finally {
			vi.unstubAllGlobals();
		}
		for (let i = 0; i < 100 && !sheet()?.querySelector('li'); i++) await settle();
		expect(sheet()).not.toBeNull();
	});
});
