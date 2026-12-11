import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { flushSync } from 'svelte';
import { clipboard } from '#lib/files/clipboard.svelte.ts';
import { files } from '#lib/files/explorer.svelte.ts';
import * as m from '#lib/paraglide/messages.js';
import PasteBar from './PasteBar.svelte';
import SelectionBar from './SelectionBar.svelte';
import { cleanUp, entry, openFolder, render } from './menu-test-kit.ts';

/*
 * The "Paste" bar of a phone, and Copy and Cut in the selection bar (#98).
 */
const pasteHere = vi.hoisted(() => vi.fn(async () => {}));
vi.mock('#lib/files/copy.ts', () => ({ pasteHere }));

const plan = entry('a', 'plan.txt');
const notes = entry('b', 'notes.txt');
const bar = () => document.querySelector('[role="region"]');
const button = (label: string) =>
	[...document.querySelectorAll<HTMLElement>('button')].find(
		(it) => it.textContent?.includes(label) || it.getAttribute('aria-label') === label
	);

beforeEach(() => pasteHere.mockClear());
afterEach(cleanUp);

describe('the Paste bar', () => {
	it('is not there while Orrby holds nothing', () => {
		openFolder([plan]);
		render(PasteBar);
		expect(bar()).toBeNull();
	});

	it('names the one item waiting, and pastes into the folder on screen', () => {
		openFolder([plan]);
		clipboard.cut([notes]);
		render(PasteBar);
		expect(bar()!.textContent).toContain(m.clip_bar_one({ name: 'notes.txt' }));
		button(m.clip_bar_paste())!.click();
		flushSync();
		expect(pasteHere).toHaveBeenCalledWith(
			expect.objectContaining({ spaceId: 1, parentId: null })
		);
	});

	it('counts several items', () => {
		openFolder([plan]);
		clipboard.copy([plan, notes]);
		render(PasteBar);
		expect(bar()!.textContent).toContain(m.clip_bar_many({ count: 2 }));
	});

	it('empties the clipboard with the cross', () => {
		openFolder([plan]);
		clipboard.copy([plan]);
		render(PasteBar);
		button(m.clip_bar_clear())!.click();
		flushSync();
		expect(clipboard.items).toHaveLength(0);
		expect(bar()).toBeNull();
	});

	it('is not there in a collection, which has no folder to paste into', () => {
		openFolder([plan], 'write', 'favorites');
		clipboard.copy([notes]);
		render(PasteBar);
		expect(bar()).toBeNull();
	});

	it('is not there without the right to write in the folder', () => {
		openFolder([plan], 'read');
		clipboard.copy([notes]);
		render(PasteBar);
		expect(bar()).toBeNull();
	});
});

describe('the selection bar', () => {
	it('gives way to the Paste bar when nothing is picked, and takes its place when rows are', () => {
		openFolder([plan, notes]);
		clipboard.copy([plan]);
		render(SelectionBar);
		expect(bar()!.getAttribute('aria-label')).toBe(m.clip_bar_label());
		cleanUp();

		openFolder([plan, notes]);
		clipboard.copy([plan]);
		files.selectAll();
		render(SelectionBar);
		expect(bar()!.getAttribute('aria-label')).toBe(m.selection_bar_label());
	});

	it('copies and cuts the picked rows', () => {
		openFolder([plan, notes]);
		files.selectAll();
		render(SelectionBar);
		button(m.clip_menu_copy())!.click();
		flushSync();
		expect(clipboard.mode).toBe('copy');
		expect(clipboard.items).toHaveLength(2);
		button(m.clip_menu_cut())!.click();
		flushSync();
		expect(clipboard.mode).toBe('cut');
	});

	it('has no Cut without the right to write', () => {
		openFolder([plan, notes], 'read');
		files.selectAll();
		render(SelectionBar);
		expect(button(m.clip_menu_copy())).toBeDefined();
		expect(button(m.clip_menu_cut())).toBeUndefined();
	});
});
