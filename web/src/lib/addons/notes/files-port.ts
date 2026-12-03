/*
 * What the Notes screens need from the files side of the app, in one small
 * interface so the tests (and the dev mock) give their own: the core API for
 * the picker, the trash for "Restore", and the navigation that opens a linked
 * file or folder in the explorer.
 */
import { goto } from '$app/navigation';
import { api as coreApi } from '#lib/api/index.ts';
import type { Api } from '#lib/api/types.ts';
import { folderHref, openFileHref } from '#lib/files/nav.ts';
import { spaces } from '#lib/files/spaces.svelte.ts';
import { trashStore } from '#lib/files/trash.svelte.ts';
import type { NoteLink } from './types';

export interface NotesFiles {
	/** The core API: the folder picker reads the spaces and folders from it. */
	api: Api;
	/**
	 * The ids the caller may restore: the top-level items of their trash.
	 * Only these can be restored; a file trashed with its folder comes back
	 * with the folder.
	 */
	restorable(): Promise<Set<string>>;
	/** Puts a trashed item back where it was. */
	restore(nodeId: string): Promise<void>;
	/** Opens a live linked item in the explorer: a folder, or a file in its folder. */
	open(link: NoteLink): Promise<void>;
}

export const realFiles: NotesFiles = {
	api: coreApi,
	async restorable() {
		return new Set((await coreApi.listTrash()).items.map((item) => item.id));
	},
	restore: async (nodeId) => {
		await trashStore.restore(nodeId);
	},
	async open(link) {
		if (link.state !== 'live' || link.nodeId === null) return;
		if (link.isDir) {
			// folderHref() resolves the route (nav.ts).
			// eslint-disable-next-line svelte/no-navigation-without-resolve
			await goto(folderHref(link.nodeId));
			return;
		}
		const { node } = await coreApi.getNode(link.nodeId);
		await spaces.load();
		const space = spaces.list.find((s) => s.id === node.spaceId);
		if (!space) throw new Error('space not found');
		// openFileHref() resolves the route and adds ?open= (nav.ts).
		// eslint-disable-next-line svelte/no-navigation-without-resolve
		await goto(openFileHref(space, node));
	}
};
