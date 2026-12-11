// STUB for WEB-MENUS only: replaced by WEB-PRESSE's clipboard at the merge.
import type { FileEntry } from './model.ts';

export type ClipEntry = Pick<FileEntry, 'id' | 'name' | 'kind' | 'spaceId' | 'parentId'>;

class Clipboard {
	mode = $state<'copy' | 'cut'>('copy');
	items = $state.raw<ClipEntry[]>([]);
	copy(entries: readonly ClipEntry[]) {
		this.mode = 'copy';
		this.items = [...entries];
	}
	cut(entries: readonly ClipEntry[]) {
		this.mode = 'cut';
		this.items = [...entries];
	}
	clear() {
		this.items = [];
	}
	isCut(id: string) {
		return this.mode === 'cut' && this.items.some((item) => item.id === id);
	}
}
export const clipboard = new Clipboard();
