import { flushSync, mount, unmount } from 'svelte';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { api } from '#lib/api/index.ts';
import type { DirectoryHeldSync, DirectorySyncReport } from '#lib/api/types.ts';
import { settle, status } from '#lib/directory/entra-testkit.ts';
import * as m from '#lib/paraglide/messages.js';
import { overwriteGetLocale } from '#lib/paraglide/runtime.js';
import Panel from './DirectorySyncPanel.svelte';

vi.mock('$app/paths', () => ({ resolve: (path: string) => path }));
vi.mock('svelte-sonner', () => ({
	toast: Object.assign(vi.fn(), { error: vi.fn(), success: vi.fn() })
}));

/*
 * The first sync of an Entra ID tenant is held and shown as a preview, "What
 * will happen": `first` comes LAST in `heldFor` (the list is ordered), so the
 * panel looks for it and never reads the head of the list.
 */
let instance: object | null = null;

const held = (heldFor: DirectorySyncReport['heldFor']): DirectoryHeldSync => ({
	heldAt: '2026-12-15T09:00:00Z',
	kind: 'entra',
	report: {
		held: true,
		heldFor,
		wouldDisable: 5,
		rejected: 0,
		adminsGranted: 2,
		adminsRevoked: 0,
		membersRemoved: 0,
		created: 16,
		updated: 0,
		disabled: 0,
		reenabled: 0,
		missing: 0,
		conflicts: 3,
		groupsCreated: 2,
		groupsUpdated: 0
	}
});

async function open(heldSync: DirectoryHeldSync | null) {
	vi.spyOn(api.directory, 'entraStatus').mockResolvedValue(status({ guestsSkipped: 3 }));
	vi.spyOn(api.directory, 'heldSync').mockResolvedValue(heldSync);
	instance = mount(Panel, { target: document.body, props: { addon: 'entra' } });
	await settle();
}
const preview = () => document.querySelector('[data-preview]');

beforeEach(() => overwriteGetLocale(() => 'fr'));
afterEach(() => {
	if (instance) void unmount(instance);
	instance = null;
	document.body.innerHTML = '';
	vi.restoreAllMocks();
});

describe('the preview of the first sync', () => {
	it.each([
		[['first']],
		[['empty', 'first']],
		[['disable', 'invalid', 'admins', 'first']]
	] as const)('first last: heldFor %j shows the preview', async (heldFor) => {
		await open(held([...heldFor]));
		expect(preview()).not.toBeNull();
		expect(preview()!.textContent).toContain(m.addon_entra_first_title());
		expect(preview()!.textContent).toContain(m.addon_entra_first_created({ count: 16 }));
		expect(preview()!.textContent).toContain(m.addon_entra_first_conflicts({ count: 3 }));
		expect(preview()!.textContent).toContain(m.addon_entra_first_admins({ count: 2 }));
		expect(preview()!.textContent).toContain(m.addon_entra_first_groups({ count: 2 }));
		expect(preview()!.textContent).toContain(m.addon_entra_first_guests({ count: 3 }));
	});

	it('shows the usual held sync when it is not a first one', async () => {
		await open(held(['disable']));
		expect(preview()).toBeNull();
		expect(document.querySelector('[data-held]')).not.toBeNull();
	});

	it('preview: nothing is applied until "Apply" is confirmed, by the date of the preview', async () => {
		const apply = vi
			.spyOn(api.directory, 'applyHeld')
			.mockResolvedValue(held(['first']).report);
		await open(held(['first']));
		expect(apply).not.toHaveBeenCalled();
		document.querySelector<HTMLButtonElement>('[data-preview-apply]')!.click();
		await settle();
		expect(apply).not.toHaveBeenCalled();
		document
			.querySelector<HTMLFormElement>('[data-slot="dialog-content"] form')!
			.requestSubmit();
		await settle();
		expect(apply).toHaveBeenCalledWith('2026-12-15T09:00:00Z');
	});

	it('does not show the sync held for the AD/LDAP directory', async () => {
		await open({ ...held(['first']), kind: 'ldap' });
		expect(preview()).toBeNull();
		expect(document.querySelector('[data-held]')).toBeNull();
	});

	it('reads a held sync without kind as the AD/LDAP one', async () => {
		const old = held(['disable']);
		delete old.kind;
		await open(old);
		expect(document.querySelector('[data-held]')).toBeNull();
		flushSync();
	});
});
