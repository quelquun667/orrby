import { tick } from 'svelte';
import { goto } from '$app/navigation';
import { resolve } from '$app/paths';
import { toast } from 'svelte-sonner';
import { ApiError } from '#lib/api/client.ts';
import type { CopyChoice, CopyConflict, FileNode, Task } from '#lib/api/types.ts';
import {
	activity_too_many,
	clip_note_copy_here,
	clip_note_folders,
	clip_note_gone,
	clip_note_open_folder,
	clip_note_other_space,
	conflict_open_trash,
	conflict_replaced,
	conflict_replaced_many,
	copy_done,
	copy_done_many,
	copy_err_forbidden,
	copy_err_inside,
	copy_err_quota,
	copy_err_too_large,
	copy_started,
	task_files_copy_err_no_space
} from '#lib/paraglide/messages.js';
import { getLocale } from '#lib/i18n/locale.ts';
import { activity } from '#lib/tasks/activity.svelte.ts';
import { isActive } from '#lib/tasks/model.ts';
import type { UploadTarget } from '#lib/upload/contract.ts';
import { clipboard, type ClipSource } from './clipboard.svelte.ts';
import {
	copyBatches,
	namesText,
	pasteAction,
	pastedFiles,
	pasteSource,
	screenshotName,
	type ClipItem
} from './clipboard.ts';
import { conflictPrompt } from './conflict.svelte.ts';
import type { Answer, Conflict } from './conflicts.ts';
import { itemsFromFiles } from './drop.ts';
import { fileErrorMessage } from './errors.ts';
import { sendFiles } from './actions.ts';
import { explorer, files } from './explorer.svelte.ts';
import { spaces } from './spaces.svelte.ts';
import { moveEntries } from './move.ts';

/*
 * Copying and pasting in the explorer (#98). Copy and Cut put the selection in
 * the clipboard (clipboard.svelte.ts) and its names in the computer's; Paste
 * moves (a cut), copies on the server (a copy), or sends the files that were
 * copied on the computer. A name already taken in the target asks the same
 * question as an upload or a move: "Replace, Keep both or Skip".
 */

/** The folder a paste goes to, with its name for the words ("copied to ..."). */
export interface PasteTarget extends UploadTarget {
	name: string;
}

/** How many times the questions of one request are asked again when more names turn up taken. */
const MAX_ROUNDS = 3;

/** How long the "replaced" toast waits for a click on "See the trash" (move.ts, REPLACED_MS). */
const REPLACED_MS = 8000;

const answers: Record<Answer['choice'], CopyChoice | 'skip'> = {
	replace: 'replace',
	keep: 'keep_both',
	skip: 'skip'
};

/** The conflicts a refused copy lists (422 `name: taken`), or null for any other refusal. */
export function copyConflictsOf(error: unknown): CopyConflict[] | null {
	if (!(error instanceof ApiError) || error.code !== 'validation') return null;
	if (error.fields?.name !== 'taken') return null;
	return error.conflicts && error.conflicts.length > 0 ? error.conflicts : null;
}

/** The words for a copy the server refused. */
export function copyErrorMessage(error: unknown): string {
	if (error instanceof ApiError) {
		if (error.fields?.parentId === 'inside_source') return copy_err_inside();
		if (error.code === 'copy_too_large') {
			return copy_err_too_large({
				limit: new Intl.NumberFormat(getLocale()).format(error.details?.limit ?? 20000)
			});
		}
		if (error.code === 'too_many_tasks') return activity_too_many();
		// `quota_exceeded` is the quota; `no_space` is what the server's task gives for a full disk.
		if (error.code === 'quota_exceeded') return copy_err_quota();
		if (error.code === 'no_space') return task_files_copy_err_no_space();
		if (error.status === 403) return copy_err_forbidden();
	}
	return fileErrorMessage(error);
}

/** The question for a source whose name is taken; an item the person cannot see has its name only. */
function questionOf(item: ClipItem, taken: CopyConflict['conflict']): Conflict {
	const incoming = { name: item.name, isDir: item.kind === 'folder', size: item.bytes };
	if ('id' in taken) return { incoming, existing: taken };
	return {
		incoming,
		existing: { id: '', name: taken.name, isDir: false, size: 0, hidden: true }
	};
}

/** What a request or a batch gave. */
interface Outcome {
	nodes: FileNode[];
	tasks: Task[];
	/** The names that replaced an item now in the trash. */
	replaced: string[];
	/** The items that are no longer there (a 404). */
	gone: ClipItem[];
	failure: string | null;
}

type Ask = (conflict: Conflict, remaining: number) => Promise<Answer>;

function nothing(): Outcome {
	return { nodes: [], tasks: [], replaced: [], gone: [], failure: null };
}

/**
 * One request of at most 80 items. A name taken is asked about, then the same
 * request is sent again with the answers; "Skip" takes the item out of it. A
 * 404 names no item: the items are tried one by one, so the one that is gone
 * is found and the others are copied.
 */
