import { flushSync, mount, unmount, type Component } from 'svelte';
import type { Space } from '#lib/api/types.ts';
import { clipboard } from '#lib/files/clipboard.svelte.ts';
import { explorer, files } from '#lib/files/explorer.svelte.ts';
import type { FileEntry } from '#lib/files/model.ts';

/* What the menu tests of the file list share (#98): rows, a folder on screen, a menu opened. */

export function entry(id: string, name: string, kind: FileEntry['kind'] = 'doc'): FileEntry {
	return {
		id,
		spaceId: 1,
		parentId: null,
		mime: kind === 'folder' ? '' : 'text/plain',
		thumbnail: 'none',
		kind,
		name,
		bytes: 1,
		format: '',
		modifiedAt: new Date(0),
		createdAt: new Date(0)
	};
}

const mounted: object[] = [];

/** A folder open and ready in the space 1, written to unless `access` says otherwise. */
export function openFolder(
	rows: FileEntry[],
	access: 'read' | 'write' | 'drop' = 'write',
	collection: 'recent' | 'favorites' | null = null
): void {
	explorer.space = { id: 1, kind: 'personal', name: 'Alex' } as Space;
	explorer.folder = null;
	explorer.access = collection ? 'read' : access;
	explorer.collection = collection;
	explorer.status = 'ready';
	files.setEntries(rows);
}

export function render(component: Component<never>, props: object = {}): HTMLElement {
	const target = document.createElement('div');
	document.body.append(target);
	mounted.push(mount(component as Component<object>, { target, props }));
	flushSync();
	return target;
}

export function cleanUp(): void {
	for (const component of mounted.splice(0)) void unmount(component);
	document.body.innerHTML = '';
	clipboard.clear();
	files.clearChecked();
	files.setEntries([]);
	explorer.collection = null;
	explorer.access = 'write';
	explorer.space = null;
}

/** A right click (or the Menu key's own event) on an element. */
export function contextMenuOn(element: Element): void {
	element.dispatchEvent(
		new MouseEvent('contextmenu', { bubbles: true, cancelable: true, clientX: 5, clientY: 5 })
	);
	flushSync();
}

export function menuItems(): HTMLElement[] {
	return [...document.querySelectorAll<HTMLElement>('[role="menuitem"]')];
}

export function menuTexts(): string[] {
	return menuItems().map((item) => (item.textContent ?? '').trim());
}
