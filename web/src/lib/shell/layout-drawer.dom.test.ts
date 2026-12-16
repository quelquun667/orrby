import { flushSync, mount, unmount } from 'svelte';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { api } from '#lib/api/index.ts';
import * as m from '#lib/paraglide/messages.js';
import { shell } from './shell.svelte.ts';
import LayoutHost from './LayoutHost.test-host.svelte';

/*
 * The phone's menu drawer, in the real app layout: its code is fetched once
 * the page is drawn (see Deferred), and the menu button opens it. Opened, it
 * is a dialog like the others: the focus goes in, stays in, Escape closes it
 * and the focus goes back to the button.
 */
let instance: object | null = null;

beforeEach(() => {
	vi.spyOn(api, 'listSpaces').mockResolvedValue({ spaces: [] } as never);
	vi.spyOn(shell, 'isPhone', 'get').mockReturnValue(true);
});

afterEach(() => {
	if (instance) void unmount(instance);
	instance = null;
	shell.drawerOpen = false;
	document.body.innerHTML = '';
	vi.restoreAllMocks();
});

const drawer = () => document.querySelector<HTMLElement>('[role="dialog"][data-state="open"]');
const menuButton = () =>
	document.querySelector<HTMLButtonElement>(`button[aria-label="${m.menu_open()}"]`);

async function settle() {
	for (let i = 0; i < 6; i++) {
		await Promise.resolve();
		flushSync();
		await new Promise((resolve) => setTimeout(resolve, 10));
	}
}

async function openDrawer() {
	instance = mount(LayoutHost, { target: document.body });
	flushSync();
	await settle();
	const opener = menuButton();
	expect(opener).not.toBeNull();
	opener!.focus();
	opener!.click();
	await vi.waitFor(() => expect(drawer()).not.toBeNull());
	await settle();
	return { opener: opener!, drawer: drawer()! };
}

const key = (target: Element, name: string, shiftKey = false) =>
	target.dispatchEvent(new KeyboardEvent('keydown', { key: name, shiftKey, bubbles: true }));

describe('the phone menu drawer', () => {
	it('opens from the menu button once its code is fetched, and holds the links of the sidebar', async () => {
		const { drawer: sheet } = await openDrawer();
		expect(shell.drawerOpen).toBe(true);
		const links = [...sheet.querySelectorAll('a[href]')].map((a) => a.getAttribute('href'));
		expect(links.length).toBeGreaterThanOrEqual(3);
		expect(links).toContain('/(app)/files');
	});

	it('puts the focus on its first control, and Tab keeps it inside', async () => {
		const { opener, drawer: sheet } = await openDrawer();
		const controls = [...sheet.querySelectorAll<HTMLElement>('a[href], button')].filter(
			(n) => !n.hasAttribute('disabled')
		);
		expect(sheet.contains(document.activeElement)).toBe(true);
		expect([sheet, controls[0]]).toContain(document.activeElement);

		controls.at(-1)!.focus();
		key(controls.at(-1)!, 'Tab');
		await settle();
		expect(sheet.contains(document.activeElement)).toBe(true);
		opener.focus();
		await settle();
		expect(sheet.contains(document.activeElement)).toBe(true);
	});

	it('closes on Escape and gives the focus back to the menu button', async () => {
		const { opener } = await openDrawer();
		key(document.activeElement ?? document.body, 'Escape');
		await settle();
		expect(drawer()).toBeNull();
		expect(shell.drawerOpen).toBe(false);
		expect(document.activeElement).toBe(opener);
	});

	it('is not mounted on a desktop', async () => {
		vi.spyOn(shell, 'isPhone', 'get').mockReturnValue(false);
		instance = mount(LayoutHost, { target: document.body });
		flushSync();
		await settle();
		shell.drawerOpen = true;
		await settle();
		expect(drawer()).toBeNull();
	});
});