async function copyBatch(
	batch: readonly ClipItem[],
	target: PasteTarget,
	ask: Ask,
	given: Readonly<Record<string, CopyChoice>> = {}
): Promise<Outcome> {
	let items = [...batch];
	// What was answered so far, kept for the items tried one by one after a 404.
	const chosen: Record<string, CopyChoice> = { ...given };
	for (let round = 1; items.length > 0; round++) {
		try {
			// Only the items of this request: the server refuses a key that is not in `ids`.
			const answered = items.filter((item) => chosen[item.id] !== undefined);
			const onConflict =
				answered.length > 0
					? Object.fromEntries(answered.map((item) => [item.id, chosen[item.id]]))
					: undefined;
			const response = await explorer.api.copyNodes({
				ids: items.map((item) => item.id),
				spaceId: target.spaceId,
				parentId: target.parentId,
				...(onConflict ? { onConflict } : {})
			});
			const out = nothing();
			if ('task' in response) out.tasks.push(response.task);
			else out.nodes.push(...response.nodes);
			out.replaced = items
				.filter((item) => chosen[item.id] === 'replace')
				.map((item) => item.name);
			return out;
		} catch (error) {
			const conflicts = copyConflictsOf(error);
			if (conflicts && round <= MAX_ROUNDS) {
				const skipped = new Set<string>();
				for (const [index, conflict] of conflicts.entries()) {
					const item = items.find((candidate) => candidate.id === conflict.sourceId);
					if (!item) continue;
					const answer = await ask(
						questionOf(item, conflict.conflict),
						conflicts.length - index - 1
					);
					const choice = answers[answer.choice];
					if (choice === 'skip') skipped.add(item.id);
					else chosen[item.id] = choice;
				}
				items = items.filter((item) => !skipped.has(item.id));
				continue;
			}
			if (error instanceof ApiError && error.status === 404 && items.length > 1) {
				return oneByOne(items, target, ask, chosen);
			}
			const out = nothing();
			if (error instanceof ApiError && error.status === 404) out.gone.push(...items);
			else out.failure = copyErrorMessage(error);
			return out;
		}
	}
	return nothing();
}

async function oneByOne(
	items: readonly ClipItem[],
	target: PasteTarget,
	ask: Ask,
	chosen: Readonly<Record<string, CopyChoice>>
): Promise<Outcome> {
	const total = nothing();
	for (const item of items) {
		const out = await copyBatch([item], target, ask, chosen);
		total.nodes.push(...out.nodes);
		total.tasks.push(...out.tasks);
		total.replaced.push(...out.replaced);
		total.gone.push(...out.gone);
		total.failure ??= out.failure;
	}
	return total;
}

/** The copies of large copies being followed: each is looked at again when it ends (`watchCopyTasks`). */
const following = new Map<number, UploadTarget>();

/**
 * Copies the items into the target (a folder, or a space root with
 * `parentId: null`). Up to 80 items go in a request, in order; a copy that is
 * large becomes a task seen in Activity. Says what happened in toasts.
 */
export async function copyEntries(items: readonly ClipItem[], target: PasteTarget): Promise<void> {
	const opener = typeof document === 'undefined' ? null : document.activeElement;
	// "Apply to all" given once is kept for the questions of the other requests.
	let forAll: Answer['choice'] | null = null;
	const ask: Ask = async (conflict, remaining) => {
		if (forAll) return { choice: forAll, all: false };
		const answer = await conflictPrompt.ask(
			conflict,
			remaining,
			'copy',
			opener instanceof HTMLElement ? opener : null
		);
		if (answer.all) forAll = answer.choice;
		return answer;
	};
	const total = nothing();
	for (const batch of copyBatches(items)) {
		const out = await copyBatch(batch, target, ask);
		total.nodes.push(...out.nodes);
		total.tasks.push(...out.tasks);
		total.replaced.push(...out.replaced);
		total.gone.push(...out.gone);
		total.failure ??= out.failure;
	}
	for (const item of total.gone) toast.error(clip_note_gone({ name: item.name }));
	clipboard.remove(total.gone.map((item) => item.id));
	if (total.failure) toast.error(total.failure);
	if (total.nodes.length > 0) {
		toast(
			total.nodes.length === 1
				? copy_done({ folder: target.name })
				: copy_done_many({ count: total.nodes.length, folder: target.name })
		);
	}
	if (total.replaced.length > 0) {
		toast(
			total.replaced.length === 1
				? conflict_replaced({ name: total.replaced[0] })
				: conflict_replaced_many({ count: total.replaced.length }),
			{
				duration: REPLACED_MS,
				action: {
					label: conflict_open_trash(),
					onClick: () => void goto(resolve('/(app)/trash'))
				}
			}
		);
	}
	if (total.tasks.length > 0) {
		for (const task of total.tasks) {
			following.set(task.id, { spaceId: target.spaceId, parentId: target.parentId });
		}
		toast(copy_started());
		activity.announce();
	}
	if (total.nodes.length > 0 || total.replaced.length > 0) await showCopies(target, total.nodes);
}

