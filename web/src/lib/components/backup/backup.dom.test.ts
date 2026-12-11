import { flushSync, mount, unmount } from 'svelte';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { api, ApiError } from '#lib/api/index.ts';
import RestoreConfirmDialog from '#lib/components/setup/RestoreConfirmDialog.svelte';
import * as m from '#lib/paraglide/messages.js';
import { pending } from '#lib/forms/pending.svelte.ts';
import type { BackupState, ScheduleRequest } from '#lib/serverbackup/types.ts';
import ArchiveList from './ArchiveList.svelte';
import BackupNow from './BackupNow.svelte';
import BackupPage from './BackupPage.svelte';

/*
 * The screens of the server backup, mounted for real: the hidden form of
 * the download (only `passphrase` goes, the fields are emptied), the
 * confirmation before it, the calm answer of a backup already running, the
 * archives, and the keyboard of the restore window.
 */
let instance: object | null = null;

async function settle() {
	for (let i = 0; i < 6; i++) {
		await Promise.resolve();
		flushSync();
		await new Promise((resolve) => setTimeout(resolve, 5));
	}
}

function type(id: string, value: string) {
	const input = document.getElementById(id) as HTMLInputElement;
	input.value = value;
	input.dispatchEvent(new Event('input', { bubbles: true }));
	flushSync();
}

const estimate = { database_bytes: 1024, objects: 2, object_bytes: 2048 };

afterEach(() => {
	if (instance) void unmount(instance);
	instance = null;
	document.body.innerHTML = '';
	vi.restoreAllMocks();
});

describe('Back up now', () => {
	it('says what the archive contains and that a lost passphrase is lost', () => {
		instance = mount(BackupNow, { target: document.body, props: { estimate } });
		flushSync();
		expect(document.body.textContent).toContain(m.backup_contains_yes());
		expect(document.body.textContent).toContain(m.backup_contains_no());
		expect(document.querySelector('[data-backup-lost]')?.textContent).toContain(
			m.backup_lost_warning()
		);
		expect(document.querySelector('[data-backup-estimate]')).not.toBeNull();
	});

	it('sends only the passphrase by the hidden form, after the confirmation, then empties the fields', async () => {
		const confirm = vi.spyOn(api.serverBackup, 'confirmDownload').mockResolvedValue();
		let sent: [string, FormDataEntryValue][] = [];
		vi.spyOn(HTMLFormElement.prototype, 'submit').mockImplementation(function (
			this: HTMLFormElement
		) {
			sent = [...new FormData(this).entries()];
		});
		instance = mount(BackupNow, { target: document.body, props: { estimate } });
		flushSync();
		const button = document.querySelector<HTMLButtonElement>('[data-backup-download]')!;
		expect(button.disabled).toBe(true);
		type('backup-passphrase', 'a passphrase of twelve+');
		type('backup-passphrase-confirm', 'a passphrase of twelve+');
		expect(button.disabled).toBe(false);
		document.querySelector<HTMLFormElement>('[data-backup-form]')!.requestSubmit();
		await settle();
		expect(confirm).toHaveBeenCalledOnce();
		expect(sent).toEqual([['passphrase', 'a passphrase of twelve+']]);
		expect((document.getElementById('backup-passphrase') as HTMLInputElement).value).toBe('');
		expect(
			(document.getElementById('backup-passphrase-confirm') as HTMLInputElement).value
		).toBe('');
		expect(document.querySelector('[data-backup-sent="started"]')).not.toBeNull();
	});

	it('sends nothing while the confirmation is cancelled, and says so', async () => {
		vi.spyOn(api.serverBackup, 'confirmDownload').mockRejectedValue(
			new ApiError(0, 'cancelled', 'x')
		);
		const submit = vi.spyOn(HTMLFormElement.prototype, 'submit').mockImplementation(() => {});
		instance = mount(BackupNow, { target: document.body, props: { estimate } });
		flushSync();
		type('backup-passphrase', 'a passphrase of twelve+');
		type('backup-passphrase-confirm', 'a passphrase of twelve+');
		document.querySelector<HTMLFormElement>('[data-backup-form]')!.requestSubmit();
		await settle();
		expect(submit).not.toHaveBeenCalled();
		expect(document.querySelector('[data-backup-sent="cancelled"]')).not.toBeNull();
	});

	it('refuses a short passphrase and one that is not repeated', () => {
		instance = mount(BackupNow, { target: document.body, props: { estimate } });
		flushSync();
		type('backup-passphrase', 'short');
		expect(document.body.textContent).toContain(m.my_data_err_too_short());
		type('backup-passphrase', 'a passphrase of twelve+');
		type('backup-passphrase-confirm', 'another one entirely');
		expect(document.body.textContent).toContain(m.my_data_err_mismatch());
		expect(document.querySelector<HTMLButtonElement>('[data-backup-download]')!.disabled).toBe(
			true
		);
	});

	it('says calmly, not in red, that a backup is already running', () => {
		instance = mount(BackupNow, { target: document.body, props: { estimate, running: true } });
		flushSync();
		const note = document.querySelector('[data-backup-sent="calm"]')!;
		expect(note.textContent).toContain(m.backup_download_running_note());
		expect(document.querySelector('[role="alert"]')).toBeNull();
		expect(document.querySelector<HTMLButtonElement>('[data-backup-download]')!.disabled).toBe(
			true
		);
	});

	it('keeps the live region before the first click', () => {
		instance = mount(BackupNow, { target: document.body, props: { estimate } });
		flushSync();
		expect(document.querySelector('[role="status"][data-backup-status]')).not.toBeNull();
	});
});

