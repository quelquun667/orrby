import { flushSync, mount, unmount } from 'svelte';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { api } from '#lib/api/index.ts';
import * as m from '#lib/paraglide/messages.js';
import MoveCard from './MoveCard.svelte';
import MoveConfirmDialog from './MoveConfirmDialog.svelte';
import Host from './MoveConfirmHost.test-host.svelte';
import { button, check, click, settle, storage } from './move-fixtures.ts';

/*
 * The window that asks the last question before a storage move: its four
 * sentences, the cap of old versions with its box, and what a dialog owes
 * the person (focus in, Tab kept inside, focus given back).
 */
const GB = 1024 ** 3;
const cap = { from: 50 * GB, to: 5 * GB, prunedBytes: 3 * GB };

let mounted: object[] = [];
afterEach(() => {
	for (const component of mounted) void unmount(component);
	mounted = [];
	document.body.innerHTML = '';
	vi.restoreAllMocks();
});
beforeEach(() => {
	vi.spyOn(api, 'startStorageMove').mockResolvedValue({
		move: {} as never
	});
});

const dialog = () => document.querySelector<HTMLElement>('[data-slot="dialog-content"]');

function show(over: Parameters<typeof check>[0] = {}, props: Record<string, unknown> = {}) {
	mounted.push(
		mount(MoveConfirmDialog, {
			target: document.body,
			props: {
				open: true,
				check: check(over),
				target: 'S3 (orrby-files)',
				onconfirm: vi.fn(),
				...props
			}
		})
	);
	flushSync();
}

describe('the sentences', () => {
	it('says the copy, that Orrby stays usable, that the old storage is kept, and the backup', async () => {
		show({ lastBackupAt: '2026-12-10T08:00:00Z' });
		await settle();
		const text = dialog()?.textContent ?? '';
		expect(text).toContain(m.move_confirm_copy({ target: 'S3 (orrby-files)' }));
		expect(text).toContain(m.move_confirm_use());
		expect(text).toContain(m.move_confirm_old());
		expect(text).toMatch(/Make a server backup first\. Last backup: /);
		expect(text).not.toContain(m.move_confirm_cap_ack());
	});

	it('says there is no backup yet', async () => {
		show();
		await settle();
		expect(dialog()?.textContent).toContain(m.move_confirm_no_backup());
	});
});

describe('history cap', () => {
	it('keeps the button off until the box is ticked, then sends the answer', async () => {
		const onconfirm = vi.fn();
		show({ historyCap: cap }, { onconfirm });
		await settle();
		expect(dialog()?.textContent).toMatch(
			/The cap of old versions goes from .* to .*: about .* of old versions/
		);
		const confirm = button(m.move_confirm_button())!;
		expect(confirm.disabled).toBe(true);
		const box = document.querySelector<HTMLInputElement>('[data-testid="move-confirm-ack"]')!;
		click(box);
		await settle();
		expect(confirm.disabled).toBe(false);
		click(confirm);
		expect(onconfirm).toHaveBeenCalledWith(true);
	});

	it('says only the first half when nothing is erased, and still asks for the box', async () => {
		show({ historyCap: { ...cap, prunedBytes: 0 } });
		await settle();
		const text = dialog()?.textContent ?? '';
		expect(text).toMatch(/The cap of old versions goes from .* to .*\./);
		expect(text).not.toContain('will be erased');
		expect(button(m.move_confirm_button())!.disabled).toBe(true);
	});

	/** The card up to the confirmation, with the keys typed. */
	async function reachConfirmation(answer: Parameters<typeof check>[0]) {
		vi.spyOn(api, 'checkStorageMove').mockResolvedValue(check(answer));
		mounted.push(
			mount(MoveCard, {
				target: document.body,
				props: { storage: storage(), onstarted: vi.fn() }
			})
		);
		await settle();
		const type = (id: string, value: string) => {
			const input = document.getElementById(id) as HTMLInputElement;
			input.value = value;
			input.dispatchEvent(new Event('input', { bubbles: true }));
		};
		type('move-s3-endpoint', 'https://s3.example.org');
		type('move-s3-bucket', 'orrby-files');
		type('move-s3-access-key', 'AKIA');
		type('move-s3-secret-key', 'secret');
		flushSync();
		click(button(m.move_check()));
		await settle();
		click(button(m.move_start()));
		await settle();
	}

	it('sends acceptHistoryCap true once the box was ticked', async () => {
		await reachConfirmation({ historyCap: cap });
		click(document.querySelector('[data-testid="move-confirm-ack"]'));
		await settle();
		click(button(m.move_confirm_button()));
		await settle();
		expect(api.startStorageMove).toHaveBeenCalledOnce();
		expect(vi.mocked(api.startStorageMove).mock.calls[0][0].acceptHistoryCap).toBe(true);
	});

	it('sends acceptHistoryCap false when the cap does not change', async () => {
		await reachConfirmation({});
		click(button(m.move_confirm_button()));
		await settle();
		expect(api.startStorageMove).toHaveBeenCalledOnce();
		expect(vi.mocked(api.startStorageMove).mock.calls[0][0].acceptHistoryCap).toBe(false);
	});
});

describe('the window as a dialog', () => {
	async function opened(over: Parameters<typeof check>[0] = {}) {
		mounted.push(
			mount(Host, {
				target: document.body,
				props: { check: check(over), onconfirm: vi.fn() }
			})
		);
		flushSync();
		const opener = document.querySelector<HTMLButtonElement>('[data-testid="opener"]')!;
		opener.focus();
		click(opener);
		await settle();
		return opener;
	}

	it('puts the focus on its first control', async () => {
		await opened();
		expect(dialog()?.contains(document.activeElement)).toBe(true);
		expect((document.activeElement as HTMLElement).textContent?.trim()).toBe(m.action_cancel());
	});

	it('puts the focus on the box when there is one', async () => {
		await opened({ historyCap: cap });
		expect(document.activeElement).toBe(
			document.querySelector('[data-testid="move-confirm-ack"]')
		);
	});

	it('keeps Tab inside the window', async () => {
		await opened();
		const controls = [...dialog()!.querySelectorAll<HTMLElement>('button:not(:disabled)')];
		const last = controls.at(-1)!;
		last.focus();
		last.dispatchEvent(new KeyboardEvent('keydown', { key: 'Tab', bubbles: true }));
		await settle();
		expect(dialog()?.contains(document.activeElement)).toBe(true);
		expect(document.activeElement).not.toBe(document.body);
	});

	it('gives the focus back to the button that opened it', async () => {
		const opener = await opened();
		document.activeElement?.dispatchEvent(
			new KeyboardEvent('keydown', { key: 'Escape', bubbles: true })
		);
		await settle();
		expect(dialog()).toBeNull();
		expect(document.activeElement).toBe(opener);
	});
});
