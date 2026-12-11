import { flushSync, mount, unmount } from 'svelte';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { api } from '#lib/api/index.ts';
import RestoreConfirmDialog from '#lib/components/setup/RestoreConfirmDialog.svelte';
import { pending } from '#lib/forms/pending.svelte.ts';
import * as m from '#lib/paraglide/messages.js';
import type { BackupArchive, BackupState, ScheduleRequest } from '#lib/serverbackup/types.ts';
import ArchiveList from './ArchiveList.svelte';
import BackupNow from './BackupNow.svelte';
import BackupPage from './BackupPage.svelte';

/*
 * The backup without a passphrase (1.8, #94), mounted for real: the box of
 * "Back up now" and what the hidden form sends, the box of the schedule as a
 * draft (the "Save" bar and the leave window count it), the labels of the
 * files, and the keyboard list of the window of the restore (focus enters on
 * the first control, Tab stays inside, focus goes back to the button).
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

const box = () => document.querySelector<HTMLInputElement>('[data-backup-open]')!;
const download = () => document.querySelector<HTMLButtonElement>('[data-backup-download]')!;
const estimate = { database_bytes: 1024, objects: 2, object_bytes: 2048 };

afterEach(() => {
	if (instance) void unmount(instance);
	instance = null;
	document.body.innerHTML = '';
	vi.restoreAllMocks();
});

describe('Back up now, without a passphrase', () => {
	it('ticked: the lost-passphrase box and the "advised" help of the greyed field are gone', () => {
		instance = mount(BackupNow, { target: document.body, props: { estimate } });
		flushSync();
		expect(document.querySelector('[data-backup-lost]')?.textContent).toContain(
			m.backup_lost_warning()
		);
		expect(document.getElementById('backup-passphrase-hint')?.textContent).toContain(
			m.backup_passphrase_advised()
		);
		box().click();
		flushSync();
		expect(document.querySelector('[data-backup-lost]')).toBeNull();
		expect(document.getElementById('backup-passphrase-hint')).toBeNull();
		expect(document.body.textContent).not.toContain(m.backup_lost_warning());
		box().click();
		flushSync();
		expect(document.querySelector('[data-backup-lost]')).not.toBeNull();
	});

	it('ticked: the warning is a status region that describes the box', () => {
		instance = mount(BackupNow, { target: document.body, props: { estimate } });
		flushSync();
		const region = document.getElementById(box().getAttribute('aria-describedby') ?? 'none');
		expect(region?.getAttribute('role')).toBe('status');
		expect(region?.textContent?.trim()).toBe('');
		box().click();
		flushSync();
		expect(region?.textContent).toContain(m.backup_no_passphrase_warning());
		expect(region?.contains(document.querySelector('[data-backup-open-warning]'))).toBe(true);
	});

	it('is off by default, and the button waits for a passphrase', () => {
		instance = mount(BackupNow, { target: document.body, props: { estimate } });
		flushSync();
		expect(box().checked).toBe(false);
		expect(document.querySelector('[data-backup-open-warning]')).toBeNull();
		expect(download().disabled).toBe(true);
		expect(download().textContent).toContain(m.backup_download_button());
	});

	it('ticked: greys and empties the fields, warns, and the button is ready by itself', () => {
		instance = mount(BackupNow, { target: document.body, props: { estimate } });
		flushSync();
		type('backup-passphrase', 'a quiet river at dawn');
		type('backup-passphrase-confirm', 'a quiet river at dawn');
		box().click();
		flushSync();
		const first = document.getElementById('backup-passphrase') as HTMLInputElement;
		const second = document.getElementById('backup-passphrase-confirm') as HTMLInputElement;
		expect(first.disabled).toBe(true);
		expect(second.disabled).toBe(true);
		expect(first.value).toBe('');
		expect(second.value).toBe('');
		expect(document.querySelector('[data-backup-open-warning]')?.textContent).toContain(
			m.backup_no_passphrase_warning()
		);
		expect(download().disabled).toBe(false);
		expect(download().textContent).toContain(m.backup_no_passphrase_button());
	});

	it('sends no_passphrase=1 and no passphrase by the hidden form, after the confirmation', async () => {
		const confirm = vi.spyOn(api.serverBackup, 'confirmDownload').mockResolvedValue();
		let sent: [string, FormDataEntryValue][] = [];
		vi.spyOn(HTMLFormElement.prototype, 'submit').mockImplementation(function (
			this: HTMLFormElement
		) {
			sent = [...new FormData(this).entries()];
		});
		instance = mount(BackupNow, { target: document.body, props: { estimate } });
		flushSync();
		type('backup-passphrase', 'a quiet river at dawn');
		type('backup-passphrase-confirm', 'a quiet river at dawn');
		box().click();
		flushSync();
		download().click();
		await settle();
		expect(confirm).toHaveBeenCalledOnce();
		expect(sent).toEqual([['no_passphrase', '1']]);
	});

	it('is not kept from one visit to the next, and unticked it asks for a passphrase again', () => {
		instance = mount(BackupNow, { target: document.body, props: { estimate } });
		flushSync();
		box().click();
		flushSync();
		box().click();
		flushSync();
		expect(download().disabled).toBe(true);
		void unmount(instance);
		instance = mount(BackupNow, { target: document.body, props: { estimate } });
		flushSync();
		expect(box().checked).toBe(false);
	});
});

describe('the texts follow the box', () => {
	it("Back up now: says 'encrypted' unticked and 'not encrypted' ticked", () => {
		instance = mount(BackupNow, { target: document.body, props: { estimate } });
		flushSync();
		const text = () => document.querySelector('[data-backup-now-text]')!.textContent!.trim();
		expect(text()).toBe(m.backup_now_text());
		box().click();
		flushSync();
		expect(text()).toBe(m.backup_now_text_clear());
		expect(text()).not.toBe(m.backup_now_text());
		box().click();
		flushSync();
		expect(text()).toBe(m.backup_now_text());
	});

	it('the texts of the no-passphrase case are right in French and in English', () => {
		for (const locale of ['fr', 'en'] as const) {
			const o = { locale };
			expect(m.backup_now_text_clear({}, o)).toMatch(/not encrypted|n’est pas chiffré/);
			expect(m.backup_auto_text_clear({}, o)).toMatch(/not encrypted|non chiffrée/);
			expect(m.backup_now_text({}, o)).toMatch(/encrypted|chiffré/);
		}
		expect(m.backup_now_text_clear({}, { locale: 'fr' })).toContain('Gardez');
	});
});

describe('the schedule without a passphrase', () => {
	function fakeServer(passphraseSet: boolean) {
		const state: BackupState = {
			estimate,
			running: null,
			schedule: {
				enabled: true,
				frequency: 'daily',
				weekday: 0,
				time: '03:00',
				time_zone: 'UTC',
				keep: 2,
				passphrase_set: passphraseSet,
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
		const saves: ScheduleRequest[] = [];
		vi.spyOn(api.serverBackup, 'state').mockImplementation(async () => structuredClone(state));
		vi.spyOn(api.serverBackup, 'saveSchedule').mockImplementation(async (request) => {
			saves.push(request);
			state.schedule.no_passphrase = request.no_passphrase === true;
			if (request.no_passphrase) state.schedule.passphrase_set = false;
			return structuredClone(state);
		});
		return { state, saves };
	}
	const open = () => document.querySelector<HTMLInputElement>('[data-backup-auto-open]')!;

	it('is a draft: the Save bar counts it, leaving without saving drops it', async () => {
		const server = fakeServer(true);
		instance = mount(BackupPage, { target: document.body });
		await settle();
		expect(pending.count).toBe(0);
		open().click();
		flushSync();
		expect(pending.count).toBe(1);
		expect(server.saves).toEqual([]);
		pending.discard();
		flushSync();
		expect(open().checked).toBe(false);
		expect(pending.count).toBe(0);
	});

	it('ticked: the warning is a status region that describes the box, and the field help is gone', async () => {
		fakeServer(true);
		instance = mount(BackupPage, { target: document.body });
		await settle();
		const region = document.getElementById(open().getAttribute('aria-describedby') ?? 'none');
		expect(region?.getAttribute('role')).toBe('status');
		expect(region?.textContent?.trim()).toBe('');
		expect(document.getElementById('backup-auto-passphrase-hint')).not.toBeNull();
		open().click();
		flushSync();
		expect(region?.textContent).toContain(m.backup_no_passphrase_warning());
		expect(region?.contains(document.querySelector('[data-backup-auto-open-warning]'))).toBe(
			true
		);
		expect(document.getElementById('backup-auto-passphrase-hint')).toBeNull();
	});

	it('warns that the saved passphrase is erased, only when there is one', async () => {
		fakeServer(true);
		instance = mount(BackupPage, { target: document.body });
		await settle();
		open().click();
		flushSync();
		expect(document.querySelector('[data-backup-auto-open-warning]')?.textContent).toContain(
			m.backup_no_passphrase_warning()
		);
		expect(document.querySelector('[data-backup-auto-open-erase]')?.textContent).toContain(
			m.backup_no_passphrase_schedule_erase()
		);
		void unmount(instance);
		document.body.innerHTML = '';
		vi.restoreAllMocks();
		fakeServer(false);
		instance = mount(BackupPage, { target: document.body });
		await settle();
		open().click();
		flushSync();
		expect(document.querySelector('[data-backup-auto-open-warning]')).not.toBeNull();
		expect(document.querySelector('[data-backup-auto-open-erase]')).toBeNull();
	});

	it('saves no_passphrase without the passphrase typed before, then says so in its state', async () => {
		const server = fakeServer(true);
		instance = mount(BackupPage, { target: document.body });
		await settle();
		type('backup-auto-passphrase', 'a quiet river at dawn');
		open().click();
		flushSync();
		expect(
			(document.getElementById('backup-auto-passphrase') as HTMLInputElement).disabled
		).toBe(true);
		await pending.save();
		await settle();
		expect(server.saves).toEqual([
			{
				enabled: true,
				frequency: 'daily',
				weekday: 0,
				time: '03:00',
				keep: 2,
				no_passphrase: true
			}
		]);
		expect(document.querySelector('[data-backup-passphrase-state]')?.textContent).toContain(
			m.backup_no_passphrase_state()
		);
		// "Run now" is possible without a saved passphrase.
		expect(document.querySelector<HTMLButtonElement>('[data-backup-run]')!.disabled).toBe(
			false
		);
	});

	it('says in its text and its state line what will be true after Save, not what was saved', async () => {
		fakeServer(true);
		instance = mount(BackupPage, { target: document.body });
		await settle();
		const state = () =>
			document.querySelector('[data-backup-passphrase-state]')!.textContent!.trim();
		const text = () => document.querySelector('[data-backup-auto-text]')!.textContent!.trim();
		expect(state()).toBe(m.backup_auto_passphrase_state_set());
		expect(text()).toBe(m.backup_auto_text());
		open().click();
		flushSync();
		expect(state()).toBe(m.backup_no_passphrase_state());
		expect(state()).not.toBe(m.backup_auto_passphrase_state_set());
		expect(text()).toBe(m.backup_auto_text_clear());
		open().click();
		flushSync();
		// Unticked again: back to the saved passphrase, the encrypted text.
		expect(state()).toBe(m.backup_auto_passphrase_state_set());
		expect(text()).toBe(m.backup_auto_text());
	});

	it('a folder saved without a passphrase, unticked with nothing typed: not set yet', async () => {
		const server = fakeServer(false);
		server.state.schedule.no_passphrase = true;
		instance = mount(BackupPage, { target: document.body });
		await settle();
		const state = () =>
			document.querySelector('[data-backup-passphrase-state]')!.textContent!.trim();
		expect(state()).toBe(m.backup_no_passphrase_state());
		open().click();
		flushSync();
		expect(state()).toBe(m.backup_auto_passphrase_state_unset());
		type('backup-auto-passphrase', 'a quiet river at dawn');
		expect(state()).toBe(m.backup_auto_passphrase_state_set());
	});

	it('asks for a new passphrase when it goes back to one', async () => {
		const server = fakeServer(false);
		server.state.schedule.no_passphrase = true;
		instance = mount(BackupPage, { target: document.body });
		await settle();
		expect(open().checked).toBe(true);
		open().click();
		flushSync();
		await expect(pending.save()).rejects.toThrow();
		expect(server.saves).toEqual([]);
		expect(document.getElementById('backup-auto-passphrase-error')?.textContent).toContain(
			m.backup_err_passphrase_required()
		);
	});
});

describe('the files of the folder, by protection', () => {
	const files: BackupArchive[] = [
		{ name: 'a.orrby', size: 10, created_at: '2026-12-10T03:00:00Z', protection: 'passphrase' },
		{ name: 'b.orrby', size: 10, created_at: '2026-12-09T03:00:00Z', protection: 'none' },
		{ name: 'c.orrby', size: 10, created_at: '2026-12-08T03:00:00Z', protection: 'unknown' }
	];

	it('marks the file without a passphrase and the unreadable one, and says what it means', () => {
		instance = mount(ArchiveList, { target: document.body, props: { archives: files } });
		flushSync();
		const labels = [...document.querySelectorAll('[data-backup-archive-protection]')].map(
			(node) => [
				node.getAttribute('data-backup-archive-protection'),
				node.textContent?.trim()
			]
		);
		expect(labels).toEqual([
			['none', m.backup_no_passphrase_label()],
			['unknown', m.backup_no_passphrase_unreadable()]
		]);
		expect(document.querySelector('[data-backup-archives-open-note]')?.textContent).toContain(
			m.backup_no_passphrase_archives_note()
		);
	});

	it('shows no label and no note when every file has a passphrase', () => {
		instance = mount(ArchiveList, {
			target: document.body,
			props: { archives: [files[0]] }
		});
		flushSync();
		expect(document.querySelector('[data-backup-archive-protection]')).toBeNull();
		expect(document.querySelector('[data-backup-archives-open-note]')).toBeNull();
	});
});

describe('the window of the restore, by keyboard', () => {
	it('keeps Tab inside, from the last control to the first and back', async () => {
		instance = mount(RestoreConfirmDialog, {
			target: document.body,
			props: { open: true, onconfirm: () => {} }
		});
		await settle();
		const dialog = document.querySelector('[data-restore-confirm]')!;
		const last = document.querySelector<HTMLButtonElement>('[data-restore-confirm-button]')!;
		const controls = dialog.querySelectorAll<HTMLElement>('button:not([disabled])');
		const first = controls[0];
		expect(document.activeElement).toBe(first);
		last.focus();
		last.dispatchEvent(new KeyboardEvent('keydown', { key: 'Tab', bubbles: true }));
		await settle();
		expect(dialog.contains(document.activeElement)).toBe(true);
		first.focus();
		first.dispatchEvent(
			new KeyboardEvent('keydown', { key: 'Tab', shiftKey: true, bubbles: true })
		);
		await settle();
		expect(dialog.contains(document.activeElement)).toBe(true);
	});

	it('goes back to the button that opened it when Cancel closes it', async () => {
		const opener = document.createElement('button');
		document.body.append(opener);
		opener.focus();
		instance = mount(RestoreConfirmDialog, {
			target: document.body,
			props: { open: true, onconfirm: () => {} }
		});
		await settle();
		document
			.querySelector<HTMLButtonElement>('[data-restore-confirm] button:not([disabled])')!
			.click();
		await settle();
		expect(document.querySelector('[data-restore-confirm]')).toBeNull();
		expect(document.activeElement).toBe(opener);
	});
});
