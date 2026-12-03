import { flushSync, mount, unmount } from 'svelte';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import type { EntryLevel, FileNode, Space } from '#lib/api/types.ts';
import { canChange, canUpload, explorer } from '#lib/files/explorer.svelte.ts';
import * as m from '#lib/paraglide/messages.js';
import { overwriteGetLocale } from '#lib/paraglide/runtime.js';
import SpaceBanner from './SpaceBanner.svelte';

vi.mock('$app/paths', () => ({ resolve: (path: string) => path }));

/*
 * A team space whose root is closed to the person, listed for a folder below
 * it that is open to them (#321): the root says, in small print, that it shows
 * only their folders, and nothing can be changed or sent there or in a folder
 * on the way down.
 */
const space = (access: EntryLevel): Space => ({
	id: 7,
	kind: 'shared',
	name: 'Company',
	readOnly: false,
	access,
	usedBytes: null,
	quotaBytes: null,
	history: false
});
const passage = { id: 'n1', name: 'Services', isDir: true } as FileNode;

let instance: object | null = null;

function show(access: EntryLevel, folder: FileNode | null) {
	explorer.space = space(access);
	explorer.access = access;
	explorer.folder = folder;
	instance = mount(SpaceBanner, { target: document.body });
	flushSync();
}
const note = () => document.querySelector('[data-slot="passage-note"]');

beforeEach(() => overwriteGetLocale(() => 'fr'));
afterEach(() => {
	if (instance) void unmount(instance);
	instance = null;
	explorer.space = null;
	explorer.folder = null;
	explorer.access = 'write';
	document.body.innerHTML = '';
});

describe('the root of a space closed to the person', () => {
	it('says that only their folders are shown', () => {
		show('none', null);
		expect(note()?.textContent).toContain(m.space_passage_note());
		expect(m.space_passage_note()).toBe(
			'Vous ne voyez que les dossiers qui vous sont ouverts.'
		);
	});

	it('says it at the root only, not in a folder on the way down', () => {
		show('none', passage);
		expect(note()).toBeNull();
	});

	it('says nothing at a root the person opens', () => {
		show('read', null);
		expect(note()).toBeNull();
	});

	it('offers no change and no upload at the root or in a passage', () => {
		for (const kind of ['shared', 'mounted'] as const) {
			expect(canChange('none', kind, space('none'))).toBe(false);
			expect(canUpload('none', kind, space('none'))).toBe(false);
		}
		expect(canUpload('drop', 'shared', space('drop'))).toBe(true);
		expect(canUpload('read', 'shared', space('read'))).toBe(false);
	});
});
