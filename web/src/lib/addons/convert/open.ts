/*
 * "Convert..." from the menu of a file or of the selection bar: opens the
 * dialog on top of the page and resolves once it is closed. The explorer
 * imports this file with `import()`: nothing of Convert loads before the
 * action is chosen.
 */
import { mount, unmount } from 'svelte';
import { createConvertApi, type ConvertApi } from './client.ts';
import ConvertDialog from './ConvertDialog.svelte';

/** A file to convert: its id, and its name for the title and the messages. */
export interface ConvertTarget {
	id: string;
	name: string;
}

export function openConvertDialog(
	entries: readonly ConvertTarget[],
	api: ConvertApi = createConvertApi(),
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
		instance = mount(ConvertDialog, {
			target: host,
			props: { entries: [...entries], api, onclosed: finish }
		});
	});
}
