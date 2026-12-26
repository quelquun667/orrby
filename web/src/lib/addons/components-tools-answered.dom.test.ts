import { flushSync, mount, unmount } from 'svelte';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { api } from '#lib/api/index.ts';
import { createMockApi } from '#lib/api/mock.ts';
import type { AdminAddonsResponse } from '#lib/api/types.ts';
import { session } from '#lib/auth/session.svelte.ts';
import { pending } from '#lib/forms/pending.svelte.ts';
import * as m from '#lib/paraglide/messages.js';
import { TOOLS_COMMAND, TOOLS_POLL_MAX, TOOLS_POLL_MS } from './model.ts';
import PageHost from './ComponentPageHost.test-host.svelte';
import ListHost from './ComponentsHost.test-host.svelte';

/*
 * A check of the Tools service that runs once an answer is known (#160):
 * the server says `toolsChecking` (a check runs) and `toolsAnswered` (an
 * answer was learnt before it). The card, the header and the page of a
 * component say "Checking..." only before the first answer; otherwise they
 * show the last one (the command that starts the container). The page still
 * reads the list again during that check, and the status region speaks only
 * when the answer changes.
 */
let instance: object | null = null;

function memoryStorage(): Pick<Storage, 'getItem' | 'setItem'> {
	let saved: string | null = null;
	return { getItem: () => saved, setItem: (_key, value) => (saved = value) };
}

/** Video previews wait for Tools; the check and the answer as given. */
async function listWith(
	toolsChecking: boolean,
	toolsAnswered: boolean
): Promise<AdminAddonsResponse> {
	const mock = createMockApi({
		latencyMs: 0,
		preset: 'ready',
		demoAddons: 'checking',
		storage: memoryStorage()
	});
	const list = await mock.adminAddons();
	expect(list.addons.find((a) => a.id === 'videopreviews')?.state).toBe('waiting_tools');
	return { ...list, toolsAvailable: false, toolsChecking, toolsAnswered };
}

/** The same list once the Tools container runs and the check found it. */
function running(list: AdminAddonsResponse, toolsChecking = false): AdminAddonsResponse {
	return {
		...list,
		toolsAvailable: true,
		toolsChecking,
		toolsAnswered: true,
		addons: list.addons.map((a) =>
			a.id === 'videopreviews' ? { ...a, state: 'added' as const } : a
		)
	};
}

async function flush() {
	for (let i = 0; i < 6; i++) {
		await Promise.resolve();
		flushSync();
	}
}

async function openList(read: ReturnType<typeof vi.fn>) {
	vi.spyOn(api, 'adminAddons').mockImplementation(read as never);
	instance = mount(ListHost, { target: document.body });
	await flush();
}

async function openPage(read: ReturnType<typeof vi.fn>) {
	vi.spyOn(api, 'adminAddons').mockImplementation(read as never);
	instance = mount(PageHost, { target: document.body, props: { id: 'videopreviews' } });
	await flush();
}

async function wait(ms: number) {
	await vi.advanceTimersByTimeAsync(ms);
	await flush();
}

const card = () => document.querySelector<HTMLElement>('[data-addon="videopreviews"]')!;
const region = () => document.querySelector<HTMLElement>('[data-tools-status]')!;
const badge = () => document.querySelector<HTMLElement>('[data-addon-header] [data-status-badge]')!;

beforeEach(() => {
	session.addons = [];
	vi.useFakeTimers();
});

afterEach(() => {
	if (instance) void unmount(instance);
	instance = null;
	pending.settleWaiting(false);
	document.body.innerHTML = '';
	vi.useRealTimers();
	vi.restoreAllMocks();
});

// [toolsChecking, toolsAnswered, "Checking..." shown]
const CASES: [boolean, boolean, boolean][] = [
	[false, false, false],
	[true, false, true],
	[false, true, false],
	[true, true, false]
];

describe('the card says "Checking..." only before the first answer', () => {
	it.each(CASES)(
		'checking %s, answered %s: checking shown %s',
		async (checking, answered, shown) => {
			const list = await listWith(checking, answered);
			await openList(vi.fn(async () => list));
			const video = card();
			expect(video.dataset.status).toBe('waiting_tools');
			expect(video.querySelector('[data-tools-checking]') !== null).toBe(shown);
			expect(video.textContent!.includes(m.addons_state_checking_tools())).toBe(shown);
			expect(video.textContent!.includes(TOOLS_COMMAND)).toBe(!shown);
			expect(video.textContent!.includes(m.addons_state_waiting_tools())).toBe(!shown);
		}
	);
});

