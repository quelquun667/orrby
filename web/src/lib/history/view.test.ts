import { beforeEach, describe, expect, it } from 'vitest';
import { createMockApi } from '#lib/api/mock.ts';
import type { Api } from '#lib/api/types.ts';
import { Explorer } from '#lib/files/explorer.svelte.ts';
import { FilesStore } from '#lib/files/files.svelte.ts';
import { SpacesStore } from '#lib/files/spaces.svelte.ts';
import { timeMachine } from './mode.svelte.ts';
import { PastView } from './view.svelte.ts';

/*
 * The cursor of the time machine on the mock's week of history: its stops,
 * the state "in the past" the shell reads, and the one request per instant.
 */
const NOW = Date.UTC(2026, 10, 19, 15, 30);

function mock(): Api {
	let saved: string | null = null;
	return createMockApi({
		latencyMs: 0,
		preset: 'ready',
		now: () => NOW,
		storage: { getItem: () => saved, setItem: (_key, value) => (saved = value) }
	});
}

async function setup() {
	const api = mock();
	const space = (await api.listSpaces()).spaces[0];
	const calls: number[] = [];
	const counting = new Proxy(api, {
		get(target, name: string) {
			const value = target[name as keyof Api] as (...args: unknown[]) => unknown;
			return (...args: unknown[]) => {
				if (name === 'historyChildren') calls.push(args[2] as number);
				return value.apply(target, args);
			};
		}
	}) as Api;
	const view = new PastView(counting, space.id, () => Math.floor(NOW / 1000));
	await view.open(null);
	return { api, view, calls, space };
}

beforeEach(() => timeMachine.close());

describe('the cursor', () => {
	it('starts at the present, with the floor as its first stop', async () => {
		const { view } = await setup();
		expect(view.status).toBe('ready');
		expect(view.stops.length).toBeGreaterThan(3);
		expect(view.position).toBe(view.stops.length);
		expect(view.at).toBeNull();
		expect(view.stops[0]).toBe(view.floor);
		expect(timeMachine.past).toBe(false);
	});

	it('shows the past once the cursor leaves the present, and the present again when it comes back', async () => {
		const { view } = await setup();
		timeMachine.open = true;
		await view.go(2);
		expect(view.at).toBe(view.stops[2]);
		expect(timeMachine.at).toBe(view.stops[2]);
		expect(timeMachine.past).toBe(true);
		expect(view.children?.at).toBe(view.stops[2]);
		await view.present();
		expect(timeMachine.past).toBe(false);
		expect(view.children).toBeNull();
	});

	it('clamps the position to the first stop and the present', async () => {
		const { view } = await setup();
		await view.go(-5);
		expect(view.position).toBe(0);
		await view.go(10_000);
		expect(view.position).toBe(view.stops.length);
	});

	it('asks the server once per instant', async () => {
		const { view, calls } = await setup();
		await view.go(1);
		await view.go(2);
		await view.go(1);
		await view.go(2);
		expect(calls).toEqual([view.stops[1], view.stops[2]]);
	});

	it('keeps the date when it goes into a folder', async () => {
		const { view, api } = await setup();
		await view.go(2);
		const at = view.at!;
		const folder = view.children!.items.find((item) => item.isDir && item.now === 'same')!;
		await view.enter(folder.id);
		expect(view.folderId).toBe(folder.id);
		expect(view.at!).toBeLessThanOrEqual(at);
		expect(view.children?.folder?.id).toBe(folder.id);
		void api;
	});

	it('reports a mounted space as unavailable', async () => {
		const api = mock();
		const view = new PastView(
			{
				historyActivity: async () => {
					const { ApiError } = await import('#lib/api/client.ts');
					throw new ApiError(409, 'history_unavailable', 'no history');
				},
				historyChildren: api.historyChildren
			},
			1
		);
		await view.open(null);
		expect(view.status).toBe('error');
		expect(view.failure).toBe('unavailable');
	});
});

describe('writing is cut while the past shows', () => {
	it('turns off the explorer actions that change or send, and brings them back at the present', async () => {
		const { view, api } = await setup();
		const folderView = new Explorer(api, new FilesStore([], () => 'en'), new SpacesStore(api));
		await folderView.open({});
		expect(folderView.status).toBe('ready');
		expect(folderView.mayChange).toBe(true);
		expect(folderView.mayUpload).toBe(true);
		timeMachine.open = true;
		await view.go(1);
		expect(folderView.mayChange).toBe(false);
		expect(folderView.mayUpload).toBe(false);
		await view.present();
		expect(folderView.mayChange).toBe(true);
		expect(folderView.mayUpload).toBe(true);
	});
});
