import { goto } from '$app/navigation';
import { resolve } from '$app/paths';
import { toast } from 'svelte-sonner';
import {
	action_undo,
	conflict_open_trash,
	conflict_replaced,
	conflict_replaced_many,
	move_failed_replacing,
	move_failed_replacing_many,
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
import { explorer, files } from './explorer.svelte.ts';
import { neighbourAfterRemoval, type FileEntry } from './model.ts';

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

/** The dialogs have closed by then (their exit animation is 200 ms, files.svelte.ts, LEAVE_MS). */
const FOCUS_MS = 250;

export type MovingEntry = Pick<
	FileEntry,
	'id' | 'parentId' | 'name' | 'kind' | 'bytes' | 'spaceId'
>;

/** The item a refused move names, when the refusal is a taken name. */
export function takenBy(error: unknown): MoveConflict | null {
	if (!(error instanceof ApiError) || error.code !== 'validation') return null;
	return error.fields?.name === 'taken' && error.conflict ? error.conflict : null;
}

/**
 * The item that holds the name now, when "Replace" named another one: 409
 * `conflict_changed` (`replaceId` is no longer the item with that name), with
 * the current item in `conflict`. The question is asked again for it.
 */
export function changedTo(error: unknown): MoveConflict | null {
	if (!(error instanceof ApiError) || error.status !== 409) return null;
	if (error.code !== 'conflict_changed') return null;
	return error.conflict ?? null;
}

/**
 * A "Replace" that failed without the server refusing it (a 5xx, or no answer):
 * the replaced item may be in the trash already, so the failure says so. A 4xx
 * is a refusal given before the trash, and nothing was replaced.
 */
function mayHaveReplaced(error: unknown): boolean {
	return !(error instanceof ApiError) || error.status >= 500 || error.code === 'network';
}

const onConflict = { replace: 'replace', keep: 'keep_both' } as const;

/** How many times one name is asked again when it keeps changing hands. */
const MAX_ASKS = 3;

export interface MoveOptions {
	/**
	 * Called once, just before the first question: a dialog that chose the
	 * target closes itself, so the question is not asked above it.
	 */
	onAsk?: () => void;
	/** What had the focus when the move started, given back after the questions. */
	opener?: HTMLElement | null;
	/**
	 * Called once for each entry whose move ended: with `null` when it moved,
	 * with the error when it did not. A skipped entry is not reported (the
	 * clipboard keeps what a Cut-Paste did not move, #98).
	 */
	onResult?: (entry: MovingEntry, error: unknown | null) => void;
	/**
	 * True for an error the caller says in its own words: the move then adds no
	 * failure message of its own for it (a cut whose source is gone, #98).
	 */
	announced?: (error: unknown) => boolean;
}

/**
 * Moves entries into a folder (`id: null` is the space root), asking about
 * each name taken there, then says what happened in toasts: an Undo for the
 * plain moves, "See the trash" for the replaced items, the final names for
 * "Keep both". Returns the first reason in words when a move fails.
 */
export async function moveEntries(
	entries: readonly MovingEntry[],
	target: { id: string | null; name: string },
	options: MoveOptions = {}
): Promise<string | null> {
	const moved: MovingEntry[] = [];
	const asked: { entry: MovingEntry; conflict: Conflict }[] = [];
	let failure: string | null = null;
	// Where the focus goes if the row it was on leaves the list.
	const neighbour = neighbourOf(entries);
	let announced = false;
	const ask = (conflict: Conflict, remaining: number) => {
		if (!announced) {
			announced = true;
			options.onAsk?.();
		}
		return conflictPrompt.ask(conflict, remaining, 'move', options.opener);
	};
	for (const entry of entries) {
		try {
			await explorer.move(entry.id, target.id);
			moved.push(entry);
			options.onResult?.(entry, null);
		} catch (error) {
			const existing = takenBy(error);
			if (existing) asked.push({ entry, conflict: conflictOf(entry, existing) });
			else {
				if (!options.announced?.(error)) failure ??= fileErrorMessage(error);
				options.onResult?.(entry, error);
			}
		}
	}
	const replaced: string[] = [];
	// Names whose "Replace" failed after the item there may have gone to the trash.
	const unsure: string[] = [];
	const kept: string[] = [];
	if (asked.length > 0) {
		const answers = await collectAnswers(
			asked.map((a) => a.conflict),
			ask
		);
		for (const { entry, conflict: first } of asked) {
			let conflict = first;
			let choice: Choice = answers.get(conflict.incoming.name) ?? 'skip';
			for (let tries = 1; choice !== 'skip'; tries++) {
				try {
					const node = await explorer.move(
						entry.id,
						target.id,
						onConflict[choice],
						// "Replace" is for the item the question showed.
						choice === 'replace' ? conflict.existing.id : undefined
					);
					if (choice === 'replace') replaced.push(conflict.existing.name);
					else kept.push(node?.name ?? entry.name);
					options.onResult?.(entry, null);
					break;
				} catch (error) {
					const now = changedTo(error);
					if (!now || tries >= MAX_ASKS) {
						if (choice === 'replace' && mayHaveReplaced(error)) unsure.push(entry.name);
						else if (!options.announced?.(error)) failure ??= fileErrorMessage(error);
						options.onResult?.(entry, error);
						break;
					}
					// Another item holds the name now: the person is asked about that one.
					conflict = conflictOf(entry, now);
					choice = (await ask(conflict, 0)).choice;
				}
			}
		}
		if (replaced.length > 0 || unsure.length > 0) {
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
	if (unsure.length > 0) {
		// Said here, with the way to the trash, not in the failure the caller shows.
		toast.error(
			unsure.length === 1
				? move_failed_replacing({ name: unsure[0] })
				: move_failed_replacing_many({ count: unsure.length }),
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
	focusAfterMove(entries, neighbour);
	return failure;
}

function conflictOf(entry: MovingEntry, existing: MoveConflict): Conflict {
	return {
		incoming: {
			name: entry.name,
			isDir: entry.kind === 'folder',
			size: entry.kind === 'folder' ? 0 : entry.bytes
		},
		existing
	};
}

/** The row next to the first moved one, outside the move: where the focus goes if it leaves. */
function neighbourOf(entries: readonly MovingEntry[]): string | null {
	if (entries.length === 0) return null;
	const going = new Set(entries.map((entry) => entry.id));
	const ids = files.visible
		.map((entry) => entry.id)
		.filter((id) => id === entries[0].id || !going.has(id));
	return neighbourAfterRemoval(ids, entries[0].id);
}

/**
 * After a move the focus is never left on the page: the dialogs that had it
 * are closed and the row that had it may be gone. Once they have closed, a
 * focus lost to the page goes to the first row that stayed (a skipped one),
 * else to the row next to the moved ones, else to the list.
 */
function focusAfterMove(entries: readonly MovingEntry[], neighbour: string | null): void {
	if (typeof document === 'undefined') return;
	setTimeout(() => {
		const active = document.activeElement;
		if (active && active !== document.body && active.isConnected) return;
		const row = (id: string | null) =>
			id === null
				? null
				: document.querySelector<HTMLElement>(`[data-entry-id="${CSS.escape(id)}"]`);
		const stayed = entries.find((entry) => row(entry.id) !== null);
		(
			row(stayed?.id ?? null) ??
			row(neighbour) ??
			document.querySelector<HTMLElement>('[data-file-list]')
		)?.focus();
	}, FOCUS_MS);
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
