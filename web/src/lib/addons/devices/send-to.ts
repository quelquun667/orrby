/*
 * "Send to..." from the menu of a file: opens the dialog on top of the page
 * and resolves once it is closed. The explorer imports this file with
 * `import()`: nothing of Devices loads before the action is chosen.
 */
import { mount, unmount } from 'svelte';
import { devices } from './shared.svelte.ts';
import SendToDialog from './SendToDialog.svelte';
import type { DevicesStore } from './store.svelte.ts';

/** A file to send: its id, and its name for the title. */
export interface SendTarget {
	id: string;
	name: string;
}

export function openSendToDialog(
	entries: readonly SendTarget[],
	store: DevicesStore = devices,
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
		instance = mount(SendToDialog, {
			target: host,
			props: {
				entries: entries.map(({ id, name }) => ({ id, name })),
				store,
				onclosed: finish
			}
		});
	});
}
