import type { ShareLink } from '#lib/api/types.ts';
import { session } from '#lib/auth/session.svelte.ts';
import { explorer } from '#lib/files/explorer.svelte.ts';
import type { FileEntry } from '#lib/files/model.ts';

/** What the Share dialog works on: a new link for an item, or an existing link to edit. */
export type ShareDialogState =
	| { mode: 'create'; item: { id: string; name: string; isDir: boolean } }
	| { mode: 'edit'; link: ShareLink };

class SharingState {
	dialog = $state<ShareDialogState | null>(null);
	/** Counts the links made or changed: the Shared page reloads when it moves. */
	changes = $state(0);
	/** A link the Share dialog asks the Shared page to turn off (it asks the question). */
	disableRequest = $state<ShareLink | null>(null);
}

export const sharing = new SharingState();

/**
 * "Share" is offered when the person holds the permission "Create links" and
 * may change what is on screen (the same `write` that renaming needs).
 */
export function canShare(): boolean {
	return session.canCreateLinks && explorer.mayChange;
}

export function startShare(entry: Pick<FileEntry, 'id' | 'name' | 'kind'>): void {
	sharing.dialog = {
		mode: 'create',
		item: { id: entry.id, name: entry.name, isDir: entry.kind === 'folder' }
	};
}

export function startEditLink(link: ShareLink): void {
	sharing.dialog = { mode: 'edit', link };
}
