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
	onAddonNotFound: vi.fn(),
	onOriginRefused: vi.fn()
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
// The question, not the sheet under it (a sheet is a dialog too).
const dialog = () => document.querySelector<HTMLElement>('[data-slot="dialog-content"]');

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

/**
 * The `z-N` class of a layer of dialog or sheet. jsdom has no layout, so the
 * stacking is read from the real classes of the rendered layers, which is where
 * the phone defect was (a question under the sheet it was asked from, the sheet
 * answering the taps). Where two layers tie, the page order decides in a
 * browser, and it is not the same from one opening to the next (the question was
 * first in the page, the sheet after it), so a tie is not enough: the question
 * must be strictly higher.
 */
const zOf = (element: Element) =>
	Number(/(?:^|\s)z-(\d+)(?:\s|$)/.exec(element.getAttribute('class') ?? '')?.[1] ?? 0);

describe('Cancel all, on a phone', () => {
	async function openSheet(count: number) {
		vi.spyOn(shell, 'isPhone', 'get').mockReturnValue(true);
		await show(count);
		document
			.querySelector<HTMLButtonElement>('button[aria-label^="' + m.activity_open() + '"]')!
			.click();
		await settle();
	}

	it('is in the header of the opened list', async () => {
		await openSheet(5);
		expect(button()?.textContent?.trim()).toBe(m.upload_cancel_all());
	});

	it('asks above the sheet it was asked from, with the focus on "Keep uploading"', async () => {
		await openSheet(6);
		expect(document.querySelector('[data-slot="sheet-content"]')).not.toBeNull();
		button()!.click();
		await settle();
		const box = dialog()!;
		expect(box).not.toBeNull();
		// What is hit at the middle of the question is the question, not the sheet.
		const sheet = [...document.querySelectorAll('[data-slot="sheet-content"]')];
		expect(sheet).toHaveLength(1);
		for (const layer of sheet) expect(zOf(box)).toBeGreaterThan(zOf(layer));
		const keep = box.querySelector<HTMLButtonElement>('[data-slot="dialog-footer"] button')!;
		expect(keep.textContent?.trim()).toBe(m.upload_cancel_all_keep());
		expect(document.activeElement).toBe(keep);
	});

	it('cancels from the question, and the focus stays inside the sheet', async () => {
		await openSheet(6);
		button()!.click();
		await settle();
		dialog()!
			.querySelectorAll<HTMLButtonElement>('[data-slot="dialog-footer"] button')[1]
			.click();
		await settle();
		expect(uploads.tasks.every((task) => task.status === 'cancelled')).toBe(true);
		expect(dialog()).toBeNull();
		const sheet = document.querySelector('[data-slot="sheet-content"]')!;
		expect(sheet.contains(document.activeElement)).toBe(true);
	});
});

describe('the time left for all the files, in words', () => {
	const total = (seconds: number) => {
		uploads.timeLeft = seconds;
		flushSync();
		const lead = m.upload_total_left({ time: '1', count: 2 }).split(' ')[0];
		return [...document.querySelectorAll('span')]
			.filter((span) => span.children.length === 0)
			.map((span) => span.textContent?.trim() ?? '')
			.find((text) => text.startsWith(lead));
	};
	const say = (time: string, count: number) => m.upload_total_left({ time, count });

	it('uses the singular for one unit and the plural beyond', async () => {
		await show(3);
		expect(total(60)).toBe(say(m.upload_duration_m({ minutes: 1 }), 1));
		expect(total(1)).toBe(say(m.upload_duration_s({ seconds: 1 }), 1));
		expect(total(45)).toBe(say(m.upload_duration_s({ seconds: 45 }), 45));
		expect(total(61)).toBe(say(m.upload_duration_m({ minutes: 2 }), 2));
		expect(total(3900)).toBe(say(m.upload_duration_hm({ hours: 1, minutes: 5 }), 2));
	});

	it('is "restante" for one minute or one second in French, and "restantes" beyond', () => {
		expect(m.upload_total_left({ time: '1 min', count: 1 }, { locale: 'fr' })).toBe(
			'Environ 1 min restante'
		);
		expect(m.upload_total_left({ time: '1 s', count: 1 }, { locale: 'fr' })).toBe(
			'Environ 1 s restante'
		);
		expect(m.upload_total_left({ time: '2 min', count: 2 }, { locale: 'fr' })).toBe(
			'Environ 2 min restantes'
		);
		expect(m.upload_total_left({ time: '1 h 5 min', count: 2 }, { locale: 'fr' })).toBe(
			'Environ 1 h 5 min restantes'
		);
		// The time left of one file agrees the same way.
		expect(m.upload_time_left({ time: '1 s', count: 1 }, { locale: 'fr' })).toBe(
			'1 s restante'
		);
		expect(m.upload_time_left({ time: '3 s', count: 3 }, { locale: 'fr' })).toBe(
			'3 s restantes'
		);
		// English does not change with the count.
		expect(m.upload_total_left({ time: '1 min', count: 1 }, { locale: 'en' })).toBe(
			'About 1 min left'
		);
		expect(m.upload_total_left({ time: '2 min', count: 2 }, { locale: 'en' })).toBe(
			'About 2 min left'
		);
	});
});
