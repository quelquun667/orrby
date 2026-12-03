import { describe, expect, it, vi } from 'vitest';
import { createMockApi, MOCK_SETUP_CODE, mockAddFile } from '#lib/api/mock.ts';
import type { Api } from '#lib/api/types.ts';
import type { EngineEvents, EngineJob, UploadEngine } from '#lib/upload/engine.ts';
import { UploadQueueState } from '#lib/upload/queue.svelte.ts';
import { Explorer } from './explorer.svelte.ts';
import { FilesStore } from './files.svelte.ts';
import { SpacesStore, SPACES_CHANGE_DEBOUNCE_MS } from './spaces.svelte.ts';
import { TrashStore } from './trash.svelte.ts';
import { watchUploads } from './usage.ts';

function memoryStorage() {
	const data = new Map<string, string>();
	return {
		getItem: (key: string) => data.get(key) ?? null,
		setItem: (key: string, value: string) => void data.set(key, value)
	};
}

/** A mock server with one signed-in person, and a counter of the looks at the spaces. */
async function setup() {
	const storage = memoryStorage();
	const mock = createMockApi({ storage, latencyMs: 0 });
	await mock.setup(MOCK_SETUP_CODE, {
		admin: { username: 'alex', password: 'correct-horse-9' },
		audience: 'personal',
		storage: { mode: 'managed', backend: 'local', mounts: [] }
	});
	let looks = 0;
	const api: Api = new Proxy(mock, {
		get(target, name: string) {
			const value = target[name as keyof Api] as (...args: unknown[]) => unknown;
			return (...args: unknown[]) => {
				if (name === 'listSpaces') looks++;
				return value.apply(target, args);
			};
		}
	});
	const spaces = new SpacesStore(api);
	const explorer = new Explorer(api, new FilesStore([], () => 'en'), spaces);
	// The engine of the tests: the bytes land on the mock server, as at the end of a tus upload.
	const engine: UploadEngine = {
		create(job: EngineJob, events: EngineEvents) {
			void mockAddFile(
				{ spaceId: job.spaceId, parentId: job.parentId },
				{ name: job.filename, size: job.file.size, type: job.file.type },
				{ storage }
			).then((node) => events.onDone(node.id));
			return { start() {}, pause() {}, resume() {}, cancel() {} } as never;
		}
	};
	const queue = new UploadQueueState({
		engine,
		createFolder: async (request) => (await api.createFolder(request)).node
	});
	return { api, spaces, explorer, queue, looks: () => looks };
}

function file(name: string, size: number): { file: File; relativePath: string } {
	return { file: new File([new Uint8Array(size)], name), relativePath: name };
}

describe('the bytes used follow the uploads', () => {
	it('shows the bytes of the files that arrived, from the real queue and server', async () => {
		const { spaces, explorer, queue } = await setup();
		await spaces.load();
		const root = spaces.personal!;
		const base = root.usedBytes!;
		const stop = watchUploads(queue, explorer, spaces, 20);
		queue.enqueue([file('a.bin', 3_000_000), file('b.bin', 50)], {
			spaceId: root.id,
			parentId: null
		});
		await vi.waitFor(() => expect(spaces.personal!.usedBytes).toBe(base + 3_000_050));
		stop();
	});

	it('looks once for a burst of files, not once per file', async () => {
		const { spaces, explorer, queue, looks } = await setup();
		await spaces.load();
		const before = looks();
		const base = spaces.personal!.usedBytes!;
		const stop = watchUploads(queue, explorer, spaces, 50);
		const items = Array.from({ length: 40 }, (_, i) => file(`f${i}.bin`, 10));
		queue.enqueue(items, { spaceId: spaces.personal!.id, parentId: null });
		await vi.waitFor(() => expect(spaces.personal!.usedBytes).toBe(base + 400), {
			timeout: 3000
		});
		expect(looks() - before).toBeLessThanOrEqual(2);
		stop();
	});

	it('stops looking once stopped', async () => {
		const { spaces, explorer, queue } = await setup();
		await spaces.load();
		const base = spaces.personal!.usedBytes!;
		const stop = watchUploads(queue, explorer, spaces, 10);
		stop();
		queue.enqueue([file('a.bin', 10)], { spaceId: spaces.personal!.id, parentId: null });
		await new Promise((resolve) => setTimeout(resolve, 100));
		expect(spaces.personal!.usedBytes).toBe(base);
	});
});

describe('SpacesStore.changed', () => {
	it('turns a burst of changes into one look, after the last', async () => {
		const { spaces, looks } = await setup();
		await spaces.load();
		vi.useFakeTimers();
		try {
			const before = looks();
			for (let i = 0; i < 200; i++) spaces.changed();
			await vi.advanceTimersByTimeAsync(SPACES_CHANGE_DEBOUNCE_MS - 1);
			expect(looks()).toBe(before);
			await vi.advanceTimersByTimeAsync(2);
			expect(looks()).toBe(before + 1);
		} finally {
			vi.useRealTimers();
		}
	});

	it('follows the emptying of the trash', async () => {
		const { api, spaces } = await setup();
		await spaces.load();
		const store = new TrashStore(api, spaces);
		await store.load();
		const before = spaces.personal!.usedBytes!;
		expect(store.items.length).toBeGreaterThan(0);
		await store.empty();
		await vi.waitFor(() => expect(spaces.personal!.usedBytes).toBeLessThan(before));
	});

	it('keeps the newest answer when an older one arrives late', async () => {
		const answers = [
			{ spaces: [{ id: 1, kind: 'personal', usedBytes: 0 }] },
			{ spaces: [{ id: 1, kind: 'personal', usedBytes: 99 }] }
		];
		const resolvers: Array<() => void> = [];
		const api = {
			listSpaces: () =>
				new Promise((resolve) => {
					const answer = answers[resolvers.length];
					resolvers.push(() => resolve(answer));
				})
		} as unknown as Api;
		const spaces = new SpacesStore(api);
		const first = spaces.refresh();
		const second = spaces.refresh();
		resolvers[1]();
		await second;
		resolvers[0]();
		await first;
		expect(spaces.personal!.usedBytes).toBe(99);
	});

	it('drops an answer that was on its way when the session ended', async () => {
		let resolve: (value: unknown) => void = () => {};
		const api = {
			listSpaces: () => new Promise((r) => (resolve = r))
		} as unknown as Api;
		const spaces = new SpacesStore(api);
		const pending = spaces.refresh();
		spaces.reset();
		resolve({ spaces: [{ id: 1, kind: 'personal', usedBytes: 5 }] });
		await pending;
		expect(spaces.list).toEqual([]);
	});
});
