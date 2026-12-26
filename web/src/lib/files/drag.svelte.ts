import type { Attachment } from 'svelte/attachments';
import { toast } from 'svelte-sonner';
import type { UploadTarget } from '#lib/upload/contract.ts';
import type { PathItem } from '#lib/api/types.ts';
import { err_drop_unreadable } from '#lib/paraglide/messages.js';
import { moveTo, sendFiles } from './actions-gate.ts';
import { files } from './explorer.svelte.ts';
import { isFileDrag, itemsFromDataTransfer } from './drop.ts';
import type { FileEntry, MoveTarget } from './model.ts';
import { moveBlock } from './model.ts';

/** The drag data type of a row of the explorer. */
export const DRAG_TYPE = 'application/x-orrby-node';

export type DropKind = 'move' | 'upload';

/** What the pointer is carrying and what it is over; the zones highlight from it. */
class DragState {
	/** The row being dragged (a move); null while files from outside are dragged. */
	entry = $state.raw<FileEntry | null>(null);
	over = $state<{ key: string; kind: DropKind } | null>(null);
}

export const drag = new DragState();

/** What a drop on a zone would do: move the dragged row, send dragged files, or nothing. */
export function dropKind(
	zone: { move: MoveTarget | null; upload: UploadTarget | null },
	carrying: { entry: FileEntry | null; types: readonly string[] }
): DropKind | null {
	if (carrying.entry) {
		return zone.move && moveBlock(carrying.entry, zone.move) === null ? 'move' : null;
	}
	return zone.upload && isFileDrag(carrying.types) ? 'upload' : null;
}

export interface DropZone {
	/** Tells the zones apart, for the highlight. */
	key: string;
	/** Where a dragged row would go, with the folder's name for the toast. */
	move: (MoveTarget & { name: string }) | null;
	/** Where dragged files would go. */
	upload: UploadTarget | null;
}

/** Makes an element a place to drop rows (a move) and files (an upload). */
export function dropZone(zone: () => DropZone): Attachment<HTMLElement> {
	return (node) => {
		const kindOf = (event: DragEvent) =>
			dropKind(zone(), {
				entry: drag.entry,
				types: Array.from(event.dataTransfer?.types ?? [])
			});

		const onover = (event: DragEvent) => {
			const kind = kindOf(event);
			if (!kind) return;
			event.preventDefault();
			event.stopPropagation();
			if (event.dataTransfer)
				event.dataTransfer.dropEffect = kind === 'move' ? 'move' : 'copy';
			const key = zone().key;
			if (drag.over?.key !== key || drag.over.kind !== kind) drag.over = { key, kind };
		};

		const onleave = (event: DragEvent) => {
			if (event.relatedTarget instanceof Node && node.contains(event.relatedTarget)) return;
			if (drag.over?.key === zone().key) drag.over = null;
		};

		const ondrop = (event: DragEvent) => {
			const kind = kindOf(event);
			if (!kind) return;
			event.preventDefault();
			event.stopPropagation();
			const { move, upload } = zone();
			const entry = drag.entry;
			drag.entry = null;
			drag.over = null;
			if (kind === 'move' && entry && move) {
				// A checked row carries the other checked rows with it.
				const carried = files.checkedIds.has(entry.id)
					? files.targets.filter((other) => moveBlock(other, move) === null)
					: entry;
				void moveTo(carried, { id: move.id, name: move.name }).then(
					(error) => error && toast.error(error)
				);
			} else if (event.dataTransfer && upload) {
				// The items must be taken now: the browser empties them after this handler.
				void itemsFromDataTransfer(event.dataTransfer).then(
					({ items, folders }) => sendFiles(items, upload, folders),
					() => toast.error(err_drop_unreadable())
				);
			}
		};

		node.addEventListener('dragenter', onover);
		node.addEventListener('dragover', onover);
		node.addEventListener('dragleave', onleave);
		node.addEventListener('drop', ondrop);
		return () => {
			node.removeEventListener('dragenter', onover);
			node.removeEventListener('dragover', onover);
			node.removeEventListener('dragleave', onleave);
			node.removeEventListener('drop', ondrop);
		};
	};
}

/** The place a folder row of the current folder stands for, as a move target. */
export function rowTarget(
	folder: FileEntry,
	currentPath: readonly { id: string; name: string }[]
): MoveTarget & { name: string } {
	return {
		id: folder.id,
		spaceId: folder.spaceId,
		path: [...currentPath, { id: folder.id, name: folder.name }],
		name: folder.name
	};
}

/** The place a breadcrumb item stands for: its folder, or the space root for index -1. */
export function crumbTarget(
	spaceId: number,
	path: readonly PathItem[],
	index: number,
	rootName: string,
	rootClosed = false
): MoveTarget & { name: string } {
	const closed = index < 0 ? rootClosed : path[index].passage === true;
	const target =
		index < 0
			? { id: null, spaceId, path: [], name: rootName }
			: {
					id: path[index].id,
					spaceId,
					path: path.slice(0, index + 1),
					name: path[index].name
				};
	return closed ? { ...target, closed } : target;
}
