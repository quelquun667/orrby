import { afterEach, describe, expect, it, vi } from 'vitest';
import { api } from '#lib/api/index.ts';
import type { AdminAddon, AdminAddonsResponse } from '#lib/api/types.ts';
import { session } from '#lib/auth/session.svelte.ts';
import { AddonEditor, type EditorScope } from './addon-editor.svelte.ts';
import type { AddonsList } from './admin-list.svelte.ts';

/*
 * The editor of Administration > Components on its own (1.13.0): what it
 * sends, in which order, and only for the components of its scope (the page
 * of a component takes its own id; the catalogue only adds).
 */

function addon(id: string, state: AdminAddon['state']): AdminAddon {
	return {
		id,
		nameKey: `addon_${id}_name`,
		descriptionKey: `addon_${id}_description`,
		version: '1.0.0',
		state,
		lastError: null,
		idleCost: { memoryBytes: 0, tasks: 0 },
		needsTools: false,
		addedAt: state === null ? null : '2026-12-01T10:00:00Z',
		audience: 'people',
		access: { everyone: true, users: [], groups: [], people: 3 }
	};
}

const nobody = { everyone: false, users: [], groups: [] };
const history = addon('history', 'added');
const notes = addon('notes', null);

/** A list that answers what it is given, without effects (the editor only reads and writes it). */
function fakeList(addons: AdminAddon[]): AddonsList {
	const list: AdminAddonsResponse = {
		addons,
		toolsAvailable: true,
		toolsChecking: false,
		toolsUnneeded: false
	};
	return {
		list,
		gone: false,
		resetPolls: () => {},
		expired: async () => {},
		reread: async () => list
	} as unknown as AddonsList;
}

/** Records the writes, in order, with their id. */
function spyWrites() {
	const calls: string[] = [];
	vi.spyOn(session, 'refreshAddons').mockResolvedValue(true);
	vi.spyOn(api, 'saveAddonAccess').mockImplementation(async (id) => {
		calls.push(`access ${id}`);
		return { access: { everyone: false, users: [], groups: [], people: 0 } } as never;
	});
	vi.spyOn(api, 'applyAddons').mockImplementation(async (request) => {
		calls.push(`apply ${request.changes.map((c) => `${c.action} ${c.id}`).join(',')}`);
		return fakeList([history, { ...notes, state: 'added' }]).list!;
	});
	vi.spyOn(api, 'saveAddonSettings').mockImplementation(async (id) => {
		calls.push(`settings ${id}`);
		return {} as never;
	});
	return calls;
}

const valid = { body: { keepDays: 30 }, errors: {} };
const everything: EditorScope = { ids: () => true, actions: ['add', 'remove', 'erase'] };

afterEach(() => vi.restoreAllMocks());

describe('AddonEditor.save', () => {
	it('sends the lists first, then the adds and removals, then the settings', async () => {
		const calls = spyWrites();
		const editor = new AddonEditor(fakeList([history, notes]), everything);
		editor.configure('history', valid);
		editor.add(notes);
		editor.setList(history, nobody);
		expect(editor.total).toBe(3);
		await editor.save();
		expect(calls).toEqual(['access history', 'apply add notes', 'settings history']);
		expect(editor.total).toBe(0);
	});

	it('sends no settings when the apply fails, and keeps everything pending', async () => {
		const calls = spyWrites();
		vi.mocked(api.applyAddons).mockRejectedValue(new TypeError('network'));
		const editor = new AddonEditor(fakeList([history, notes]), everything);
		editor.configure('history', valid);
		editor.add(notes);
		await editor.save();
		expect(calls).toEqual([]);
		expect(editor.failure).not.toBeNull();
		expect(editor.total).toBe(2);
	});
});

describe('the scope of an editor', () => {
	it('holds and sends the changes of its own component only', async () => {
		const calls = spyWrites();
		const page = new AddonEditor(fakeList([history, notes]), {
			ids: (id) => id === 'history',
			actions: ['remove', 'erase']
		});
		page.configure('notes', valid);
		page.setList(notes, nobody);
		page.add(notes);
		expect(page.askRemove(notes)).toBe(false);
		expect(page.total).toBe(0);
		page.configure('history', valid);
		expect(page.total).toBe(1);
		await page.save();
		expect(calls).toEqual(['settings history']);
	});

	it('does only the actions of its scope', () => {
		spyWrites();
		const catalogue = new AddonEditor(fakeList([history, notes]), {
			ids: () => true,
			actions: ['add']
		});
		expect(catalogue.askRemove(history)).toBe(false);
		expect(catalogue.removing).toBeNull();
		catalogue.add(notes);
		expect(catalogue.choices).toEqual({ notes: { action: 'add' } });

		const page = new AddonEditor(fakeList([history, notes]), {
			ids: (id) => id === 'notes',
			actions: ['remove', 'erase']
		});
		page.add(notes);
		expect(page.total).toBe(0);
	});
});
