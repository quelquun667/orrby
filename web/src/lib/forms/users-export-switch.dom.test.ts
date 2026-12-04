import { flushSync, mount, unmount } from 'svelte';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { api } from '#lib/api/index.ts';
import { session } from '#lib/auth/session.svelte.ts';
import * as m from '#lib/paraglide/messages.js';
import LeaveGuard from './LeaveGuard.svelte';
import UsersPage from './UsersPageHost.test-host.svelte';
import { pending } from './pending.svelte.ts';

/*
 * Administration > Users: the switch "Everyone can export their data" goes
 * through "Save" like the other settings: nothing is sent when it is
 * flipped, one call carries `personalExport` on Save, and leaving with the
 * change pending opens the three-button window.
 */
let instances: object[] = [];

beforeEach(() => {
	vi.spyOn(api, 'listUsers').mockResolvedValue({ users: [] } as never);
	vi.spyOn(api.directory, 'listConflicts').mockResolvedValue({ conflicts: [] } as never);
	vi.spyOn(api, 'adminSettings').mockResolvedValue({
		homeDiskForQuotaUsers: false,
		linkCreation: 'everyone',
		personalExport: true
	});
});

afterEach(() => {
	for (const instance of instances) void unmount(instance);
	instances = [];
	pending.discard();
	pending.settleWaiting(false);
	document.body.innerHTML = '';
	vi.restoreAllMocks();
});

async function openPage() {
	instances.push(mount(UsersPage, { target: document.body }));
	flushSync();
	return await vi.waitFor(() => {
		const box = [...document.querySelectorAll<HTMLInputElement>('input[type="checkbox"]')].find(
			(input) => input.closest('label')?.textContent?.includes(m.admin_users_export_label())
		);
		expect(box).toBeDefined();
		return box!;
	});
}

describe('the export switch', () => {
	it('is on as the server says, sends nothing until Save, then sends personalExport', async () => {
		const update = vi.spyOn(api, 'updateAdminSettings').mockResolvedValue({
			homeDiskForQuotaUsers: false,
			linkCreation: 'everyone',
			personalExport: false
		});
		const box = await openPage();
		expect(box.checked).toBe(true);
		expect(pending.count).toBe(0);

		box.click();
		flushSync();
		expect(box.checked).toBe(false);
		expect(pending.count).toBe(1);
		expect(update).not.toHaveBeenCalled();

		await pending.save();
		expect(update).toHaveBeenCalledTimes(1);
		expect(update).toHaveBeenCalledWith({ personalExport: false });
		expect(pending.count).toBe(0);
	});

	it('refreshes the session after Save, so canExport follows the new value', async () => {
		vi.spyOn(api, 'updateAdminSettings').mockResolvedValue({
			homeDiskForQuotaUsers: false,
			linkCreation: 'everyone',
			personalExport: false
		});
		vi.spyOn(api, 'me').mockResolvedValue({ canExport: false } as never);
		session.canExport = true;
		const box = await openPage();
		box.click();
		flushSync();
		await pending.save();
		expect(session.canExport).toBe(false);
		session.canExport = false;
	});

	it('describes the checkbox itself with the help text', async () => {
		const box = await openPage();
		expect(box.getAttribute('aria-describedby')).toBe('export-default-hint');
		expect(document.getElementById('export-default-hint')?.textContent?.trim()).toBe(
			m.admin_users_export_hint()
		);
	});

	it('drops the change when it is flipped back', async () => {
		const box = await openPage();
		box.click();
		flushSync();
		expect(pending.count).toBe(1);
		box.click();
		flushSync();
		expect(pending.count).toBe(0);
	});

	it('opens the three-button window when leaving with the change pending', async () => {
		const box = await openPage();
		instances.push(mount(LeaveGuard, { target: document.body }));
		box.click();
		flushSync();
		pending.askBeforeLeaving(() => {});
		flushSync();
		await vi.waitFor(() => {
			const labels = [...document.querySelectorAll('[role="dialog"] button')].map((b) =>
				b.textContent?.trim()
			);
			expect(labels).toEqual([m.leave_stay(), m.leave_discard(), m.leave_save()]);
		});
	});
});
