import type { ExplorerPlace } from './nav.ts';

/*
 * Apart from nav.ts, which the opening loads: only the explorer's routes use
 * it (ExplorerRoute.svelte), so it stays in their chunks (#199).
 */

/**
 * The place an explorer route shows, or null on any other route. One
 * explorer is kept for all these routes and handed this place, so going from
 * a folder to another (or back) only swaps the rows (#199).
 */
export function explorerPlace(
	routeId: string | null,
	params: Partial<Record<string, string>>
): ExplorerPlace | null {
	switch (routeId) {
		case '/(app)/files':
			return {};
		case '/(app)/files/[id]':
			return params.id === undefined ? null : { folderId: params.id };
		case '/(app)/spaces/[id]':
			return params.id === undefined ? null : { spaceId: Number(params.id) };
		case '/(app)/recent':
			return { collection: 'recent' };
		case '/(app)/favorites':
			return { collection: 'favorites' };
		default:
			return null;
	}
}
