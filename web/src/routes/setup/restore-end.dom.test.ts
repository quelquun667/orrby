import { goto } from '$app/navigation';
import { flushSync, mount, unmount } from 'svelte';
import { toast } from 'svelte-sonner';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { api, ApiError } from '#lib/api/index.ts';
import { session } from '#lib/auth/session.svelte.ts';
import * as m from '#lib/paraglide/messages.js';
import type { RestoreJob } from '#lib/serverbackup/types.ts';
import Page from './+page.svelte';

vi.mock('$app/navigation', () => ({ goto: vi.fn() }));
vi.mock('$app/paths', () => ({ resolve: (path: string) => path }));
vi.mock('$app/state', () => ({ page: { url: new URL('http://localhost/setup') } }));
// The job is read every few milliseconds here, not every 2 s.
vi.mock('#lib/serverbackup/restore.ts', async (importOriginal) => ({
	...(await importOriginal<typeof import('#lib/serverbackup/restore.ts')>()),
	JOB_POLL_MS: 5
}));

/*
 * The end of a restore at setup, on the real setup page: once the job is done
 * the server restarts restored, so the setup is "done" and the next read of
 * the job answers 409 `setup_done`. That is the restore's own end: the page
 * shows "Restore done", waits for Orrby to answer again, and goes to the
 * sign-in on a click only. It used to take the 409 for a setup finished
 * elsewhere and leave for the sign-in at once, with an error toast, before
 * the end screen was ever seen.
 */

const RUNNING: RestoreJob = {
	state: 'running',
	step: 'objects',
	objects_done: 1,
	objects_total: 2,
	bytes_done: 10,
	bytes_total: 20,
	error: null
};

let instance: object | null = null;

afterEach(() => {
	if (instance) void unmount(instance);
	instance = null;
	document.body.innerHTML = '';
	vi.restoreAllMocks();
	vi.unstubAllGlobals();
	vi.mocked(goto).mockReset();
});

async function settle(rounds = 8) {
	for (let i = 0; i < rounds; i++) {
		await Promise.resolve();
		flushSync();
		await new Promise((resolve) => setTimeout(resolve, 10));
	}
}

/** The page, past the code and the choice, following a restore under way that ends with `last`. */
async function restoreEndingWith(last: () => Promise<never> | Promise<unknown>) {
	vi.spyOn(api, 'verifySetupCode').mockResolvedValue(undefined as never);
	const state = vi
		.spyOn(api.serverBackup, 'restoreState')
		.mockResolvedValueOnce({
			folder: { path: '/data', archives: [] },
			upload: null,
			job: RUNNING
		})
		.mockImplementation(last as never);
	vi.spyOn(api, 'setupStatus').mockResolvedValue({ done: true } as never);
	vi.spyOn(session, 'load').mockResolvedValue();
	vi.stubGlobal(
		'fetch',
		vi.fn(async () => new Response('ok', { status: 200 }))
	);
	const failed = vi.spyOn(toast, 'error');
	instance = mount(Page, { target: document.body });
	await settle();
	const field = document.getElementById('setup-code') as HTMLInputElement;
	field.value = 'ABCD-EFGH-JKLM';
	field.dispatchEvent(new Event('input', { bubbles: true }));
	document
		.querySelector('form')!
		.dispatchEvent(new SubmitEvent('submit', { cancelable: true, bubbles: true }));
	await settle();
	document.querySelector<HTMLButtonElement>('[data-mode="restore"]')!.click();
	await settle(12);
	return { state, failed };
}

describe('the end of a restore at setup', () => {
	it('shows the end screen on 409 setup_done during the wait, and leaves only on a click', async () => {
		const { state, failed } = await restoreEndingWith(() =>
			Promise.reject(new ApiError(409, 'setup_done', 'Setup has already been done.'))
		);
		expect(state.mock.calls.length).toBeGreaterThanOrEqual(2);
		const done = document.querySelector('[data-restore-done]');
		expect(done?.textContent).toContain(m.restore_done_title());
		expect(done?.textContent).toContain(m.restore_done_ready());
		expect(goto).not.toHaveBeenCalled();
		expect(failed).not.toHaveBeenCalled();
		// The button's coming is said by the status line, and the focus is on it.
		const status = done?.querySelector('[role="status"]');
		expect(status?.textContent).toContain(m.restore_done_open());
		// That sentence is for a screen reader only: the button is in plain sight.
		expect(status?.querySelector('.sr-only')?.textContent).toBe(m.restore_done_ready_button());
		const open = document.querySelector<HTMLButtonElement>('[data-restore-open]');
		expect(document.activeElement).toBe(open);

		document.querySelector<HTMLButtonElement>('[data-restore-open]')!.click();
		await settle();
		expect(goto).toHaveBeenCalledWith('/login');
	});

	it('shows the end screen too when the job is read as done, and stays there', async () => {
		await restoreEndingWith(() =>
			Promise.resolve({
				folder: { path: '/data', archives: [] },
				upload: null,
				job: { ...RUNNING, state: 'done' }
			})
		);
		expect(document.querySelector('[data-restore-done]')?.textContent).toContain(
			m.restore_done_ready()
		);
		expect(goto).not.toHaveBeenCalled();
	});
});