describe('the files of the folder', () => {
	const archives = [
		{
			name: 'orrby-backup-20261205T030000Z.orrby',
			size: 2048,
			created_at: '2026-12-05T03:00:00Z'
		},
		{
			name: 'orrby-backup-20261204T030000Z.orrby',
			size: 1024,
			created_at: '2026-12-04T03:00:00Z'
		}
	];

	it('lists them in the order given, each with its Download button', () => {
		instance = mount(ArchiveList, { target: document.body, props: { archives } });
		flushSync();
		const names = [...document.querySelectorAll('[data-backup-archive-name]')].map((n) =>
			n.textContent?.trim()
		);
		expect(names).toEqual(archives.map((a) => a.name));
		expect(document.querySelectorAll('[data-backup-archive-download]')).toHaveLength(2);
	});

	it('asks the confirmation before downloading, and does not download when it is cancelled', async () => {
		const confirm = vi
			.spyOn(api.serverBackup, 'confirmArchive')
			.mockRejectedValue(new ApiError(0, 'cancelled', 'x'));
		const click = vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(() => {});
		instance = mount(ArchiveList, { target: document.body, props: { archives } });
		flushSync();
		document.querySelector<HTMLButtonElement>('[data-backup-archive-download]')!.click();
		await settle();
		expect(confirm).toHaveBeenCalledWith(archives[0].name);
		expect(click).not.toHaveBeenCalled();
		expect(document.querySelector('[data-backup-archives-failed]')).toBeNull();
	});

	it('says there is none when the folder is empty', () => {
		instance = mount(ArchiveList, { target: document.body, props: { archives: [] } });
		flushSync();
		expect(document.querySelector('[data-backup-archives-empty]')).not.toBeNull();
	});
});

describe('the window of the restore', () => {
	it('puts the focus on Cancel, closes on Escape and gives the focus back', async () => {
		const opener = document.createElement('button');
		document.body.append(opener);
		opener.focus();
		const onconfirm = vi.fn();
		instance = mount(RestoreConfirmDialog, {
			target: document.body,
			props: { open: true, onconfirm }
		});
		await settle();
		const dialog = document.querySelector('[data-restore-confirm]')!;
		expect(dialog).not.toBeNull();
		expect(dialog.contains(document.activeElement)).toBe(true);
		expect(document.activeElement?.textContent?.trim()).toBe(m.action_cancel());
		document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }));
		await settle();
		expect(document.querySelector('[data-restore-confirm]')).toBeNull();
		expect(onconfirm).not.toHaveBeenCalled();
		expect(document.activeElement).toBe(opener);
	});

	it('confirms only by its Restore button', async () => {
		const onconfirm = vi.fn();
		instance = mount(RestoreConfirmDialog, {
			target: document.body,
			props: { open: true, onconfirm }
		});
		await settle();
		document.querySelector<HTMLButtonElement>('[data-restore-confirm-button]')!.click();
		expect(onconfirm).toHaveBeenCalledOnce();
	});
});

