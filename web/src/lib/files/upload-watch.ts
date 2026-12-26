import { toast } from 'svelte-sonner';
import { err_drop_folder } from '#lib/paraglide/messages.js';
import { uploadQueue, type UploadQueue } from '#lib/upload/index.ts';
import { explorer, type Explorer } from './explorer.svelte.ts';
import { spaces, type SpacesStore } from './spaces.svelte.ts';
import { watchUploads } from './usage.ts';

/*
 * What the uploads bring to the screen (the folder shown, the storage gauge, a
 * dropped empty folder), kept apart from the shell so the upload queue is not
 * part of the first screen: only code that is already deferred imports this.
 *
 * Two holders may want it at once: `UploadWatch.svelte`, once the page is
 * drawn, and the first gesture that fetches `actions.ts` (an upload started
 * before that component arrived must still be seen). The listeners are
 * plugged by the first holder and unplugged when the last one lets go, so
 * they are never there twice and a new mount plugs them again.
 */

type Queue = Pick<UploadQueue, 'onChanged' | 'onFolderFailed'>;

const held = new WeakMap<Queue, { holders: number; stop: () => void }>();

/**
 * Plugs the listeners on the queue if no holder has yet. Returns the function
 * that lets this holder go (the listeners stay while another holds them).
 */
export function holdUploadWatch(
	queue: Queue = uploadQueue,
	shown: Pick<Explorer, 'isShowing' | 'reload'> &
		Partial<Pick<Explorer, 'invalidate'>> = explorer,
	space: Pick<SpacesStore, 'refresh'> = spaces
): () => void {
	let entry = held.get(queue);
	if (!entry) {
		const stopChanged = watchUploads(queue, shown, space);
		// A dropped folder with no file in it has no row in the panel to carry its failure.
		const stopFailed = queue.onFolderFailed(() => toast.error(err_drop_folder()));
		entry = {
			holders: 0,
			stop: () => {
				stopChanged();
				stopFailed();
			}
		};
		held.set(queue, entry);
	}
	const mine = entry;
	mine.holders++;
	let released = false;
	return () => {
		if (released) return;
		released = true;
		if (--mine.holders === 0) {
			mine.stop();
			held.delete(queue);
		}
	};
}
