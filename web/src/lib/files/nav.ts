import { resolve } from '$app/paths';
import type { Space } from '#lib/api/types.ts';

/** The address of a folder: `/files/<id>`, so a reload or the back button stays in it. */
export function folderHref(id: string): string {
	return resolve('/(app)/files/[id]', { id });
}

/** The address of the root of a space: "My files" at `/files`, other spaces have their own. */
export function spaceHref(space: Pick<Space, 'id' | 'kind'> | null): string {
	if (!space || space.kind === 'personal') return resolve('/(app)/files');
	return resolve('/(app)/spaces/[id]', { id: String(space.id) });
}

/** The address of a folder, or of the space root when `id` is null. */
export function placeHref(space: Pick<Space, 'id' | 'kind'> | null, id: string | null): string {
	return id === null ? spaceHref(space) : folderHref(id);
}

/**
 * The folder of a file with `?open=<id>`: the explorer opens it in the
 * viewer once the folder is on screen (or selects it when it has no preview).
 */
export function openFileHref(
	space: Pick<Space, 'id' | 'kind'>,
	file: { id: string; parentId: string | null }
): string {
	return `${placeHref(space, file.parentId)}?open=${encodeURIComponent(file.id)}`;
}

/** The explorer's routes: "My files", a folder, a space root, the recent files and the favorites. */
export const EXPLORER_ROUTES: readonly (string | null)[] = [
	'/(app)/files',
	'/(app)/files/[id]',
	'/(app)/spaces/[id]',
	'/(app)/recent',
	'/(app)/favorites'
];

/** What an explorer route shows: a folder, a space root, a collection or, with none, "My files". */
export interface ExplorerPlace {
	folderId?: string;
	spaceId?: number;
	collection?: 'recent' | 'favorites';
}
