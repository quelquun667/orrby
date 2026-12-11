import { flushSync, mount, unmount } from 'svelte';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import * as m from '#lib/paraglide/messages.js';
import { shell } from '#lib/shell/shell.svelte.ts';
import { activity } from '#lib/tasks/activity.svelte.ts';
import { uploads } from '#lib/upload/index.ts';
import UploadPanel from './UploadPanel.svelte';

/*
 * "Cancel all" in the Activity panel (issue #101): the button while something
 * is left, the question with the counts, the safe focus, Escape, Tab, the
 * focus back, and the page no longer asking to stay once everything stopped.
 */
const engine = vi.hoisted(() => ({ ended: 0 }));
vi.mock('#lib/api/index.ts', () => ({
	MOCK_API: true,
	api: { listTasks: vi.fn().mockResolvedValue({ tasks: [], cursor: 1 }) },
	onPasswordChangeRequired: vi.fn(),
	onAddonNotFound: vi.fn()
}));
vi.mock('#lib/upload/index.ts', async () => {
	const { UploadQueueState } = await import('#lib/upload/queue.svelte.ts');
	const fake = {
		create: () => ({
			start: () => {},
			pause: () => {},
			cancel: async () => {
				engine.ended++;
			}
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

function files(count: number) {
	return Array.from({ length: count }, (_, i) => ({
		file: new File([new Uint8Array(10)], `f${i}.txt`),
		relativePath: `f${i}.txt`
	}));
}

async function show(count: number) {
	uploads.enqueue(files(count), { spaceId: 1, parentId: null });
	panel = mount(UploadPanel, { target: document.body });
	await settle();
}

const button = () => document.querySelector<HTMLButtonElement>('[data-testid="cancel-all"]');
const dialog = () => document.querySelector<HTMLElement>('[role="alertdialog"], [role="dialog"]');

beforeEach(() => {
	engine.ended = 0;
});

afterEach(async () => {
	if (panel) void unmount(panel);
	panel = null;
	await uploads.cancelAll();
	uploads.clearFinished();
	activity.stop();
	vi.restoreAllMocks();
	document.body.innerHTML = '';
});

describe('Cancel all, on a computer', () => {
	it('is in the header while files are left, and gone when none is', async () => {
		await show(7);
		expect(button()?.textContent?.trim()).toBe(m.upload_cancel_all());
		await uploads.cancelAll();
		await settle();
		expect(button()).toBeNull();
	});

	it('asks with the count left, puts the focus on "Keep uploading" and cancels nothing yet', async () => {
		await show(9);
		const opener = button()!;
		opener.focus();
		opener.click();
		await settle();
		const box = dialog()!;
		expect(box).not.toBeNull();
		expect(box.textContent).toContain(m.upload_cancel_all_title({ count: 9 }));
		expect(box.textContent).toContain(m.upload_cancel_all_sent_none());
		const buttons = [
			...box.querySelectorAll<HTMLButtonElement>('[data-slot="dialog-footer"] button')
		];
		expect(buttons.map((b) => b.textContent?.trim())).toEqual([
			m.upload_cancel_all_keep(),
			m.upload_cancel_all()
		]);
		expect(document.activeElement).toBe(buttons[0]);
		expect(uploads.summary.active).toBe(9);
		expect(engine.ended).toBe(0);
	});

	it('says how many files already sent stay', async () => {
		await show(6);
		// Two files end through the queue before the person asks.
		uploads.tasks[0].status = 'done';
		uploads.tasks[1].status = 'done';
		await settle();
		button()!.click();
		await settle();
		expect(dialog()!.textContent).toContain(m.upload_cancel_all_title({ count: 4 }));
		expect(dialog()!.textContent).toContain(m.upload_cancel_all_sent({ count: 2 }));
	});

	it('closes on Escape, the upload goes on and the focus returns to the button', async () => {
		await show(4);
		const opener = button()!;
		opener.focus();
		opener.click();
		await settle();
		document.activeElement!.dispatchEvent(
			new KeyboardEvent('keydown', { key: 'Escape', bubbles: true, cancelable: true })
		);
		await settle();
		expect(dialog()).toBeNull();
		expect(uploads.summary.active).toBe(4);
		expect(engine.ended).toBe(0);
		expect(document.activeElement).toBe(opener);
	});

	it('keeps Tab inside the question', async () => {
		await show(4);
		button()!.click();
		await settle();
		const box = dialog()!;
		const controls = [...box.querySelectorAll<HTMLButtonElement>('button')];
		controls.at(-1)!.focus();
		controls
			.at(-1)!
			.dispatchEvent(
				new KeyboardEvent('keydown', { key: 'Tab', bubbles: true, cancelable: true })
			);
		await settle();
		expect(box.contains(document.activeElement)).toBe(true);
	});

	it('cancels everything on "Cancel all", ends the uploads, and the page may close', async () => {
		await show(12);
		const unload = () => {
			const event = new Event('beforeunload', { cancelable: true });
			window.dispatchEvent(event);
			return event.defaultPrevented;
		};
		expect(unload()).toBe(true);
		button()!.click();
		await settle();
		const confirm = dialog()!.querySelectorAll<HTMLButtonElement>(
			'[data-slot="dialog-footer"] button'
		)[1];
		confirm.click();
		await settle();
		expect(uploads.tasks.every((task) => task.status === 'cancelled')).toBe(true);
		// The 5 that were sending were ended on the server.
		expect(engine.ended).toBe(5);
		expect(uploads.timeLeft).toBeNull();
		expect(unload()).toBe(false);
		expect(button()).toBeNull();
		expect(document.body.textContent).toContain(m.upload_status_cancelled());
	});
});

describe('Cancel all, on a phone', () => {
	it('is in the header of the opened list', async () => {
		vi.spyOn(shell, 'isPhone', 'get').mockReturnValue(true);
		await show(5);
		expect(button()).toBeNull();
		document
			.querySelector<HTMLButtonElement>('button[aria-label^="' + m.activity_open() + '"]')!
			.click();
		await settle();
		expect(button()?.textContent?.trim()).toBe(m.upload_cancel_all());
	});
});
