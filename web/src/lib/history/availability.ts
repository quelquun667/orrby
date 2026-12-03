import type { AddedAddon, Space } from '#lib/api/types.ts';

/**
 * Whether the clock button shows. `hidden`: the component is not added (or not
 * running), or the page shows a collection (recent files, favorites) that
 * mixes places, or the space is not recorded (its `history` is false);
 * `unavailable`: a mounted space, which has no history; `ready`: a managed
 * space that the history records.
 */
export function historyAvailability(
	added: readonly AddedAddon[],
	place: {
		collection: string | null;
		space: Pick<Space, 'kind' | 'history'> | null;
		ready: boolean;
	}
): 'hidden' | 'unavailable' | 'ready' {
	if (!added.some((addon) => addon.id === 'history' && addon.state === 'added')) return 'hidden';
	if (place.collection !== null || !place.ready || place.space === null) return 'hidden';
	if (place.space.kind === 'mounted') return 'unavailable';
	return place.space.history ? 'ready' : 'hidden';
}

/** Whether the versions of a file of this space can be asked: the component is added and the space records its history. */
export function versionsAvailable(
	added: readonly AddedAddon[],
	space: Pick<Space, 'kind' | 'history'> | undefined
): boolean {
	return historyAdded(added) && space !== undefined && space.kind !== 'mounted' && space.history;
}

/** Whether the history component is added and running (the details panel and the trash ask this). */
export function historyAdded(added: readonly AddedAddon[]): boolean {
	return added.some((addon) => addon.id === 'history' && addon.state === 'added');
}
