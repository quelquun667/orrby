import { afterEach, describe, expect, it, vi } from 'vitest';
import FileList from './FileList.svelte';
import { cleanUp, contextMenuOn, entry, menuItems, openFolder, render } from './menu-test-kit.ts';

/*
 * The menu of the empty part, opened by a right click, behaves like the one
 * opened from the keyboard (#98): the focus enters on its first entry, and
 * Tab closes it and gives the focus back to where it was.
 */
afterEach(() => {
	vi.restoreAllMocks();
	cleanUp();
});

const rows = [entry('a', 'plan.txt'), entry('b', 'notes.txt')];
const menu = () => document.querySelector('[role="menu"]');

describe('the menu of the empty part opened with a right click', () => {
	it('puts the focus on its first entry', async () => {
		openFolder(rows);
		render(FileList);
		contextMenuOn(document.querySelector('ul')!);
		await vi.waitFor(() => expect(document.activeElement).toBe(menuItems()[0]));
		expect(menuItems()[0].textContent).toContain('New folder');
	});

	it('is closed by Tab, and the focus goes back where it was', async () => {
		openFolder(rows);
		render(FileList);
		const before = document.querySelector<HTMLElement>('[data-entry-id="a"]')!;
		before.focus();
		contextMenuOn(document.querySelector('ul')!);
		await vi.waitFor(() => expect(document.activeElement).toBe(menuItems()[0]));
		const tab = new KeyboardEvent('keydown', { key: 'Tab', bubbles: true, cancelable: true });
		document.activeElement!.dispatchEvent(tab);
		await vi.waitFor(() => expect(menu()).toBeNull());
		expect(tab.defaultPrevented).toBe(true);
		await vi.waitFor(() => expect(document.activeElement).toBe(before));
	});
});
