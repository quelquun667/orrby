import { afterEach, describe, expect, it, vi } from 'vitest';
import { createMockApi, MOCK_SETUP_CODE } from '#lib/api/mock.ts';
import type { Api, Space } from '#lib/api/types.ts';
import { Explorer } from './explorer.svelte.ts';
import { FilesStore, LEAVE_MS } from './files.svelte.ts';
import { SpacesStore, SPACES_CHANGE_DEBOUNCE_MS } from './spaces.svelte.ts';
import { UPLOAD_CHANGE_DEBOUNCE_MS, watchUploads } from './usage.ts';

/* Guards of the "bytes used" refresh that the other tests leave open: fixed values on purpose. */
afterEach(() => vi.useRealTimers());

function memoryStorage() {
	const data = new Map<string, string>();
	return {
		getItem: (key: string) => data.get(key) ?? null,
		setItem: (key: string, value: string) => void data.set(key, value)
	};
}

async function mockApi(): Promise<Api> {
	const mock = createMockApi({ storage: memoryStorage(), latencyMs: 0 });
	await mock.setup(MOCK_SETUP_CODE, {
		admin: { username: 'alex', password: 'correct-horse-9' },
		audience: 'personal',
		storage: { mode: 'managed', backend: 'local', mounts: [] }
	});
	return mock;
}

describe('the explorer tells the spaces when the trash changes the bytes used', () => {
	it('on trash and again on undo', async () => {
		vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] });
		const api = await mockApi();
		const spaces = new SpacesStore(api);
		const changed = vi.spyOn(spaces, 'changed');
		const files = new FilesStore([], () => 'en');
		const explorer = new Explorer(api, files, spaces);
		await explorer.open({});
		const id = files.entries[0].id;
		const undo = await explorer.trash(id);
		vi.advanceTimersByTime(LEAVE_MS);
		expect(changed).toHaveBeenCalledTimes(1);
		await undo!();
		expect(changed).toHaveBeenCalledTimes(2);
	});
});

describe('SpacesStore.reset', () => {
	it('cancels a look that was waiting for the burst to end', async () => {
		vi.useFakeTimers();
		const listSpaces = vi.fn().mockResolvedValue({ spaces: [] });
		const spaces = new SpacesStore({ listSpaces } as unknown as Api);
		spaces.changed();
		spaces.reset();
		await vi.advanceTimersByTimeAsync(SPACES_CHANGE_DEBOUNCE_MS * 3);
		expect(listSpaces).not.toHaveBeenCalled();
	});

	it('an answer still on its way does not mark the next person as loaded', async () => {
		let release!: (value: { spaces: Space[] }) => void;
		const listSpaces = vi.fn().mockReturnValue(
			new Promise((resolve) => {
				release = resolve;
			})
		);
		const spaces = new SpacesStore({ listSpaces } as unknown as Api);
		const asking = spaces.refresh();
		spaces.reset();
		release({ spaces: [{ id: 'old' } as unknown as Space] });
		await asking;
		expect(spaces.list).toEqual([]);
		expect(spaces.loaded).toBe(false);
	});
});

describe('watchUploads with its default delay', () => {
	it('waits 300 ms after the last change, no less', async () => {
		vi.useFakeTimers();
		expect(UPLOAD_CHANGE_DEBOUNCE_MS).toBe(300);
		let notify: (target: { spaceId: string; parentId: string | null }) => void = () => {};
		const queue = {
			onChanged: (listener: typeof notify) => {
				notify = listener;
				return () => {};
			}
		};
		const refresh = vi.fn().mockResolvedValue(undefined);
		watchUploads(
			queue as never,
			{ isShowing: () => false, reload: vi.fn() } as never,
			{ refresh } as never
		);
		notify({ spaceId: 's', parentId: null });
		await vi.advanceTimersByTimeAsync(299);
		expect(refresh).not.toHaveBeenCalled();
		await vi.advanceTimersByTimeAsync(2);
		expect(refresh).toHaveBeenCalledTimes(1);
	});
});
