import { flushSync, mount, tick, unmount } from 'svelte';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { toast } from 'svelte-sonner';
import { noticePending } from './notice.ts';
import { pending } from './pending.svelte.ts';
import SaveBar from './SaveBar.svelte';

vi.mock('svelte-sonner', () => ({ toast: vi.fn() }));

/*
 * A dialog that puts a change on the pending list (Add the user, Apply) says
 * so in a toast and makes the save bar draw the eye for a moment, without
 * taking the focus.
 */
let instance: object | null = null;
let release: (() => void) | null = null;

beforeEach(() => {
	vi.useFakeTimers();
	vi.mocked(toast).mockClear();
	release = pending.register({ count: 1, save: async () => {}, discard: () => {} });
	instance = mount(SaveBar, { target: document.body });
	flushSync();
});

afterEach(() => {
	if (instance) void unmount(instance);
	instance = null;
	release?.();
	release = null;
	vi.useRealTimers();
	document.body.innerHTML = '';
});

const bar = () => document.querySelector<HTMLElement>('[data-slot="save-bar"]');

describe('noticePending', () => {
	it('shows the toast with the given text', () => {
		noticePending('Added to the list: press Save to create the account.');
		expect(toast).toHaveBeenCalledWith(
			'Added to the list: press Save to create the account.',
			expect.objectContaining({ duration: expect.any(Number) })
		);
	});

	it('makes the bar draw the eye, then stops', async () => {
		expect(bar()?.hasAttribute('data-attention')).toBe(false);
		noticePending('x');
		await tick();
		await vi.advanceTimersByTimeAsync(0);
		flushSync();
		expect(bar()?.hasAttribute('data-attention')).toBe(true);
		await vi.advanceTimersByTimeAsync(2500);
		flushSync();
		expect(bar()?.hasAttribute('data-attention')).toBe(false);
	});

	it('does not move the focus', async () => {
		const other = document.createElement('button');
		document.body.append(other);
		other.focus();
		noticePending('x');
		await tick();
		await vi.advanceTimersByTimeAsync(0);
		flushSync();
		expect(document.activeElement).toBe(other);
	});

	it('plays again on a second notice', async () => {
		noticePending('one');
		await vi.advanceTimersByTimeAsync(0);
		flushSync();
		await vi.advanceTimersByTimeAsync(1000);
		noticePending('two');
		await vi.advanceTimersByTimeAsync(0);
		flushSync();
		expect(bar()?.hasAttribute('data-attention')).toBe(true);
		// The first notice's timer must not cut the second one short.
		await vi.advanceTimersByTimeAsync(1000);
		flushSync();
		expect(bar()?.hasAttribute('data-attention')).toBe(true);
	});
});
