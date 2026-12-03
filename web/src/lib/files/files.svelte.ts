import { SvelteSet } from 'svelte/reactivity';
import {
	countByType,
	filterEntries,
	nextSort,
	removeEntry,
	restoreEntry,
	selectionAfterRemoval,
	sortEntries,
	type FileEntry,
	type RemovedEntry,
	type SortDirection,
	type SortKey
} from './model.ts';

/** How long a deleted row takes to slide out before it leaves the list. */
export const LEAVE_MS = 200;

/** How long a row that just arrived (the result of a task) stays highlighted. */
export const ARRIVE_MS = 3000;

/**
 * The state of the folder on screen: entries, selection, sort and search.
 * The pure rules live in model.ts; this class only holds them in `$state`.
 */
export class FilesStore {
	entries = $state.raw<FileEntry[]>([]);
	selectedId = $state<string | null>(null);
	/** Several rows picked at once (Ctrl or Shift click, Ctrl+A). Empty when only `selectedId` is picked. */
	readonly checkedIds = new SvelteSet<string>();
	/** The rows that are sliding out, just before they are removed. */
	readonly leavingIds = new SvelteSet<string>();
	/** The row that just arrived ("Show" on a finished task): highlighted for ARRIVE_MS. */
	arrivedId = $state<string | null>(null);
	#arriveTimer: ReturnType<typeof setTimeout> | undefined;
	sort = $state<{ key: SortKey; direction: SortDirection }>({ key: 'name', direction: 'asc' });
	query = $state('');

	readonly #locale: () => string;

	visible = $derived.by(() =>
		sortEntries(
			filterEntries(this.entries, this.query),
			this.sort.key,
			this.sort.direction,
			this.#locale()
		)
	);
	counts = $derived(countByType(this.visible));
	/**
	 * What a bulk action acts on: the checked rows, else the selected one;
	 * on screen only. A row the search hides is never trashed or renamed
	 * (the details may still show it).
	 */
	targets = $derived.by(() => {
		if (this.checkedIds.size > 0) {
			return this.visible.filter((entry) => this.checkedIds.has(entry.id));
		}
		const selected = this.selected;
		return selected && this.visible.includes(selected) ? [selected] : [];
	});
	/**
	 * More than one row is picked and on screen: the details give way to a
	 * count. Rows the search hides do not count: nothing acts on them.
	 */
	get multiple(): boolean {
		return this.targets.length > 1;
	}
	selected = $derived(this.entries.find((entry) => entry.id === this.selectedId) ?? null);

	constructor(entries: FileEntry[], locale: () => string) {
		this.entries = entries;
		this.#locale = locale;
	}

	/** Shows another list (a folder just loaded); the selection stays if that entry is still there. */
	setEntries(entries: FileEntry[]): void {
		this.entries = entries;
		if (this.selectedId !== null && !entries.some((entry) => entry.id === this.selectedId)) {
			this.selectedId = null;
		}
		if (this.checkedIds.size === 0) return;
		// eslint-disable-next-line svelte/prefer-svelte-reactivity -- a lookup of this call, not state
		const ids = new Set(entries.map((entry) => entry.id));
		for (const id of [...this.checkedIds]) if (!ids.has(id)) this.checkedIds.delete(id);
	}

	/** Highlights a row for a moment, so the eye finds it (the result of a conversion). */
	arrive(id: string): void {
		clearTimeout(this.#arriveTimer);
		this.arrivedId = id;
		this.#arriveTimer = setTimeout(() => (this.arrivedId = null), ARRIVE_MS);
	}

	/** Picks one row alone: a plain click, or an arrow key. */
	select(id: string | null): void {
		this.selectedId = id;
		this.checkedIds.clear();
	}

	/** Focus on a row picks it, unless several rows are picked: a click then decides. */
	focusRow(id: string): void {
		if (this.checkedIds.size === 0) this.selectedId = id;
	}

	/** Ctrl or Cmd click: adds the row to the picked ones, or takes it off. */
	toggleChecked(id: string): void {
		if (this.checkedIds.size === 0 && this.selectedId !== null) {
			this.checkedIds.add(this.selectedId);
		}
		if (this.checkedIds.has(id)) this.checkedIds.delete(id);
		else this.checkedIds.add(id);
		this.selectedId = id;
		if (this.checkedIds.size === 1) {
			// Down to one: back to a plain selection of that row.
			this.selectedId = [...this.checkedIds][0];
			this.checkedIds.clear();
		}
	}

	/** Shift click: every row from the selected one to this one. */
	checkRange(id: string): void {
		const ids = this.visible.map((entry) => entry.id);
		const from = ids.indexOf(this.selectedId ?? id);
		const to = ids.indexOf(id);
		if (to < 0) return;
		const [low, high] = from < 0 ? [to, to] : [Math.min(from, to), Math.max(from, to)];
		this.checkedIds.clear();
		for (const picked of ids.slice(low, high + 1)) this.checkedIds.add(picked);
		if (this.checkedIds.size === 1) this.checkedIds.clear();
	}

	/** Ctrl+A: every row on screen (those the search shows). */
	selectAll(): void {
		if (this.visible.length === 0) return;
		if (!this.visible.some((entry) => entry.id === this.selectedId)) {
			this.selectedId = this.visible[0].id;
		}
		this.checkedIds.clear();
		if (this.visible.length > 1)
			for (const entry of this.visible) this.checkedIds.add(entry.id);
	}

	clearChecked(): void {
		this.checkedIds.clear();
	}

	isLeaving(id: string): boolean {
		return this.leavingIds.has(id);
	}

	sortBy(key: SortKey): void {
		this.sort = nextSort(this.sort, key);
	}

	/**
	 * Deletes an entry: its row slides out, then it leaves the list. Returns the
	 * function that puts it back (the toast's Undo), which works before and
	 * after the row has gone, and puts the selection back if the entry was the
	 * selected one; null if there is no such entry. Several deletes can overlap.
	 */
	remove(id: string): (() => void) | null {
		if (!this.entries.some((entry) => entry.id === id)) return null;
		this.#setLeaving(id, true);
		let removed: RemovedEntry | null = null;
		let wasSelected = false;
		let undone = false;
		const timer = setTimeout(() => {
			const result = removeEntry(this.entries, id);
			if (!result) {
				// The list was replaced meanwhile (another folder): nothing left to slide out.
				this.#setLeaving(id, false);
				return;
			}
			this.entries = result.entries;
			removed = result.removed;
			wasSelected = this.selectedId === id;
			this.selectedId = selectionAfterRemoval(this.selectedId, id);
			this.#setLeaving(id, false);
		}, LEAVE_MS);
		return () => {
			if (undone) return;
			undone = true;
			if (removed) {
				this.entries = restoreEntry(this.entries, removed);
				// Only when nothing else was picked in the meantime.
				if (wasSelected && this.selectedId === null) this.selectedId = id;
			} else {
				// Undone before the row left: it simply slides back.
				clearTimeout(timer);
				this.#setLeaving(id, false);
			}
		};
	}

	#setLeaving(id: string, leaving: boolean): void {
		if (leaving) this.leavingIds.add(id);
		else this.leavingIds.delete(id);
	}
}
