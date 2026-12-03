/*
 * The "+ Link" > "Link a note" action of the details panel (see
 * `linkActions` in addons/frontends.ts): opens the dialog on top of the page
 * and resolves once it is closed, so the panel reads the links again then.
 * frontends.ts imports this file with `import()`: nothing of Notes loads
 * before the action is chosen.
 */
import { mount, unmount } from 'svelte';
import type { LinkTarget } from '../registry.ts';
import { notesApi } from './index.ts';
import LinkNoteDialog from './LinkNoteDialog.svelte';
import type { NotesApi } from './types';

export function openLinkNoteDialog(
	target: LinkTarget,
	api: NotesApi = notesApi,
	host: HTMLElement = document.body
): Promise<void> {
	return new Promise((resolve) => {
		let instance: ReturnType<typeof mount> | null = null;
		let done = false;
		const finish = () => {
			if (done) return;
			done = true;
			// Unmounted after the closing handler returns, not from inside it.
			queueMicrotask(() => {
				if (instance) void unmount(instance);
				resolve();
			});
		};
		instance = mount(LinkNoteDialog, {
			target: host,
			props: {
				nodeId: target.nodeId,
				name: target.name ?? '',
				api,
				onclosed: finish
			}
		});
	});
}