/** The target folder shows the copies: they are selected and the first has the focus. */
async function showCopies(target: UploadTarget, nodes: readonly FileNode[]): Promise<void> {
	explorer.invalidate(target);
	spaces.changed();
	if (!explorer.isShowing(target)) return;
	await explorer.reload();
	if (nodes.length === 0) return;
	files.select(nodes[0].id);
	if (nodes.length > 1) {
		for (const node of nodes) files.checkedIds.add(node.id);
	}
	await tick();
	document.querySelector<HTMLElement>(`[data-entry-id="${CSS.escape(nodes[0].id)}"]`)?.focus();
}

/**
 * Looks at the large copies being followed: one that ended makes the folder
 * it went to show its new items, without moving the focus. Called with the
 * tasks of the Activity panel each time they change.
 */
export function watchCopyTasks(tasks: readonly Task[]): void {
	for (const task of tasks) {
		const target = following.get(task.id);
		if (!target || isActive(task.state)) continue;
		following.delete(task.id);
		if (task.state !== 'done') continue;
		explorer.invalidate(target);
		spaces.changed();
		if (explorer.isShowing(target)) void explorer.reload();
	}
}

/** True when the items of the clipboard can be pasted in the folder on screen; else says why. */
function openFolder(): PasteTarget | null {
	const target = explorer.target;
	if (explorer.collection !== null || target === null) {
		toast.message(clip_note_open_folder());
		return null;
	}
	return { ...target, name: explorer.title };
}

/**
 * Pastes what the clipboard holds into `target` (the "Paste into this folder"
 * of a folder's menu), else into the folder on screen (Ctrl+V, the empty
 * menu, the phone's bar).
 */
export async function pasteHere(target?: PasteTarget): Promise<void> {
	const where = target ?? openFolder();
	if (where) await pasteInto(where);
}

/** Pastes what the clipboard holds into `target`: moves a cut, copies a copy. */
export async function pasteInto(target: PasteTarget): Promise<void> {
	const clip = clipboard.clip;
	if (!clip) return;
	switch (pasteAction(clip, target)) {
		case 'none':
			// A cut pasted where it came from: nothing moves, nothing is held any longer.
			clipboard.clear();
			return;
		case 'other_space':
			toast(clip_note_other_space(), {
				duration: REPLACED_MS,
				action: {
					label: clip_note_copy_here(),
					onClick: () => void copyEntries(clip.items, target)
				}
			});
			return;
		case 'copy':
			await copyEntries(clip.items, target);
			return;
		case 'move': {
			const leaving = clip.items.filter((item) => item.parentId !== target.parentId);
			const out = new Set<string>();
			const failure = await moveEntries(
				leaving,
				{ id: target.parentId, name: target.name },
				{
					// A source that is gone is said once, with its name, below.
					announced: (error) => error instanceof ApiError && error.status === 404,
					onResult: (entry, error) => {
						if (error === null) out.add(entry.id);
						else if (error instanceof ApiError && error.status === 404) {
							out.add(entry.id);
							toast.error(clip_note_gone({ name: entry.name }));
						}
					}
				}
			);
			// What moved is no longer held; what failed stays, for another try.
			clipboard.remove(out);
			// The items already in the folder had nothing to move.
			clipboard.remove(
				clip.items
					.filter((item) => item.parentId === target.parentId)
					.map((item) => item.id)
			);
			if (failure) toast.error(failure);
			return;
		}
	}
}

/** Copy: holds the entries (and writes their names to the computer's clipboard). */
export function copyToClipboard(entries: readonly ClipSource[]): void {
	if (entries.length > 0) clipboard.copy(entries);
}

/** Cut: like Copy, and the rows are drawn faded until they are pasted. */
export function cutToClipboard(entries: readonly ClipSource[]): void {
	if (entries.length > 0) clipboard.cut(entries);
}

/**
 * The browser's `copy` and `cut` events (a menu of the browser, or the key
 * when it did not go through the shortcut): the names go to the computer's
 * clipboard with the event itself, which every browser lets.
 */
export function writeNamesTo(
	event: ClipboardEvent,
	entries: readonly Pick<ClipSource, 'name'>[]
): void {
	if (entries.length === 0 || !event.clipboardData) return;
	event.clipboardData.setData('text/plain', namesText(entries));
	event.preventDefault();
}

/**
 * A `paste` event outside a field: files copied on the computer (or a
 * screenshot) are sent to the folder on screen; else what Orrby holds is
 * pasted. Folders are left out, and said so.
 */
export function handlePaste(event: ClipboardEvent): void {
	const data = event.clipboardData;
	const { files: picked, folders } = pastedFiles(Array.from(data?.items ?? []));
	const found = picked.length > 0 ? picked : folders > 0 ? [] : Array.from(data?.files ?? []);
	const source = pasteSource(found.length > 0 || folders > 0, clipboard.clip);
	if (source === 'none') return;
	event.preventDefault();
	if (source === 'items') {
		void pasteHere();
		return;
	}
	const target = openFolder();
	if (!target) return;
	if (folders > 0) toast.message(clip_note_folders());
	if (found.length === 0) return;
	const now = new Date();
	const locale = getLocale();
	const named = found.map((file) => {
		const name = screenshotName(file, now, locale);
		return name === file.name ? file : new File([file], name, { type: file.type });
	});
	void sendFiles(itemsFromFiles(named), explorer.target);
}
