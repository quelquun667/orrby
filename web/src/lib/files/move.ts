import { goto } from '$app/navigation';
import { resolve } from '$app/paths';
import { toast } from 'svelte-sonner';
import {
	action_undo,
	conflict_open_trash,
	conflict_replaced,
	conflict_replaced_many,
	move_kept_as,
	move_kept_as_many,
	toast_moved,
	toast_moved_many
} from '#lib/paraglide/messages.js';
import { ApiError } from '#lib/api/client.ts';
import type { MoveConflict } from '#lib/api/types.ts';
import { conflictPrompt } from './conflict.svelte.ts';
import { collectAnswers, type Choice, type Conflict } from './conflicts.ts';
import { fileErrorMessage } from './errors.ts';
import { explorer } from './explorer.svelte.ts';
import type { FileEntry } from './model.ts';

/*
 * Moving one or more entries into a folder (#96). A name already taken there
 * asks the same question as an upload, "Replace, Keep both or Skip", with
 * "Apply to all" for the other conflicts of the move; the server tells which
 * item holds the name (`ApiError.conflict`), so nothing is read beforehand.
 */

/** How long the "moved" toast waits for an Undo (actions.ts, UNDO_MS). */
const UNDO_MS = 5000;

/** How long the "replaced" toast waits for a click on "See the trash" (actions.ts, REPLACED_MS). */
const REPLACED_MS = 8000;

export type MovingEntry = Pick<
	FileEntry,
	'id' | 'parentId' | 'name' | 'kind' | 'bytes' | 'spaceId'
>;

/** The item a refused move names, when the refusal is a taken name. */
export function takenBy(error: unknown): MoveConflict | null {
	if (!(error instanceof ApiError) || error.code !== 'validation') return null;
	return error.fields?.name === 'taken' && error.conflict ? error.conflict : null;
}

const onConflict = { replace: 'replace', keep: 'keep_both' } as const;

/**
 * Moves entries into a folder (`id: null` is the space root), asking about
 * each name taken there, then says what happened in toasts: an Undo for the
 * plain moves, "See the trash" for the replaced items, the final names for
 * "Keep both". Returns the first reason in words when a move fails.
 */
export async function moveEntries(
	entries: readonly MovingEntry[],
	target: { id: string | null; name: string }
): Promise<string | null> {
	const moved: MovingEntry[] = [];
	const asked: { entry: MovingEntry; conflict: Conflict }[] = [];
	let failure: string | null = null;
	for (const entry of entries) {
		try {
			await explorer.move(entry.id, target.id);
			moved.push(entry);
		} catch (error) {
			const existing = takenBy(error);
			if (existing) {
				const incoming = {
					name: entry.name,
					isDir: entry.kind === 'folder',
					size: entry.kind === 'folder' ? 0 : entry.bytes
				};
				asked.push({ entry, conflict: { incoming, existing } });
			} else failure ??= fileErrorMessage(error);
		}
	}
	const replaced: string[] = [];
	const kept: string[] = [];
	if (asked.length > 0) {
		const answers = await collectAnswers(
			asked.map((a) => a.conflict),
			(conflict, remaining) => conflictPrompt.ask(conflict, remaining, 'move')
		);
		for (const { entry, conflict } of asked) {
			const choice: Choice = answers.get(conflict.incoming.name) ?? 'skip';
			if (choice === 'skip') continue;
			try {
				const node = await explorer.move(entry.id, target.id, onConflict[choice]);
				if (choice === 'replace') replaced.push(conflict.existing.name);
				else kept.push(node?.name ?? entry.name);
			} catch (error) {
				failure ??= fileErrorMessage(error);
			}
		}
		if (replaced.length > 0) {
			explorer.invalidate({ spaceId: entries[0].spaceId, parentId: target.id });
		}
	}
	sayMoved(moved, target);
	if (replaced.length > 0) {
		toast(
			replaced.length === 1
				? conflict_replaced({ name: replaced[0] })
				: conflict_replaced_many({ count: replaced.length }),
			{
				duration: REPLACED_MS,
				action: {
					label: conflict_open_trash(),
					onClick: () => void goto(resolve('/(app)/trash'))
				}
			}
		);
	}
	if (kept.length > 0) {
		toast(
			kept.length === 1
				? move_kept_as({ folder: target.name, name: kept[0] })
				: move_kept_as_many({
						count: kept.length,
						folder: target.name,
						names: kept.join(', ')
					})
		);
	}
	return failure;
}

/** The toast of the plain moves, with an Undo that puts each back. */
function sayMoved(moved: readonly MovingEntry[], target: { name: string }): void {
	if (moved.length === 0) return;
	toast(
		moved.length === 1
			? toast_moved({ folder: target.name })
			: toast_moved_many({ count: moved.length, folder: target.name }),
		{
			duration: UNDO_MS,
			action: {
				label: action_undo(),
				onClick: () =>
					void Promise.all(
						moved.map((entry) => explorer.move(entry.id, entry.parentId))
					).catch((error) => toast.error(fileErrorMessage(error)))
			}
		}
	);
}
