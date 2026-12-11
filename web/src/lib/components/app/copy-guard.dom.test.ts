import { afterEach, describe, expect, it, vi } from 'vitest';
import { flushSync } from 'svelte';
import { files } from '#lib/files/explorer.svelte.ts';
import { canCopyEntries } from '#lib/files/clipboard.ts';
import * as m from '#lib/paraglide/messages.js';
import FileList from './FileList.svelte';
import SelectionBar from './SelectionBar.svelte';
import { cleanUp, contextMenuOn, entry, menuItems, openFolder, render } from './menu-test-kit.ts';

/*
 * Copy needs the right to download (#98): a closed folder the person only
 * passes through (#321) and a level without reading cannot be copied, from
 * the menu, the selection bar or the keys. The server answers 403 otherwise.
 */
afterEach(() => {
	vi.restoreAllMocks();
	cleanUp();
});

const passage = { ...entry('p', 'Archives', 'folder'), passage: true };

describe('canCopyEntries', () => {
	it('is false for a passage, for a level without reading and for nothing', () => {
		expect(canCopyEntries([entry('a', 'a.txt')], 'read')).toBe(true);
		expect(canCopyEntries([entry('a', 'a.txt'), passage], 'write')).toBe(false);
		expect(canCopyEntries([entry('a', 'a.txt')], 'none')).toBe(false);
		expect(canCopyEntries([entry('a', 'a.txt')], 'drop')).toBe(false);
		expect(canCopyEntries([], 'full')).toBe(false);
	});
});

const copyItem = () =>
	menuItems().find((item) => item.textContent?.includes(m.clip_menu_copy()))!;

describe('the Copy of the menu of a row', () => {
	it('is greyed on a passage', () => {
		openFolder([passage]);
		render(FileList);
		contextMenuOn(document.querySelector('[data-entry-id="p"]')!);
		expect(copyItem().getAttribute('aria-disabled')).toBe('true');
	});

	it('is active on a file that can be downloaded', () => {
		openFolder([entry('a', 'a.txt')]);
		render(FileList);
		contextMenuOn(document.querySelector('[data-entry-id="a"]')!);
		expect(copyItem().getAttribute('aria-disabled')).not.toBe('true');
	});
});

describe('the Copy of the selection bar', () => {
	const pick = (...ids: string[]) => {
		for (const id of ids) files.checkedIds.add(id);
		flushSync();
	};
	const button = () =>
		[...document.querySelectorAll('button')].find((b) =>
			b.textContent?.includes(m.clip_menu_copy())
		)!;

	it('is disabled when a picked item is a passage', () => {
		openFolder([entry('a', 'a.txt'), passage]);
		pick('a', 'p');
		render(SelectionBar);
		expect(button().disabled).toBe(true);
	});

	it('is enabled for files that can be downloaded', () => {
		openFolder([entry('a', 'a.txt'), entry('b', 'b.txt')]);
		pick('a', 'b');
		render(SelectionBar);
		expect(button().disabled).toBe(false);
	});
});
