/*
 * The "+ Link" > "Link an event" action of the details panel (see
 * `linkActions` in addons/frontends.ts): opens the dialog on top of the page
 * and resolves once it is closed, so the panel reads the links again then.
 * frontends.ts imports this file with `import()`: nothing of Calendar loads
 * before the action is chosen.
 */
import { mount, unmount } from 'svelte';
import type { LinkTarget } from '../registry.ts';
import { realFiles, type CalendarFiles } from './files-port.ts';
import { calendarApi } from './index.ts';
import LinkEventDialog from './LinkEventDialog.svelte';
import type { CalendarApi } from './types';

export function openLinkEventDialog(
	target: LinkTarget,
	api: CalendarApi = calendarApi,
	files: CalendarFiles = realFiles,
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
		instance = mount(LinkEventDialog, {
			target: host,
			props: { nodeId: target.nodeId, name: target.name ?? '', api, files, onclosed: finish }
		});
	});
}
