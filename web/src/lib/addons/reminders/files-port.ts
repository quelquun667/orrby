/*
 * What the Reminders screens need from the files side of the app: the core
 * API for the picker, and the navigation that opens a linked item in the
 * explorer. Tests give their own.
 */
import { goto } from '$app/navigation';
import { api as coreApi } from '#lib/api/index.ts';
import type { Api } from '#lib/api/types.ts';
import { folderHref, openFileHref } from '#lib/files/nav.ts';
import { spaces } from '#lib/files/spaces.svelte.ts';
import type { ReminderLink } from './types';

export interface RemindersFiles {
	api: Api;
	/** Opens a live linked item: a folder, or a file in its folder. */
	open(link: ReminderLink): Promise<void>;
}

export const realFiles: RemindersFiles = {
	api: coreApi,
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
