import type { HistoryChildren, HistoryItem, HistoryState } from './contract.ts';
import { fromNode, type FileEntry } from '#lib/files/model.ts';

/** One line of the list of a past: the item as it was, and what it has become. */
export interface PastRow {
	entry: FileEntry;
	now: HistoryState;
	nowName?: string;
	/** False when it cannot be brought back (its content is no longer kept). */
	restorable: boolean;
}

export function rowOf(item: HistoryItem): PastRow {
	return {
		entry: fromNode(item),
		now: item.now,
		...(item.nowName === undefined ? {} : { nowName: item.nowName }),
		restorable: item.restorable
	};
}

/** The rows of a folder at a past date. */
export function rowsOf(children: HistoryChildren): PastRow[] {
	return children.items.map(rowOf);
}

/** The live entries of the folder, as rows that have not changed: where the fade from the present starts. */
export function liveRows(entries: readonly FileEntry[]): PastRow[] {
	return entries.map((entry) => ({ entry, now: 'same', restorable: true }));
}

/** An item that is back on the list only because the cursor went to the past: it was trashed or deleted since. */
export function isBack(row: PastRow): boolean {
	return row.now === 'trashed' || row.now === 'gone';
}

/**
 * Whether "Restore" makes sense: the item is no longer as it was, and its
 * content can come back. An item `elsewhere` (out of reach today) is not
 * offered on its own: it comes back with the folder that holds it, if the
 * person may change it.
 */
export function canRestoreRow(row: PastRow): boolean {
	return row.now !== 'same' && row.now !== 'elsewhere' && row.restorable;
}
