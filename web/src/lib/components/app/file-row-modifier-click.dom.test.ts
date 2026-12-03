import { flushSync, mount, unmount } from 'svelte';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import type { Space } from '#lib/api/types.ts';
import { explorer, files } from '#lib/files/explorer.svelte.ts';
import type { FileEntry } from '#lib/files/model.ts';
import { shell } from '#lib/shell/shell.svelte.ts';
import FileList from './FileList.svelte';

/*
 * Ctrl and Shift click on rows (#239). A real click reaches the row as
 * pointerdown, mousedown, focus, pointerup, mouseup, click: the row has the
 * focus, and so is picked by it, before the click reads the selection. These
 * tests send the events in that order, as a browser does, for both layouts.
 */

vi.mock('$app/state', () => ({
	page: { route: { id: '/(app)/files/[id]' }, url: new URL('http://localhost/') }
}));

const personal = { id: 1, kind: 'personal', name: 'Alex' } as unknown as Space;
const ids = ['a', 'b', 'c', 'd', 'e'];

function entry(id: string): FileEntry {
	return {
		id,
		spaceId: 1,
		parentId: null,
		mime: 'text/plain',
		thumbnail: 'none',
		kind: 'doc',
		name: `${id}.txt`,
		bytes: 1,
		format: 'TXT',
		modifiedAt: new Date(0),
		createdAt: new Date(0)
	};
}

type Keys = { ctrl?: boolean; meta?: boolean; shift?: boolean };

const row = (id: string) =>
	document.querySelector<HTMLElement>(`[data-file-row][data-entry-id="${id}"]`) as HTMLElement;

/** What a mouse click does to a button, in the order a browser does it. */
function click(id: string, keys: Keys = {}) {
	const target = row(id);
	const init = {
		bubbles: true,
		cancelable: true,
		ctrlKey: keys.ctrl ?? false,
		metaKey: keys.meta ?? false,
		shiftKey: keys.shift ?? false
	};
	target.dispatchEvent(new MouseEvent('pointerdown', init));
	target.dispatchEvent(new MouseEvent('mousedown', init));
	// The browser's default action of mousedown: the button takes the focus.
	target.focus();
	flushSync();
	target.dispatchEvent(new MouseEvent('pointerup', init));
	target.dispatchEvent(new MouseEvent('mouseup', init));
	target.dispatchEvent(new MouseEvent('click', init));
	flushSync();
}

const picked = () => ids.filter((id) => row(id).getAttribute('aria-pressed') === 'true');

let instances: object[] = [];

function render() {
	files.setEntries(ids.map(entry));
	instances.push(mount(FileList, { target: document.body }));
	flushSync();
}

beforeEach(() => {
	vi.stubGlobal('requestAnimationFrame', (callback: FrameRequestCallback) => {
		callback(0);
		return 1;
	});
	explorer.space = personal;
	explorer.access = 'write';
	explorer.status = 'ready';
	explorer.nextCursor = null;
	files.query = '';
	files.select(null);
	shell.dialog = null;
});

afterEach(() => {
	for (const instance of instances) void unmount(instance);
	instances = [];
	document.body.innerHTML = '';
	files.setEntries([]);
	shell.dialog = null;
	vi.unstubAllGlobals();
	vi.restoreAllMocks();
});

describe.each(['list', 'grid'] as const)('a click with a key held, in the %s view', (view) => {
	beforeEach(() => {
		shell.setView(view);
		render();
	});

	it('a plain click picks that row alone', () => {
		click('a');
		click('c');
		expect(picked()).toEqual(['c']);
		expect(files.checkedIds.size).toBe(0);
	});

	it('Ctrl click adds rows to the picked ones, and takes one off again', () => {
		click('a');
		click('c', { ctrl: true });
		expect(picked()).toEqual(['a', 'c']);
		click('e', { ctrl: true });
		expect(picked()).toEqual(['a', 'c', 'e']);
		click('c', { ctrl: true });
		expect(picked()).toEqual(['a', 'e']);
		expect(files.targets.map((target) => target.id)).toEqual(['a', 'e']);
	});

	it('Cmd click does the same', () => {
		click('b');
		click('d', { meta: true });
		expect(picked()).toEqual(['b', 'd']);
	});

	it('Shift click picks the rows from the selected one to the clicked one, either way', () => {
		click('b');
		click('d', { shift: true });
		expect(picked()).toEqual(['b', 'c', 'd']);
		click('d');
		click('a', { shift: true });
		expect(picked()).toEqual(['a', 'b', 'c', 'd']);
	});

	it('a plain click after several rows are picked goes back to one row', () => {
		click('a');
		click('c', { ctrl: true });
		click('e');
		expect(picked()).toEqual(['e']);
		expect(files.checkedIds.size).toBe(0);
	});

	it('the focus alone, from the keyboard, still picks the row', () => {
		row('d').focus();
		flushSync();
		expect(picked()).toEqual(['d']);
		row('b').focus();
		flushSync();
		expect(picked()).toEqual(['b']);
	});

	it('a press cancelled by a drag does not hold the next focus back', () => {
		click('a');
		const target = row('c');
		target.dispatchEvent(new MouseEvent('pointerdown', { bubbles: true, ctrlKey: true }));
		target.dispatchEvent(new MouseEvent('pointercancel', { bubbles: true }));
		target.focus();
		flushSync();
		expect(picked()).toEqual(['c']);
	});
});
