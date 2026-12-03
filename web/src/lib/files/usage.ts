import type { UploadQueue } from '#lib/upload/index.ts';
import type { Explorer } from './explorer.svelte.ts';
import type { SpacesStore } from './spaces.svelte.ts';

/** After the last file of a burst, this long before the folder and the bytes used are looked at. */
export const UPLOAD_CHANGE_DEBOUNCE_MS = 300;

/**
 * Keeps the screen true to what the uploads brought: when something new
 * arrives in a folder it shows it if that folder is on screen, and it looks
 * at the spaces again, so the storage gauge follows. A burst of finished
 * files (a dropped folder of 2,000) makes one reload and one look, after the
 * last. Returns the function that stops it.
 */
export function watchUploads(
	queue: Pick<UploadQueue, 'onChanged'>,
	explorer: Pick<Explorer, 'isShowing' | 'reload'> & Partial<Pick<Explorer, 'invalidate'>>,
	spaces: Pick<SpacesStore, 'refresh'>,
	delayMs: number = UPLOAD_CHANGE_DEBOUNCE_MS
): () => void {
	let timer: ReturnType<typeof setTimeout> | undefined;
	let showing = false;
	const stop = queue.onChanged((target) => {
		showing ||= explorer.isShowing(target);
		// Whatever is kept of that folder is out of date, on screen or not.
		explorer.invalidate?.(target);
		clearTimeout(timer);
		timer = setTimeout(() => {
			if (showing) void explorer.reload();
			showing = false;
			void spaces.refresh().catch(() => {});
		}, delayMs);
	});
	return () => {
		stop();
		clearTimeout(timer);
	};
}
