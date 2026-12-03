import { flushSync, mount, unmount } from 'svelte';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { api } from '#lib/api/index.ts';
import { SPACES_CHANGE_DEBOUNCE_MS } from '#lib/files/spaces.svelte.ts';
import LayoutHost from './LayoutHost.test-host.svelte';

/* Coming back to the tab looks at the spaces again, once for a burst of events. */
let instance: object | null = null;
let listSpaces: ReturnType<typeof vi.spyOn>;

beforeEach(() => {
	vi.useFakeTimers();
	listSpaces = vi.spyOn(api, 'listSpaces').mockResolvedValue({ spaces: [] } as never);
});

afterEach(() => {
	if (instance) void unmount(instance);
	instance = null;
	document.body.innerHTML = '';
	vi.useRealTimers();
	vi.restoreAllMocks();
});

describe('the app layout', () => {
	it('reads the spaces again when the tab becomes visible, once for a burst', async () => {
		instance = mount(LayoutHost, {
			target: document.body
		});
		flushSync();
		await vi.advanceTimersByTimeAsync(0);
		const initial = listSpaces.mock.calls.length;

		for (let i = 0; i < 3; i += 1) document.dispatchEvent(new Event('visibilitychange'));
		await vi.advanceTimersByTimeAsync(SPACES_CHANGE_DEBOUNCE_MS + 50);

		expect(listSpaces.mock.calls.length).toBe(initial + 1);
	});

	it('does not read the spaces when the tab goes to the background', async () => {
		instance = mount(LayoutHost, { target: document.body });
		flushSync();
		await vi.advanceTimersByTimeAsync(0);
		const initial = listSpaces.mock.calls.length;
		const hidden = vi.spyOn(document, 'hidden', 'get').mockReturnValue(true);

		document.dispatchEvent(new Event('visibilitychange'));
		await vi.advanceTimersByTimeAsync(SPACES_CHANGE_DEBOUNCE_MS + 50);
		hidden.mockRestore();

		expect(listSpaces.mock.calls.length).toBe(initial);
	});
});
