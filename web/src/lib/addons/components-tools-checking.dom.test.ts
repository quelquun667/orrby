import { flushSync, mount, unmount } from 'svelte';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { api } from '#lib/api/index.ts';
import { createMockApi } from '#lib/api/mock.ts';
import type { AdminAddonsResponse } from '#lib/api/types.ts';
import { session } from '#lib/auth/session.svelte.ts';
import { pending } from '#lib/forms/pending.svelte.ts';
import * as m from '#lib/paraglide/messages.js';
import { TOOLS_COMMAND, TOOLS_POLL_MAX, TOOLS_POLL_MS } from './model.ts';
import Host from './ComponentsHost.test-host.svelte';

/*
 * Administration > Components while the server still checks the Tools service
 * (#344): the list comes at once with the last known state and
 * `toolsChecking`, the card that waits for Tools says "Checking..." instead of
 * showing its command, the page reads the list again after a short delay, and
 * stops after a bounded number of reads (the card then says to reload). A
 * region that stays on the page announces the check and its result.
 */
let instance: object | null = null;

function memoryStorage(): Pick<Storage, 'getItem' | 'setItem'> {
	let saved: string | null = null;
	return { getItem: () => saved, setItem: (_key, value) => (saved = value) };
}

/** The list of the `checking` demo: video previews wait for Tools, which is being checked. */
async function checkingList(): Promise<AdminAddonsResponse> {
	const mock = createMockApi({
		latencyMs: 0,
		preset: 'ready',
		demoAddons: 'checking',
		storage: memoryStorage()
	});
	const list = await mock.adminAddons();
	expect(list.toolsChecking).toBe(true);
	return list;
}

