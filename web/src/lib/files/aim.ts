import { explorer, files } from './explorer.svelte.ts';
import type { FileEntry } from './model.ts';

/** How long a pointer rests on a folder row before its list is asked for. */
export const PREFETCH_DELAY_MS = 80;

/**
 * The kind of each row by id, rebuilt only when the list was replaced (the
 * entries are raw state: every change gives a new array), so a hover costs
 * one lookup, not a scan of the whole folder.
 */
let indexed: FileEntry[] | null = null;
let kindById = new Map<string, FileEntry['kind']>();
function kindOf(id: string): FileEntry['kind'] | undefined {
	const entries = files.entries;
	if (entries !== indexed) {
		kindById = new Map(entries.map((entry) => [entry.id, entry.kind]));
		indexed = entries;
	}
	return kindById.get(id);
}

/**
 * Pointing at a folder row, or giving it the focus, asks for its list ahead
 * of the click. Delegated: one listener on the element that holds the list,
 * whatever the number of rows, so the rows a long list draws later are heard
 * too (they carry `data-file-row` and `data-entry-id`).
 */
export function prefetchOnAim(node: HTMLElement): () => void {
	let timer: ReturnType<typeof setTimeout> | undefined;
	let aimed: string | null = null;

	function folderRowOf(target: EventTarget | null): string | null {
		const row =
			target instanceof Element ? target.closest<HTMLElement>('[data-file-row]') : null;
		const id = row?.dataset.entryId;
		if (!id) return null;
		return kindOf(id) === 'folder' ? id : null;
	}

	function aimAt(event: Event): void {
		const id = folderRowOf(event.target);
		if (id === aimed) return;
		clearTimeout(timer);
		aimed = id;
		if (id === null) return;
		// A finger gives no warning before the tap: ask at once.
		const touch = event instanceof PointerEvent && event.pointerType === 'touch';
		timer = setTimeout(() => explorer.prefetch(id), touch ? 0 : PREFETCH_DELAY_MS);
	}

	function aimAway(): void {
		clearTimeout(timer);
		aimed = null;
	}

	node.addEventListener('pointerover', aimAt);
	node.addEventListener('focusin', aimAt);
	node.addEventListener('pointerleave', aimAway);
	return () => {
		node.removeEventListener('pointerover', aimAt);
		node.removeEventListener('focusin', aimAt);
		node.removeEventListener('pointerleave', aimAway);
		aimAway();
	};
}
