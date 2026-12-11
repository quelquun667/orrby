import type { FileEntry } from './model.ts';
import { copyText } from '#lib/clipboard.ts';
import { namesText, type Clip, type ClipItem, type ClipMode } from './clipboard.ts';

/*
 * What Copy and Cut hold (#98): in memory only, for this tab. It outlives
 * a change of folder or space, and goes with a reload or a sign-out. It is
 * emptied after a Cut-Paste that worked, by a new Copy or Cut, and by the
 * "Clear" of the phone's paste bar; a Copy-Paste leaves it full.
 */

export type ClipSource = Pick<FileEntry, 'id' | 'name' | 'kind' | 'spaceId' | 'parentId' | 'bytes'>;

/**
 * Without the asynchronous clipboard API (it needs a secure page, so none of
 * an `http` address on the local network, in any browser), the names go
 * through a hidden text area and `execCommand('copy')`, which every browser
 * still allows during a click or a key. The focus goes back where it was.
 */
function writeByCommand(text: string): void {
	if (typeof document === 'undefined' || typeof document.execCommand !== 'function') return;
	const before = document.activeElement;
	const area = document.createElement('textarea');
	area.value = text;
	area.readOnly = true;
	area.tabIndex = -1;
	area.setAttribute('aria-hidden', 'true');
	area.style.cssText = 'position:fixed;top:0;left:-9999px;opacity:0;pointer-events:none';
	document.body.append(area);
	try {
		area.focus({ preventScroll: true });
		area.select();
		document.execCommand('copy');
	} catch {
		// A browser that blocks it: the browser's own copy event is all there is.
	} finally {
		area.remove();
		if (before instanceof HTMLElement && before.isConnected) before.focus({ preventScroll: true });
	}
}

class Clipboard {
	mode = $state<ClipMode>('copy');
	items = $state.raw<readonly ClipItem[]>([]);

	/** How many items it holds. */
	get count(): number {
		return this.items.length;
	}

	get isEmpty(): boolean {
		return this.items.length === 0;
	}

	/** What it holds as a plain value, null when empty. */
	get clip(): Clip | null {
		return this.items.length === 0 ? null : { mode: this.mode, items: this.items };
	}

	#hold(mode: ClipMode, entries: readonly ClipSource[]): void {
		this.mode = mode;
		this.items = entries.map((entry) => ({
			id: entry.id,
			name: entry.name,
			kind: entry.kind,
			spaceId: entry.spaceId,
			parentId: entry.parentId,
			bytes: entry.kind === 'folder' ? 0 : entry.bytes
		}));
		// Also the names, in the computer's clipboard, so the last thing copied wins at Ctrl+V. On a
		// page without the asynchronous API (`http` on the local network) copyText writes them through
		// a hidden text area, and gives the focus back.
		void copyText(namesText(entries));
	}

	copy(entries: readonly ClipSource[]): void {
		this.#hold('copy', entries);
	}

	cut(entries: readonly ClipSource[]): void {
		this.#hold('cut', entries);
	}

	clear(): void {
		this.items = [];
	}

	/** Takes items out (they moved, or are gone); the others stay. */
	remove(ids: Iterable<string>): void {
		const gone = new Set(ids);
		if (gone.size === 0) return;
		this.items = this.items.filter((item) => !gone.has(item.id));
	}

	/** True for an item that was cut: its row is drawn faded. */
	isCut(id: string): boolean {
		return this.mode === 'cut' && this.items.some((item) => item.id === id);
	}
}

export const clipboard = new Clipboard();