/** The same list once the check ended and the service answers. */
function answered(list: AdminAddonsResponse): AdminAddonsResponse {
	return {
		toolsAvailable: true,
		toolsChecking: false,
		toolsUnneeded: false,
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

async function open(read: ReturnType<typeof vi.fn>) {
	vi.spyOn(api, 'adminAddons').mockImplementation(read as never);
	instance = mount(Host, { target: document.body });
	await flush();
}

/** Lets `ms` of the page's clock pass, and the reads it starts end. */
async function wait(ms: number) {
	await vi.advanceTimersByTimeAsync(ms);
	await flush();
}

const region = () => document.querySelector<HTMLElement>('[data-tools-status]')!;
const saveBar = () => document.querySelector<HTMLElement>('[data-slot="save-bar"]');

/** Adds the first component of the demo that is not added yet, and saves. */
async function addOneAndSave() {
	document
		.querySelector<HTMLButtonElement>('[data-addon][data-status="available"] button')!
		.click();
	await flush();
	const save = [...saveBar()!.querySelectorAll('button')].find(
		(b) => b.textContent?.trim() === m.action_save()
	);
	save!.click();
	await flush();
}

const card = (id: string) => document.querySelector<HTMLElement>(`[data-addon="${id}"]`)!;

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

describe('the Tools service is being checked', () => {
	it('says "Checking..." on the card that waits for it, not the command to start it', async () => {
		const list = await checkingList();
		await open(vi.fn(async () => list));
		const video = card('videopreviews');
		expect(video.dataset.status).toBe('waiting_tools');
		const row = video.querySelector('[data-tools-checking]');
		expect(row).not.toBeNull();
		expect(row!.textContent).toContain(m.addons_tools_checking_title());
		expect(video.textContent).toContain(m.addons_state_checking_tools());
		expect(video.textContent).not.toContain(TOOLS_COMMAND);
		expect(video.textContent).not.toContain(m.addons_state_waiting_tools());
	});

	it('shows the command again when the answer is that the service does not run', async () => {
		const list = await checkingList();
		await open(vi.fn(async () => ({ ...list, toolsChecking: false })));
		const video = card('videopreviews');
		expect(video.querySelector('[data-tools-checking]')).toBeNull();
		expect(video.textContent).toContain(TOOLS_COMMAND);
		expect(video.textContent).toContain(m.addons_state_waiting_tools());
	});

	it('reads the list again after a short delay and shows the answer when the check ends', async () => {
		const list = await checkingList();
		const read = vi.fn().mockResolvedValueOnce(list).mockResolvedValue(answered(list));
		await open(read);
		expect(read).toHaveBeenCalledTimes(1);
		await wait(TOOLS_POLL_MS - 1);
		expect(read).toHaveBeenCalledTimes(1);
		await wait(1);
		expect(read).toHaveBeenCalledTimes(2);
		const video = card('videopreviews');
		expect(video.dataset.status).toBe('running');
		expect(video.querySelector('[data-tools-checking]')).toBeNull();
		// The check ended: nothing is read any more.
		await wait(TOOLS_POLL_MS * 5);
		expect(read).toHaveBeenCalledTimes(2);
	});

	it('stops reading after a bounded number of times, keeps the last state and says to reload', async () => {
		const list = await checkingList();
		const read = vi.fn(async () => list);
		await open(read);
		const row = () => card('videopreviews').querySelector('[data-tools-checking]');
		expect(row()!.textContent).toContain(m.addons_tools_checking_text());
		await wait(TOOLS_POLL_MS * (TOOLS_POLL_MAX + 10));
		expect(read).toHaveBeenCalledTimes(1 + TOOLS_POLL_MAX);
		expect(row()).not.toBeNull();
		expect(row()!.textContent).toContain(m.addons_tools_checking_stalled());
		expect(row()!.textContent).not.toContain(m.addons_tools_checking_text());
	});

	it('says to reload when a read fails, not that the card updates by itself', async () => {
		const list = await checkingList();
		const read = vi.fn().mockResolvedValueOnce(list).mockRejectedValue(new Error('offline'));
		await open(read);
		await wait(TOOLS_POLL_MS);
		const row = card('videopreviews').querySelector('[data-tools-checking]')!;
		expect(row.textContent).toContain(m.addons_tools_checking_stalled());
	});

	it('keeps the last state when a read fails, and does not read again', async () => {
		const list = await checkingList();
		const read = vi.fn().mockResolvedValueOnce(list).mockRejectedValue(new Error('offline'));
		await open(read);
		await wait(TOOLS_POLL_MS * 3);
		expect(read).toHaveBeenCalledTimes(2);
		expect(card('videopreviews').querySelector('[data-tools-checking]')).not.toBeNull();
	});
});

describe('the page announces the check and its result', () => {
	it('keeps one status region, empty before any check, that says the check runs', async () => {
		const list = await checkingList();
		await open(vi.fn(async () => list));
		expect(
			document.querySelectorAll('[role="status"]:not([data-results-status])')
		).toHaveLength(1);
		expect(region().getAttribute('role')).toBe('status');
		expect(region().classList.contains('sr-only')).toBe(true);
		expect(region().textContent).toBe(m.addons_tools_status_checking());
	});

	it('says the service is available once the check ended with an answer', async () => {
		const list = await checkingList();
		const read = vi.fn().mockResolvedValueOnce(list).mockResolvedValue(answered(list));
		await open(read);
		expect(region().textContent).toBe(m.addons_tools_status_checking());
		await wait(TOOLS_POLL_MS);
		expect(region().textContent).toBe(m.addons_tools_status_ready());
		expect(
			document.querySelectorAll('[role="status"]:not([data-results-status])')
		).toHaveLength(1);
	});

	it('says the service is not available once the check ended without one', async () => {
		const list = await checkingList();
		const read = vi
			.fn()
			.mockResolvedValueOnce(list)
			.mockResolvedValue({ ...list, toolsChecking: false });
		await open(read);
		await wait(TOOLS_POLL_MS);
		expect(region().textContent).toBe(m.addons_tools_status_down());
	});

	it('stays empty when no check ever ran', async () => {
		const list = await checkingList();
		await open(vi.fn(async () => ({ ...list, toolsChecking: false })));
		expect(region().textContent).toBe('');
	});
});

describe('the page stops and keeps the newest list', () => {
	it('does not read again once it is closed', async () => {
		const list = await checkingList();
		const read = vi.fn(async () => list);
		await open(read);
		expect(read).toHaveBeenCalledTimes(1);
		await wait(TOOLS_POLL_MS - 1);
		void unmount(instance!);
		instance = null;
		await wait(TOOLS_POLL_MS * 5);
		expect(read).toHaveBeenCalledTimes(1);
	});

	it('does not overwrite a list that arrived while it was reading', async () => {
		const list = await checkingList();
		let late!: (value: AdminAddonsResponse) => void;
		const read = vi
			.fn()
			.mockResolvedValueOnce(list)
			.mockImplementationOnce(
				() => new Promise<AdminAddonsResponse>((resolve) => (late = resolve))
			);
		await open(read);
		vi.spyOn(api, 'applyAddons').mockResolvedValue(answered(list));
		await wait(TOOLS_POLL_MS);
		expect(read).toHaveBeenCalledTimes(2);
		// A save answers while the read is still on its way.
		await addOneAndSave();
		expect(card('videopreviews').dataset.status).toBe('running');
		// The read ends with the older list: it must not replace the saved one.
		late(list);
		await flush();
		expect(card('videopreviews').dataset.status).toBe('running');
		expect(card('videopreviews').querySelector('[data-tools-checking]')).toBeNull();
		expect(region().textContent).toBe(m.addons_tools_status_ready());
	});

	it('counts the reads again from zero after a save', async () => {
		const list = await checkingList();
		const read = vi.fn(async () => list);
		await open(read);
		await wait(TOOLS_POLL_MS * 5);
		expect(read).toHaveBeenCalledTimes(1 + 5);
		// The save answers with a list that is still being checked.
		vi.spyOn(api, 'applyAddons').mockResolvedValue({ ...list });
		await addOneAndSave();
		await wait(TOOLS_POLL_MS * (TOOLS_POLL_MAX + 10));
		expect(read).toHaveBeenCalledTimes(1 + 5 + TOOLS_POLL_MAX);
	});
});
