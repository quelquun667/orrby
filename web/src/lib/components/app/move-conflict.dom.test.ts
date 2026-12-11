import { flushSync, mount, unmount } from 'svelte';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

const say = vi.hoisted(() => Object.assign(vi.fn(), { error: vi.fn() }));
vi.mock('svelte-sonner', () => ({ toast: say }));
vi.mock('$app/navigation', () => ({ goto: vi.fn() }));
vi.mock('$app/paths', () => ({ resolve: (route: string) => route }));

import { ApiError } from '#lib/api/client.ts';
import type { FileNode, MoveConflict, Space } from '#lib/api/types.ts';
import { conflictPrompt } from '#lib/files/conflict.svelte.ts';
import { fileErrorMessage } from '#lib/files/errors.ts';
import { explorer, files } from '#lib/files/explorer.svelte.ts';
import type { FileEntry } from '#lib/files/model.ts';
import { moveEntries } from '#lib/files/move.ts';
import * as m from '#lib/paraglide/messages.js';
import { shell } from '#lib/shell/shell.svelte.ts';
import ConflictDialog from './ConflictDialog.svelte';
import MoveDialog from './MoveDialog.svelte';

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
		kind: 'doc',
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

/** The rows of the explorer, as the page draws them: what the focus can land on. */
function drawList(ids: string[]): Record<string, HTMLButtonElement> {
	const list = document.createElement('section');
	list.setAttribute('data-file-list', '');
	list.tabIndex = -1;
	const rows: Record<string, HTMLButtonElement> = {};
	for (const id of ids) {
		const row = document.createElement('button');
		row.setAttribute('data-entry-id', id);
		list.append(row);
		rows[id] = row;
	}
	document.body.append(list);
	files.setEntries(ids.map((id) => entry(id, id + '.txt')));
	return rows;
}

/** What `explorer.move` does to the page when it works: the row leaves the list. */
function rowLeaves(id: string) {
	document.querySelector(`[data-entry-id="${id}"]`)?.remove();
}

const later = (ms: number) => new Promise((resolve) => setTimeout(resolve, ms));

