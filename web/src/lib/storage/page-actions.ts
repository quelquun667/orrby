import { toast } from 'svelte-sonner';
import { fileErrorMessage } from '#lib/files/errors.ts';
import { UNDO_MS } from '#lib/files/quick-actions.ts';
import { action_undo, toast_trashed, toast_trashed_many } from '#lib/paraglide/messages.js';
import type { StoragePageStore, TrashOutcome } from './page.svelte.ts';

/**
 * The toast that follows a trash action of the Storage page, like the
 * explorer's: one line, with an Undo that puts the files back and reads the
 * page again. A refusal is told in its own toast; the files that went stay trashed.
 */
export function tellTrashed(outcome: TrashOutcome): void {
	if (outcome.error) toast.error(fileErrorMessage(outcome.error));
	const count = outcome.trashed.length;
	if (count === 0) return;
	toast(count === 1 ? toast_trashed() : toast_trashed_many({ count }), {
		duration: UNDO_MS,
		action: {
			label: action_undo(),
			onClick: () =>
				void outcome.undo().catch((error) => toast.error(fileErrorMessage(error)))
		}
	});
}

/** Moves files to the trash from the page, then tells it. */
export async function trashFromPage(
	store: Pick<StoragePageStore, 'trash'>,
	ids: readonly string[]
): Promise<void> {
	tellTrashed(await store.trash(ids));
}
