import { flushSync, mount, unmount } from 'svelte';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { explorer } from '#lib/files/explorer.svelte.ts';

/*
 * The app layout draws ExplorerRoute on every route once an explorer route
 * was loaded (#199): it shows the explorer of the route's place, and nothing
 * on the other routes.
 */

const route = vi.hoisted(() => ({ id: '/(app)/trash', params: {} as Record<string, string> }));
vi.mock('$app/state', () => ({
	page: {
		get route() {
			return { id: route.id };
		},
		get params() {
			return route.params;
		},
		url: new URL('http://localhost/'),
		state: {}
	}
}));

const { default: ExplorerRoute } = await import('./ExplorerRoute.svelte');

let mounted: object | null = null;

afterEach(() => {
	if (mounted) void unmount(mounted);
	mounted = null;
	document.body.innerHTML = '';
	vi.restoreAllMocks();
});

function show(id: string, params: Record<string, string> = {}) {
	route.id = id;
	route.params = params;
	mounted = mount(ExplorerRoute, { target: document.body });
	flushSync();
}

describe('the explorer drawn by the app layout (#199)', () => {
	it('draws nothing on a route that is not the explorer', () => {
		const open = vi.spyOn(explorer, 'open').mockResolvedValue();
		show('/(app)/trash');
		expect(document.body.querySelector('section')).toBeNull();
		expect(open).not.toHaveBeenCalled();
	});

	it("opens the route's place", () => {
		const open = vi.spyOn(explorer, 'open').mockResolvedValue();
		show('/(app)/files/[id]', { id: 'b' });
		expect(open).toHaveBeenCalledExactlyOnceWith({
			folderId: 'b',
			spaceId: undefined,
			collection: undefined
		});
		expect(document.body.querySelector('section')).not.toBeNull();
	});
});
