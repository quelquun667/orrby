import type { FileEntry } from '#lib/files/model.ts';

/*
 * The Permissions window (#273): which item it is open on. The explorer's
 * menu opens it; the window itself is loaded apart (+layout.svelte, Deferred).
 */
class PermissionsState {
	entry = $state<Pick<FileEntry, 'id' | 'name' | 'kind'> | null>(null);
}

export const permissions = new PermissionsState();

export function openPermissions(entry: Pick<FileEntry, 'id' | 'name' | 'kind'>): void {
	permissions.entry = { id: entry.id, name: entry.name, kind: entry.kind };
}