describe('the page of a component says "Checking..." only before the first answer', () => {
	it.each(CASES)(
		'checking %s, answered %s: checking shown %s',
		async (checking, answered, shown) => {
			const list = await listWith(checking, answered);
			await openPage(vi.fn(async () => list));
			expect(badge().textContent!.trim()).toBe(
				shown ? m.addons_state_checking_tools() : m.addons_state_waiting_tools()
			);
			expect(document.querySelector('[data-tools-checking]') !== null).toBe(shown);
			expect(document.querySelector('[data-tools-waiting]') !== null).toBe(!shown);
			expect(document.body.textContent!.includes(TOOLS_COMMAND)).toBe(!shown);
		}
	);
});

describe('a check that runs once the answer is known', () => {
	it('keeps reading the list, and shows the container as soon as it answers', async () => {
		const list = await listWith(true, true);
		const read = vi
			.fn()
			.mockResolvedValueOnce(list)
			.mockResolvedValueOnce(list)
			.mockResolvedValueOnce(list)
			.mockResolvedValue(running(list));
		await openList(read);
		expect(card().querySelector('[data-tools-checking]')).toBeNull();
		await wait(TOOLS_POLL_MS * 2);
		expect(read).toHaveBeenCalledTimes(3);
		expect(card().dataset.status).toBe('waiting_tools');
		await wait(TOOLS_POLL_MS);
		expect(read).toHaveBeenCalledTimes(4);
		expect(card().dataset.status).toBe('running');
		await wait(TOOLS_POLL_MS * 5);
		expect(read).toHaveBeenCalledTimes(4);
	});

	it('reads a bounded number of times, and never says to reload', async () => {
		const list = await listWith(true, true);
		const read = vi.fn(async () => list);
		await openList(read);
		await wait(TOOLS_POLL_MS * (TOOLS_POLL_MAX + 10));
		expect(read).toHaveBeenCalledTimes(1 + TOOLS_POLL_MAX);
		expect(card().querySelector('[data-tools-checking]')).toBeNull();
		expect(card().textContent).not.toContain(m.addons_tools_checking_stalled());
		expect(card().textContent).toContain(TOOLS_COMMAND);
	});
});

describe('the status region speaks only when the answer changes', () => {
	it('says nothing at the end of a check that finds the same answer', async () => {
		const list = await listWith(true, true);
		const read = vi
			.fn()
			.mockResolvedValueOnce(list)
			.mockResolvedValue({ ...list, toolsChecking: false });
		await openList(read);
		expect(region().textContent).toBe('');
		await wait(TOOLS_POLL_MS);
		expect(read).toHaveBeenCalledTimes(2);
		expect(region().textContent).toBe('');
	});

	it('says the service is available when the answer turns from no to yes', async () => {
		const list = await listWith(true, true);
		const read = vi.fn().mockResolvedValueOnce(list).mockResolvedValue(running(list));
		await openList(read);
		expect(region().textContent).toBe('');
		await wait(TOOLS_POLL_MS);
		expect(region().textContent).toBe(m.addons_tools_status_ready());
	});

	it('says the service is not available when the answer turns from yes to no', async () => {
		const list = await listWith(true, true);
		const up = running(list, true);
		const read = vi.fn().mockResolvedValueOnce(up).mockResolvedValue(list);
		await openList(read);
		expect(region().textContent).toBe('');
		await wait(TOOLS_POLL_MS);
		expect(card().dataset.status).toBe('waiting_tools');
		expect(region().textContent).toBe(m.addons_tools_status_down());
	});

	it('says "Checking..." before the first answer, then the answer once', async () => {
		const first = await listWith(true, false);
		const read = vi
			.fn()
			.mockResolvedValueOnce(first)
			.mockResolvedValueOnce({ ...first, toolsChecking: true, toolsAnswered: true })
			.mockResolvedValue({ ...first, toolsChecking: false, toolsAnswered: true });
		await openList(read);
		expect(region().textContent).toBe(m.addons_tools_status_checking());
		await wait(TOOLS_POLL_MS);
		expect(region().textContent).toBe(m.addons_tools_status_down());
		// The check ends with the same answer: the region keeps it, it does not say "Checking..." again.
		await wait(TOOLS_POLL_MS);
		expect(read).toHaveBeenCalledTimes(3);
		expect(region().textContent).toBe(m.addons_tools_status_down());
	});
});
