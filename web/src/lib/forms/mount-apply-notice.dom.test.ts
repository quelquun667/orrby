import { flushSync, mount, unmount } from 'svelte';
import { toast } from 'svelte-sonner';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { api, type AdminStorage } from '#lib/api/index.ts';
import * as m from '#lib/paraglide/messages.js';
import StoragePage from '../../routes/(app)/admin/storage/+page.svelte';
import { pending } from './pending.svelte.ts';

vi.mock('svelte-sonner', () => ({
	toast: Object.assign(vi.fn(), { error: vi.fn(), success: vi.fn() })
}));

/*
 * Administration > Storage, "Apply" in the dialog of a mounted space: like
 * "Add the user", it only puts the change on the pending list. The person is
 * told, and the save bar draws the eye.
 */
const storage: AdminStorage = {
	backend: 'local',
	mode: 'managed',
	state: 'ready',
	dataDir: '/var/lib/orrby',
	mounts: [
		{
			id: 3,
			name: 'Photos',
			path: '/mnt/photos',
			readOnly: false,
			showHidden: false,
			access: [],
			scan: {
				state: 'ready',
				files: 4,
				dirs: 1,
				bytes: 100,
				skipped: {},
				startedAt: '2026-11-16T00:00:00Z',
				finishedAt: '2026-11-16T00:00:01Z',
				watch: 'on'
			}
		}
	],
	availableMounts: [],
	move: null,
	old: null,
	vault: {
		locked: false,
		reason: '',
		keyPath: '/var/lib/orrby/secret.key',
		secrets: [],
		fingerprint: 'fp-0-0'
	}
};

let instance: object | null = null;

beforeEach(() => {
	vi.spyOn(api, 'adminStorage').mockResolvedValue(storage);
	vi.spyOn(api, 'adminCheckup').mockResolvedValue({
		findings: [],
		checkedAt: '2026-11-16T00:00:00Z'
	} as never);
	vi.spyOn(api, 'listUsers').mockResolvedValue({ users: [] } as never);
	vi.spyOn(api, 'adminSettings').mockResolvedValue({ homeDiskForQuotaUsers: false });
	vi.mocked(toast).mockClear();
});

afterEach(() => {
	if (instance) void unmount(instance);
	instance = null;
	pending.discard();
	document.body.innerHTML = '';
	vi.restoreAllMocks();
});

const buttonNamed = (name: string) =>
	[...document.querySelectorAll<HTMLButtonElement>('button')].find(
		(button) => button.textContent?.trim() === name
	);

describe('applying a change to a mounted space', () => {
	it('tells that Save is still to press, and makes the bar draw the eye', async () => {
		instance = mount(StoragePage, { target: document.body });
		flushSync();
		await vi.waitFor(() => expect(buttonNamed(m.admin_mounts_edit())).toBeDefined());
		buttonNamed(m.admin_mounts_edit())!.click();
		flushSync();
		await vi.waitFor(() => expect(buttonNamed(m.mount_dialog_submit_edit())).toBeDefined());
		const name = document.querySelector<HTMLInputElement>(
			'[data-slot="dialog-content"] input[type="text"]'
		);
		expect(name).not.toBeNull();
		name!.value = 'Holiday photos';
		name!.dispatchEvent(new Event('input', { bubbles: true }));
		flushSync();
		const nudges = pending.nudges;
		buttonNamed(m.mount_dialog_submit_edit())!.click();
		flushSync();

		expect(toast).toHaveBeenCalledWith(m.mount_edited_pending(), expect.anything());
		expect(pending.nudges).toBe(nudges + 1);
		expect(pending.count).toBe(1);
	});

	it('says nothing when the dialog is applied without any change', async () => {
		instance = mount(StoragePage, { target: document.body });
		flushSync();
		await vi.waitFor(() => expect(buttonNamed(m.admin_mounts_edit())).toBeDefined());
		buttonNamed(m.admin_mounts_edit())!.click();
		flushSync();
		await vi.waitFor(() => expect(buttonNamed(m.mount_dialog_submit_edit())).toBeDefined());
		const nudges = pending.nudges;
		buttonNamed(m.mount_dialog_submit_edit())!.click();
		flushSync();

		expect(toast).not.toHaveBeenCalled();
		expect(pending.nudges).toBe(nudges);
		expect(pending.count).toBe(0);
	});
});