describe('the automatic backup through save, Run now and leaving', () => {
	/** A server that keeps what PUT /admin/backup/schedule saves, as the real one does. */
	function fakeServer(enabled: boolean) {
		const state: BackupState = {
			estimate,
			running: null,
			schedule: {
				enabled,
				frequency: 'daily',
				weekday: 0,
				time: '03:00',
				time_zone: 'UTC',
				keep: enabled ? 2 : 7,
				passphrase_set: enabled,
				no_passphrase: false
			},
			folder: {
				path: '/data/server-backups',
				same_disk_as_data: false,
				free_bytes: 1 << 30,
				problem: ''
			},
			last: null,
			archives: []
		};
		const copy = (): BackupState => structuredClone(state);
		const saves: ScheduleRequest[] = [];
		vi.spyOn(api.serverBackup, 'state').mockImplementation(async () => copy());
		vi.spyOn(api.serverBackup, 'saveSchedule').mockImplementation(async (request) => {
			saves.push(request);
			const { passphrase, ...rest } = request;
			Object.assign(state.schedule, rest);
			if (passphrase) state.schedule.passphrase_set = true;
			return copy();
		});
		vi.spyOn(api.serverBackup, 'run').mockImplementation(async () => {
			state.last = {
				kind: 'folder',
				at: '2026-12-04T22:11:38Z',
				ok: true,
				name: 'orrby-backup-20261204T221138Z.orrby',
				size: 10,
				duration_ms: 700,
				missing: 0,
				error: null
			};
			return copy();
		});
		return { state, saves };
	}

	const toggle = () =>
		document.querySelector<HTMLButtonElement>('[data-backup-auto] [role="switch"]')!;

	it('keeps it on after a save, Run now, and leaving without saving another change', async () => {
		const server = fakeServer(false);
		instance = mount(BackupPage, { target: document.body });
		await settle();
		toggle().click();
		flushSync();
		type('backup-auto-passphrase', 'a quiet river at dawn');
		type('backup-auto-keep', '2');
		await pending.save();
		await settle();
		expect(toggle().getAttribute('aria-checked')).toBe('true');
		document.querySelector<HTMLButtonElement>('[data-backup-run]')!.click();
		await settle();
		expect(api.serverBackup.run).toHaveBeenCalledTimes(1);
		// A change, then "Leave without saving".
		type('backup-auto-keep', '3');
		expect(pending.count).toBe(1);
		pending.discard();
		flushSync();
		expect(toggle().getAttribute('aria-checked')).toBe('true');
		// A reload shows it on.
		void unmount(instance);
		instance = mount(BackupPage, { target: document.body });
		await settle();
		expect(toggle().getAttribute('aria-checked')).toBe('true');
		expect(server.saves.map((s) => s.enabled)).toEqual([true]);
		expect(server.state.schedule.enabled).toBe(true);
	});

	it('turns it off when the switch is clicked on a page where it is already on', async () => {
		// What a script that "clicks to turn it on" does when it runs a second time.
		const server = fakeServer(true);
		instance = mount(BackupPage, { target: document.body });
		await settle();
		expect(toggle().getAttribute('aria-checked')).toBe('true');
		toggle().click();
		flushSync();
		expect(pending.count).toBe(1);
		await pending.save();
		expect(server.saves).toEqual([
			{ enabled: false, frequency: 'daily', weekday: 0, time: '03:00', keep: 2 }
		]);
	});
});
