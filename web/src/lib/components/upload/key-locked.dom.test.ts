import { flushSync, mount, unmount } from 'svelte';
import { afterEach, describe, expect, it, vi } from 'vitest';
import * as m from '#lib/paraglide/messages.js';
import { activity } from '#lib/tasks/activity.svelte.ts';
import { classifyFailure } from '#lib/upload/failure.ts';
import type { EngineEvents, EngineHandle, EngineJob, UploadEngine } from '#lib/upload/engine.ts';
import { uploads } from '#lib/upload/index.ts';
import UploadPanel from './UploadPanel.svelte';

/*
 * A file the server kept because the files key is locked (503
 * files_key_locked): the panel says why, with the way out, and still offers
 * Retry (the key comes back, the next request finishes the upload).
 */
vi.mock('#lib/api/index.ts', () => ({
	MOCK_API: true,
	api: { listTasks: vi.fn().mockResolvedValue({ tasks: [], cursor: 1 }) },
	onPasswordChangeRequired: vi.fn(),
	onAddonNotFound: vi.fn(),
	onOriginRefused: vi.fn()
}));
vi.mock('#lib/upload/index.ts', async () => {
	const { UploadQueueState } = await import('#lib/upload/queue.svelte.ts');
	const { classifyFailure } = await import('#lib/upload/failure.ts');
	const fake: UploadEngine = {
		create: (_job: EngineJob, events: EngineEvents): EngineHandle => ({
			start: () =>
				queueMicrotask(() => events.onError(classifyFailure(503, 'files_key_locked'))),
			pause: () => {},
			cancel: async () => {}
		})
	};
	return {
		uploads: new UploadQueueState({ engine: fake, createFolder: async () => ({ id: 'f' }) })
	};
});
vi.mock('$app/paths', () => ({
	resolve: (route: string) => route,
	base: '',
	asset: (p: string) => p
}));

let panel: object | null = null;

async function settle() {
	for (let i = 0; i < 6; i++) {
		await Promise.resolve();
		flushSync();
		await new Promise((resolve) => setTimeout(resolve, 10));
	}
}

afterEach(async () => {
	if (panel) void unmount(panel);
	panel = null;
	await uploads.cancelAll();
	uploads.clearFinished();
	activity.stop();
	vi.restoreAllMocks();
	document.body.innerHTML = '';
});

describe('an upload kept while the files key is locked', () => {
	it('says the key is locked, and offers Retry', async () => {
		uploads.enqueue(
			[{ file: new File([new Uint8Array(10)], 'plan.txt'), relativePath: 'plan.txt' }],
			{
				spaceId: 1,
				parentId: null
			}
		);
		panel = mount(UploadPanel, { target: document.body });
		await settle();
		const text = document.body.textContent ?? '';
		expect(text).toContain(m.upload_error_key_locked({ name: 'plan.txt' }));
		expect(text).not.toContain(m.upload_error_unknown({ name: 'plan.txt' }));
		const retry = document.querySelector(
			`button[aria-label="${m.upload_action_for({ action: m.action_retry(), name: 'plan.txt' })}"]`
		);
		expect(retry).not.toBeNull();
	});

	it('is the kind of the server code, 503 or not', () => {
		expect(classifyFailure(503, 'files_key_locked').kind).toBe('key_locked');
	});
});