let host: object;
beforeEach(() => {
	host = mount(ConflictDialog, { target: document.body });
});
afterEach(async () => {
	// The focus of the move that just ended is placed after a short delay (move.ts): let it pass.
	await later(300);
	unmount(host);
	conflictPrompt.current = null;
	files.setEntries([]);
	shell.moving = null;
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
		expect(move).toHaveBeenLastCalledWith('a', 'dest', 'keep_both', undefined);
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
		for (const id of ['a', 'b', 'c']) {
			expect(move).toHaveBeenCalledWith(id, 'dest', 'replace', `there-${id}.txt`);
		}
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

describe('the question of a move', () => {
	it('calls onAsk once, before the first question, and not for a move without conflict', async () => {
		serverWithConflicts();
		const onAsk = vi.fn(() => expect(dialog()).toBeNull());
		const done = moveEntries([entry('a', 'a.txt'), entry('b', 'b.txt')], target, { onAsk });
		await settle();
		expect(onAsk).toHaveBeenCalledTimes(1);
		footer()[2].click();
		await settle();
		footer()[2].click();
		await done;
		expect(onAsk).toHaveBeenCalledTimes(1);

		vi.restoreAllMocks();
		vi.spyOn(explorer, 'move').mockResolvedValue(node('a', 'a.txt'));
		const quiet = vi.fn();
		await moveEntries([entry('a', 'a.txt')], target, { onAsk: quiet });
		expect(quiet).not.toHaveBeenCalled();
	});

	it('Replace names the item the question showed (replaceId)', async () => {
		const move = serverWithConflicts();
		const done = moveEntries([entry('a', 'a.txt')], target);
		await settle();
		footer()[0].click();
		await done;
		expect(move).toHaveBeenLastCalledWith('a', 'dest', 'replace', 'there-a.txt');
	});

	it('Keep both sends no replaceId', async () => {
		const move = serverWithConflicts();
		const done = moveEntries([entry('a', 'a.txt')], target);
		await settle();
		footer()[1].click();
		await done;
		expect(move).toHaveBeenLastCalledWith('a', 'dest', 'keep_both', undefined);
	});

	it('asks again for the item that holds the name now (409 conflict_changed)', async () => {
		const newer: MoveConflict = { id: 'there-newer', name: 'a.txt', isDir: true, size: 0 };
		const move = vi
			.spyOn(explorer, 'move')
			.mockImplementation(async (id, _parent, choice, replaceId) => {
				if (!choice) throw taken('a.txt');
				if (choice === 'replace' && replaceId === 'there-a.txt') {
					throw new ApiError(409, 'conflict_changed', 'changed', { conflict: newer });
				}
				return node(id, 'a.txt');
			});
		const done = moveEntries([entry('a', 'a.txt')], target);
		await settle();
		footer()[0].click();
		await settle();
		// The question is back, now about a folder, and nothing was said yet.
		expect(dialog()?.textContent).toContain(m.conflict_title({ name: 'a.txt' }));
		expect(dialog()?.textContent).toContain(m.conflict_folder_warning({ name: 'a.txt' }));
		expect(say).not.toHaveBeenCalled();
		footer()[0].click();
		expect(await done).toBeNull();
		expect(move).toHaveBeenLastCalledWith('a', 'dest', 'replace', 'there-newer');
		expect(say.mock.calls.at(-1)![0]).toBe(m.conflict_replaced({ name: 'a.txt' }));
	});

	it('Skip on the new question leaves the item where it is', async () => {
		const newer: MoveConflict = { id: 'there-newer', name: 'a.txt', isDir: false, size: 3 };
		vi.spyOn(explorer, 'move').mockImplementation(async (_id, _parent, choice) => {
			if (!choice) throw taken('a.txt');
			throw new ApiError(409, 'conflict_changed', 'changed', { conflict: newer });
		});
		const done = moveEntries([entry('a', 'a.txt')], target);
		await settle();
		footer()[0].click();
		await settle();
		footer()[2].click();
		expect(await done).toBeNull();
		expect(say).not.toHaveBeenCalled();
		expect(say.error).not.toHaveBeenCalled();
	});

	it('opens for a refusal that carries the item, and not for one that does not', async () => {
		// A name taken by an item the list shows: the question (the server now fills `conflict`).
		serverWithConflicts();
		const done = moveEntries([entry('a', 'a.txt')], target);
		await settle();
		expect(dialog()).not.toBeNull();
		footer()[2].click();
		await done;
		vi.restoreAllMocks();
		// Taken, but nothing to show: the reason in words, no question.
		vi.spyOn(explorer, 'move').mockRejectedValue(
			new ApiError(422, 'validation', 'taken', { fields: { name: 'taken' } })
		);
		const failure = await moveEntries([entry('b', 'b.txt')], target);
		expect(failure).toBe(
			fileErrorMessage(
				new ApiError(422, 'validation', 'taken', { fields: { name: 'taken' } })
			)
		);
		expect(failure).not.toBeNull();
		expect(dialog()).toBeNull();
	});
});

describe('the focus after a move', () => {
	function serverThatMoves(conflicts: Set<string>) {
		return vi
			.spyOn(explorer, 'move')
			.mockImplementation(async (id: string, _parent: string | null, choice?: string) => {
				if (conflicts.has(id) && !choice) throw taken(id + '.txt');
				rowLeaves(id);
				return node(id, id + '.txt');
			});
	}

	it('goes to the next row when a plain move took the row away', async () => {
		const rows = drawList(['a', 'b', 'c']);
		rows.a.focus();
		serverThatMoves(new Set());
		await moveEntries([entry('a', 'a.txt')], target);
		await later(350);
		expect(document.activeElement).toBe(rows.b);
	});

	it('goes to the next row after Replace, the row it started from being gone', async () => {
		const rows = drawList(['a', 'b', 'c']);
		rows.a.focus();
		serverThatMoves(new Set(['a']));
		const done = moveEntries([entry('a', 'a.txt')], target, { opener: rows.a });
		await settle();
		footer()[0].click();
		await done;
		await later(350);
		expect(document.activeElement).toBe(rows.b);
	});

	it('goes to the next row after Keep both', async () => {
		const rows = drawList(['a', 'b', 'c']);
		rows.a.focus();
		serverThatMoves(new Set(['a']));
		const done = moveEntries([entry('a', 'a.txt')], target, { opener: rows.a });
		await settle();
		footer()[1].click();
		await done;
		await later(350);
		expect(document.activeElement).toBe(rows.b);
	});

	it('goes to the row before it when the last row moved', async () => {
		const rows = drawList(['a', 'b', 'c']);
		rows.c.focus();
		serverThatMoves(new Set());
		await moveEntries([entry('c', 'c.txt')], target);
		await later(350);
		expect(document.activeElement).toBe(rows.b);
	});

	it('skips the other moved rows when it looks for a neighbour', async () => {
		const rows = drawList(['a', 'b', 'c']);
		rows.a.focus();
		serverThatMoves(new Set());
		await moveEntries([entry('a', 'a.txt'), entry('b', 'b.txt')], target);
		await later(350);
		expect(document.activeElement).toBe(rows.c);
	});

	it('stays on the row that was skipped', async () => {
		const rows = drawList(['a', 'b']);
		rows.a.focus();
		serverThatMoves(new Set(['a']));
		const done = moveEntries([entry('a', 'a.txt')], target, { opener: rows.a });
		await settle();
		footer()[2].click();
		await done;
		await later(350);
		expect(document.activeElement).toBe(rows.a);
	});

	it('goes back to the skipped row when what had the focus is gone', async () => {
		const rows = drawList(['a', 'b']);
		serverThatMoves(new Set(['a']));
		// The menu that started the move is gone: no opener to give the focus back to.
		const gone = document.createElement('button');
		const done = moveEntries([entry('a', 'a.txt')], target, { opener: gone });
		await settle();
		footer()[2].click();
		await done;
		await later(350);
		expect(document.activeElement).toBe(rows.a);
	});

	it('goes to the list when no row is left', async () => {
		const rows = drawList(['a']);
		rows.a.focus();
		serverThatMoves(new Set());
		await moveEntries([entry('a', 'a.txt')], target);
		await later(350);
		expect(document.activeElement).toBe(document.querySelector('[data-file-list]'));
	});

	it('never leaves the focus on the page when the opener is gone', async () => {
		const rows = drawList(['a', 'b']);
		rows.a.focus();
		serverThatMoves(new Set(['a']));
		const done = moveEntries([entry('a', 'a.txt')], target, { opener: rows.a });
		await settle();
		footer()[0].click();
		await done;
		await later(350);
		expect(document.activeElement).not.toBe(document.body);
	});
});

describe('the focus delay of a move gives way to a window opened since', () => {
	it('leaves the focus in a window (Rename, say) opened while the delay runs', async () => {
		const rows = drawList(['a', 'b']);
		rows.a.focus();
		vi.spyOn(explorer, 'move').mockImplementation(async (id: string) => {
			rowLeaves(id);
			return node(id, id + '.txt');
		});
		await moveEntries([entry('a', 'a.txt')], target);
		const rename = document.createElement('input');
		document.body.append(rename);
		rename.focus();
		await later(350);
		expect(document.activeElement).toBe(rename);
	});

	it('leaves the focus in the question of a second move opened while the delay runs', async () => {
		const rows = drawList(['a', 'b', 'c']);
		rows.a.focus();
		vi.spyOn(explorer, 'move').mockImplementation(
			async (id: string, _parent: string | null, choice?: string) => {
				if (id === 'b' && !choice) throw taken('b.txt');
				rowLeaves(id);
				return node(id, id + '.txt');
			}
		);
		await moveEntries([entry('a', 'a.txt')], target);
		const second = moveEntries([entry('b', 'b.txt')], target, { opener: rows.b });
		await settle();
		expect(dialog()).not.toBeNull();
		await later(350);
		expect(dialog()?.contains(document.activeElement)).toBe(true);
		footer()[0].click();
		await second;
	});
});

describe('a "Replace" that fails on the server', () => {
	/** Asks, then answers "Replace"; the move with that choice fails with `failure`. */
	async function replaceFailing(failure: ApiError) {
		const move = vi.spyOn(explorer, 'move').mockImplementation(async (_id, _parent, choice) => {
			if (!choice) throw taken('a.txt');
			throw failure;
		});
		const invalidate = vi.spyOn(explorer, 'invalidate').mockImplementation(() => {});
		const done = moveEntries([entry('a', 'a.txt')], target);
		await settle();
		footer()[0].click();
		return { move, invalidate, result: await done };
	}

	it('refreshes the folder and says the replaced item may be in the trash', async () => {
		const { invalidate, result } = await replaceFailing(new ApiError(500, 'internal', 'oops'));
		// The message comes with the way to the trash, not as the failure the dialog shows.
		expect(result).toBeNull();
		expect(invalidate).toHaveBeenCalledWith({ spaceId: 1, parentId: 'dest' });
		const [message, options] = say.error.mock.calls.at(-1)!;
		expect(message).toBe(m.move_failed_replacing({ name: 'a.txt' }));
		expect(options.action.label).toBe(m.conflict_open_trash());
		options.action.onClick();
		expect(say.mock.calls).toHaveLength(0);
	});

	it('does the same when the server does not answer', async () => {
		const { invalidate } = await replaceFailing(new ApiError(0, 'network', 'offline'));
		expect(invalidate).toHaveBeenCalledTimes(1);
		expect(say.error.mock.calls.at(-1)![0]).toBe(m.move_failed_replacing({ name: 'a.txt' }));
	});

	it('keeps the plain reason for a refusal given before the trash', async () => {
		const forbidden = new ApiError(403, 'forbidden', 'no');
		const { invalidate, result } = await replaceFailing(forbidden);
		expect(result).toBe(fileErrorMessage(forbidden));
		expect(invalidate).not.toHaveBeenCalled();
		expect(say.error).not.toHaveBeenCalled();
	});
});

describe('"Move to..." and the question', () => {
	const space = { id: 1, kind: 'personal', name: 'Mine' } as Space;

	it('closes before the first question, tells a later refusal in a toast', async () => {
		const row = (id: string) => ({ ...entry(id, id + '.txt'), parentId: 'src' }) as FileEntry;
		files.setEntries([row('a'), row('b')]);
		explorer.space = space;
		vi.spyOn(explorer.api, 'listRoot').mockResolvedValue({
			space,
			folder: null,
			path: [],
			access: 'write',
			children: []
		} as never);
		const opener = document.createElement('button');
		document.body.append(opener);
		opener.focus();
		const dlg = mount(MoveDialog, { target: document.body });
		shell.moving = { id: 'a', ids: ['a', 'b'], opener };
		await settle();
		const moveHere = () =>
			[
				...document.querySelectorAll<HTMLButtonElement>(
					'[data-slot="dialog-footer"] button'
				)
			].at(-1)!;
		expect(moveHere().disabled).toBe(false);
		vi.spyOn(explorer, 'move').mockImplementation(async (_id, _parent, choice) => {
			if (!choice) throw taken('a.txt');
			throw new ApiError(403, 'forbidden', 'no');
		});
		moveHere().click();
		await settle();
		// The question is alone: the choice of folder is gone.
		expect(shell.moving).toBeNull();
		const open = document.querySelectorAll('[role="dialog"][data-state="open"]');
		expect(open).toHaveLength(1);
		expect(open[0].textContent).toContain(m.conflict_title({ name: 'a.txt' }));
		expect(open[0].textContent).not.toContain(m.action_move_here());
		// Apply to all would settle both: answer each.
		footer()[0].click();
		await settle();
		footer()[0].click();
		await settle();
		expect(say.error).toHaveBeenCalledWith(m.err_file_forbidden());
		unmount(dlg);
		explorer.space = null;
	});
});
