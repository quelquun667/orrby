import { flushSync, mount, unmount } from 'svelte';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { goto } from '$app/navigation';
import type { Task } from '#lib/api/types.ts';
import { explorer } from '#lib/files/explorer.svelte.ts';
import { pending } from '#lib/forms/pending.svelte.ts';
import * as m from '#lib/paraglide/messages.js';
import { activity } from '#lib/tasks/activity.svelte.ts';
import UploadPanel from './UploadPanel.svelte';

/*
 * The Activity panel with conversions (#229): a failed one says why in words,
 * "Show" leads to the folder of the result with it selected, and a conversion
 * just queued opens a folded panel.
 */
const listTasks = vi.hoisted(() => vi.fn());
vi.mock('#lib/api/index.ts', () => ({
	MOCK_API: true,
	api: { listTasks, cancelTask: vi.fn(), retryTask: vi.fn() },
	onPasswordChangeRequired: vi.fn(),
	onAddonNotFound: vi.fn(),
	onOriginRefused: vi.fn()
}));
vi.mock('$app/paths', () => ({
	resolve: (route: string, params?: Record<string, string>) =>
		route.replace(/\[(\w+)\]/g, (_, key: string) => params?.[key] ?? ''),
	base: '',
	asset: (p: string) => p
}));

function task(id: number, state: Task['state'], extra: Partial<Task> = {}): Task {
	return {
		id,
		kind: 'convert.file',
		state,
		progress: 0.4,
		errorCode: null,
		createdAt: 0,
		startedAt: null,
		finishedAt: null,
		input: { id: 'in', name: 'photo.jpg', parentId: 'trips', spaceId: 1 },
		output: null,
		...extra
	};
}

async function settle() {
	for (let i = 0; i < 5; i++) {
		await Promise.resolve();
		flushSync();
		await new Promise((resolve) => setTimeout(resolve, 5));
	}
}

let panel: object | null = null;

async function show(tasks: Task[]) {
	listTasks.mockResolvedValue({ tasks, cursor: 1 });
	panel = mount(UploadPanel, { target: document.body });
	await settle();
}

beforeEach(() => {
	vi.mocked(goto).mockReset();
	vi.mocked(goto).mockResolvedValue(undefined);
	listTasks.mockReset();
});

afterEach(() => {
	if (panel) void unmount(panel);
	panel = null;
	activity.stop();
	pending.barRoom = 0;
	vi.restoreAllMocks();
	document.body.innerHTML = '';
	localStorage.clear();
});

const row = (id: number) => document.querySelector<HTMLElement>(`[data-task="${id}"]`);

describe('a conversion in the Activity panel', () => {
	it('shows its progress under the name of the original', async () => {
		await show([task(1, 'running')]);
		expect(row(1)?.textContent).toContain('photo.jpg');
		expect(row(1)?.textContent).toContain(m.activity_task_running({ percent: 40 }));
	});

	it.each([
		['tools_missing', m.activity_error_tools_missing()],
		['unsupported', m.activity_error_unsupported()],
		['too_large', m.activity_error_too_large()],
		['too_long', m.activity_error_too_long()],
		['quota', m.activity_error_quota()],
		['disk_full', m.activity_error_disk_full()],
		['not_found', m.activity_error_not_found()],
		['forbidden', m.activity_error_forbidden()],
		['unreadable', m.activity_error_unreadable()],
		['timeout', m.activity_error_timeout()],
		['bad_option', m.activity_error_bad_option()],
		['internal', m.activity_error_internal()],
		['unavailable', m.activity_error_unavailable()],
		['failed', m.activity_error_failed()]
	])('says why it failed with %s', async (code, text) => {
		await show([task(2, 'failed', { errorCode: code })]);
		expect(row(2)?.textContent).toContain(text);
	});

	it('leads to the folder of the result, with the result selected, when "Show" is pressed', async () => {
		const out = { id: 'out', name: 'photo.webp', parentId: 'trips', spaceId: 1 };
		const invalidate = vi.spyOn(explorer, 'invalidate').mockImplementation(() => {});
		await show([task(3, 'done', { output: out, progress: 1 })]);
		expect(row(3)?.textContent).toContain(m.activity_task_done({ name: 'photo.webp' }));
		const button = row(3)!.querySelector<HTMLButtonElement>(
			`button[aria-label="${m.upload_action_for({ action: m.activity_show(), name: 'photo.webp' })}"]`
		)!;
		expect(button).not.toBeNull();
		button.click();
		await settle();
		// The folder is asked for again: a list kept from before has no result.
		expect(invalidate).toHaveBeenCalledWith({ spaceId: 1, parentId: 'trips' });
		expect(goto).toHaveBeenCalledWith('/(app)/files/trips?select=out');
	});

	it('opens a folded list when a conversion is queued', async () => {
		await show([task(4, 'running')]);
		const toggle = document.querySelector<HTMLButtonElement>('button[aria-expanded]')!;
		toggle.click();
		flushSync();
		expect(toggle.getAttribute('aria-expanded')).toBe('false');
		activity.announce();
		await settle();
		expect(toggle.getAttribute('aria-expanded')).toBe('true');
	});
});

describe('the Activity panel and the save bar', () => {
	it('moves above the save bar while it shows, so that Save stays in reach', async () => {
		await show([task(5, 'done', { progress: 1 })]);
		const section = document.querySelector<HTMLElement>(
			`section[aria-label="${m.activity_title()}"]`
		)!;
		expect(section).not.toBeNull();
		expect(section.style.bottom).toBe('16px');
		pending.barRoom = 70;
		flushSync();
		expect(section.style.bottom).toBe('82px');
		pending.barRoom = 0;
		flushSync();
		expect(section.style.bottom).toBe('16px');
	});
});
