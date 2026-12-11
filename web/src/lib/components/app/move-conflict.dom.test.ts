import { flushSync, mount, unmount } from 'svelte';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

const say = vi.hoisted(() => Object.assign(vi.fn(), { error: vi.fn() }));
vi.mock('svelte-sonner', () => ({ toast: say }));
vi.mock('$app/navigation', () => ({ goto: vi.fn() }));
vi.mock('$app/paths', () => ({ resolve: (route: string) => route }));

import { ApiError } from '#lib/api/client.ts';
import type { FileNode, MoveConflict } from '#lib/api/types.ts';
import { conflictPrompt } from '#lib/files/conflict.svelte.ts';
import { explorer } from '#lib/files/explorer.svelte.ts';
import type { FileEntry } from '#lib/files/model.ts';
import { moveEntries } from '#lib/files/move.ts';
import * as m from '#lib/paraglide/messages.js';
import ConflictDialog from './ConflictDialog.svelte';

/*
 * A move onto a taken name (#96): the upload's question, with the words of
 * a move, "Apply to all", Skip, the toasts and the focus given back.
 */

function entry(id: string, name: string): FileEntry {
	return {
		id,
		spaceId: 1,
		parentId: null,
		mime: 'text/plain',
		thumbnail: 'none',
		kind: 'text',
		name,
		bytes: 6,
		format: 'TXT',
		modifiedAt: new Date(0),
		createdAt: new Date(0)
	} as FileEntry;
}

const target = { id: 'dest', name: 'Dest' };

function taken(name: string): ApiError {
	const conflict: MoveConflict = { id: `there-${name}`, name, isDir: false, size: 5 };
	return new ApiError(422, 'validation', 'taken', { fields: { name: 'taken' }, conflict });
}

function node(id: string, name: string): FileNode {
	return { id, spaceId: 1, parentId: 'dest', name, isDir: false, size: 6 } as FileNode;
}

/**
 * explorer.move refuses each id without a choice; with one, it moves, and
 * "keep_both" gives "name (2).ext".
 */
function serverWithConflicts() {
	return vi
		.spyOn(explorer, 'move')
		.mockImplementation(async (id: string, _parent: string | null, choice?: string) => {
			const name = id + '.txt';
			if (!choice) throw taken(name);
			return node(id, choice === 'keep_both' ? `${id} (2).txt` : name);
		});
}

const dialog = () => document.querySelector<HTMLElement>('[role="dialog"][data-state="open"]');
const footer = () => [
	...(dialog()?.querySelectorAll<HTMLButtonElement>('[data-slot="dialog-footer"] button') ?? [])
];

async function settle() {
	for (let i = 0; i < 6; i++) {
		await Promise.resolve();
		flushSync();
		await new Promise((resolve) => setTimeout(resolve, 10));
	}
}

let host: object;
beforeEach(() => {
	host = mount(ConflictDialog, { target: document.body });
});
afterEach(() => {
	unmount(host);
	conflictPrompt.current = null;
	vi.restoreAllMocks();
	say.mockClear();
	say.error.mockClear();
	document.body.innerHTML = '';
});

describe('a move onto a taken name', () => {
	it('asks with the words of a move, and Keep both gives the final name', async () => {
		const move = serverWithConflicts();
		const done = moveEntries([entry('a', 'a.txt')], target);
		await settle();
		expect(dialog()?.textContent).toContain(m.conflict_incoming_move());
		expect(dialog()?.textContent).not.toContain(m.conflict_incoming());
		expect(dialog()?.textContent).toContain(m.conflict_title({ name: 'a.txt' }));
		// Focus starts on Keep both, the answer that loses nothing.
		expect(document.activeElement).toBe(footer()[1]);
		footer()[1].click();
		expect(await done).toBeNull();
		expect(move).toHaveBeenLastCalledWith('a', 'dest', 'keep_both');
		expect(say).toHaveBeenCalledWith(m.move_kept_as({ folder: 'Dest', name: 'a (2).txt' }));
	});

	it('Replace on one item says the old one is in the trash, with See the trash', async () => {
		serverWithConflicts();
		const done = moveEntries([entry('a', 'a.txt')], target);
		await settle();
		footer()[0].click();
		await done;
		const [text, options] = say.mock.calls.at(-1)!;
		expect(text).toBe(m.conflict_replaced({ name: 'a.txt' }));
		expect(options.action.label).toBe(m.conflict_open_trash());
	});

	it('Apply to all answers the three conflicts with one question', async () => {
		const move = serverWithConflicts();
		const ask = vi.spyOn(conflictPrompt, 'ask');
		const three = [entry('a', 'a.txt'), entry('b', 'b.txt'), entry('c', 'c.txt')];
		const done = moveEntries(three, target);
		await settle();
		expect(dialog()?.textContent).toContain(m.conflict_all_move({ count: 2 }));
		const all = dialog()!.querySelector<HTMLInputElement>('input[type="checkbox"]')!;
		all.click();
		flushSync();
		footer()[0].click();
		await done;
		expect(ask).toHaveBeenCalledTimes(1);
		expect(ask.mock.calls[0][2]).toBe('move');
		for (const id of ['a', 'b', 'c']) expect(move).toHaveBeenCalledWith(id, 'dest', 'replace');
		expect(say.mock.calls.at(-1)![0]).toBe(m.conflict_replaced_many({ count: 3 }));
	});

	it('Skip leaves the item where it is and says nothing', async () => {
		const move = serverWithConflicts();
		const done = moveEntries([entry('a', 'a.txt')], target);
		await settle();
		footer()[2].click();
		expect(await done).toBeNull();
		expect(move).toHaveBeenCalledTimes(1);
		expect(say).not.toHaveBeenCalled();
		expect(say.error).not.toHaveBeenCalled();
	});

	it('a move with no conflict keeps its toast with Undo', async () => {
		const move = vi.spyOn(explorer, 'move').mockResolvedValue(node('a', 'a.txt'));
		expect(await moveEntries([entry('a', 'a.txt')], target)).toBeNull();
		const [text, options] = say.mock.calls[0];
		expect(text).toBe(m.toast_moved({ folder: 'Dest' }));
		expect(options.action.label).toBe(m.action_undo());
		options.action.onClick();
		expect(move).toHaveBeenLastCalledWith('a', null);
		expect(dialog()).toBeNull();
	});

	it('gives the focus back to what had it, Escape counting as Skip', async () => {
		serverWithConflicts();
		const opener = document.createElement('button');
		opener.textContent = 'Move here';
		document.body.append(opener);
		opener.focus();
		const done = moveEntries([entry('a', 'a.txt'), entry('b', 'b.txt')], target);
		await settle();
		expect(dialog()).not.toBeNull();
		// Tab stays inside the question.
		expect(dialog()!.contains(document.activeElement)).toBe(true);
		document.activeElement!.dispatchEvent(
			new KeyboardEvent('keydown', { key: 'Escape', bubbles: true })
		);
		await settle();
		// The second conflict is asked in turn, then Skip again.
		expect(dialog()).not.toBeNull();
		footer()[2].click();
		await done;
		await settle();
		expect(dialog()).toBeNull();
		expect(document.activeElement).toBe(opener);
	});
});
