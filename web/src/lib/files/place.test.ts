import { describe, expect, it, vi } from 'vitest';

vi.mock('$app/paths', () => ({ resolve: (route: string) => route }));

const { EXPLORER_ROUTES } = await import('./nav.ts');
const { explorerPlace } = await import('./place.ts');

describe('explorerPlace', () => {
	it('gives the place of each explorer route, and none elsewhere (#199)', () => {
		expect(explorerPlace('/(app)/files', {})).toEqual({});
		expect(explorerPlace('/(app)/files/[id]', { id: 'd' })).toEqual({ folderId: 'd' });
		expect(explorerPlace('/(app)/spaces/[id]', { id: '7' })).toEqual({ spaceId: 7 });
		expect(explorerPlace('/(app)/recent', {})).toEqual({ collection: 'recent' });
		expect(explorerPlace('/(app)/favorites', {})).toEqual({ collection: 'favorites' });
		expect(explorerPlace('/(app)', {})).toBeNull();
		expect(explorerPlace('/(app)/trash', {})).toBeNull();
		expect(explorerPlace(null, {})).toBeNull();
		// Every explorer route has a place, so the layout draws the explorer on each of them.
		for (const route of EXPLORER_ROUTES)
			expect(explorerPlace(route, { id: '1' })).not.toBeNull();
	});
});
