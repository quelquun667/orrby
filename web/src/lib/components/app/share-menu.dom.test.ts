import { flushSync, mount, unmount } from 'svelte';
import { afterEach, beforeEach, describe, expect, it } from 'vitest';
import { session } from '#lib/auth/session.svelte.ts';
import { explorer, files } from '#lib/files/explorer.svelte.ts';
import type { FileEntry } from '#lib/files/model.ts';
import * as m from '#lib/paraglide/messages.js';
import { sharing } from '#lib/sharing/state.svelte.ts';
import FileList from './FileList.svelte';

/*
 * "Share" in the menu of a row: only for a person who holds the permission
 * "Create links" (the server says it in `MeResponse.canCreateLinks`); the
 * server refuses the rest anyway, the menu does not offer what will fail.
 */
const doc: FileEntry = {
	id: 'f1',
	spaceId: 1,
	parentId: null,
	mime: 'text/plain',
	thumbnail: 'none',
	kind: 'doc',
	name: 'plan.txt',
	bytes: 1,
	format: '',
	modifiedAt: new Date(0),
	createdAt: new Date(0)
};

let mounted: object[] = [];

beforeEach(() => {
	explorer.status = 'ready';
});

afterEach(() => {
	for (const component of mounted) void unmount(component);
	mounted = [];
	document.body.innerHTML = '';
	session.canCreateLinks = false;
	sharing.dialog = null;
	files.clearChecked();
	files.setEntries([]);
});

function menu(): HTMLElement[] {
	files.setEntries([doc]);
	const target = document.createElement('div');
	document.body.append(target);
	mounted.push(mount(FileList, { target }));
	flushSync();
	document.querySelector('[data-entry-id]')!.dispatchEvent(
		new MouseEvent('contextmenu', {
			bubbles: true,
			cancelable: true,
			clientX: 5,
			clientY: 5
		})
	);
	flushSync();
	return [...document.querySelectorAll<HTMLElement>('[role="menuitem"]')];
}

const share = (items: HTMLElement[]) =>
	items.find((item) => item.textContent?.includes(m.share_action()));

describe('"Share" in the menu of a row', () => {
	it('is there with the permission, and opens the dialog on that file', () => {
		session.canCreateLinks = true;
		const items = menu();
		expect(items.length).toBeGreaterThan(0);
		share(items)!.click();
		expect(sharing.dialog).toEqual({
			mode: 'create',
			item: { id: 'f1', name: 'plan.txt', isDir: false }
		});
	});

	it('is not there without the permission', () => {
		session.canCreateLinks = false;
		const items = menu();
		expect(items.length).toBeGreaterThan(0);
		expect(share(items)).toBeUndefined();
	});
});
