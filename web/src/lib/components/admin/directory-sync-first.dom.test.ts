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

async function open(heldSync: DirectoryHeldSync | null, fields: Parameters<typeof status>[0] = {}) {
	vi.spyOn(api.directory, 'entraStatus').mockResolvedValue(
		status({ guestsSkipped: 3, ...fields })
	);
	vi.spyOn(api.directory, 'heldSync').mockResolvedValue(heldSync);
	instance = mount(Panel, { target: document.body, props: { addon: 'entra' } });
	await settle();
}
const preview = () => document.querySelector('[data-preview]');
async function unmountAll() {
	if (instance) void unmount(instance);
	instance = null;
	document.body.innerHTML = '';
	vi.restoreAllMocks();
	await settle();
}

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

	it('held for another reason: speaks of groups, never of a filter or a folder', async () => {
		await open(held(['disable']));
		const text = document.querySelector('[data-held]')!.textContent!;
		expect(text).toContain(m.addon_entra_held_text({ date: '' }).split('Retenue')[0]);
		expect(text).toContain('Entra ID');
		expect(text).not.toContain('filtre');
		expect(text).not.toContain('dossier');
	});

	it('the history says a first sync waits for approval, not "0 disabled"', async () => {
		const report = held(['first']).report;
		await open(held(['first']), {
			history: [{ at: '2026-12-15T09:00:00Z', error: '', report }]
		});
		const line = document.querySelector('[data-run]')!.textContent!;
		expect(line).toContain(m.addon_entra_run_first());
		expect(line).toContain('Première synchronisation\u00a0: en attente de votre accord');
		expect(line).not.toContain('désactivés');
		await unmountAll();
		// A held sync of another kind still says what the brake held.
		await open(held(['disable']), {
			history: [{ at: '2026-12-15T09:00:00Z', error: '', report: held(['disable']).report }]
		});
		expect(document.querySelector('[data-run]')!.textContent).toContain('5 comptes');
	});

	it('writes one as one: the preview and the groups read', async () => {
		const one = held(['first']);
		one.report = {
			...one.report,
			created: 1,
			conflicts: 1,
			adminsGranted: 1,
			groupsCreated: 1
		};
		await open(one, {
			guestsSkipped: 1,
			groups: [{ id: 'g', name: 'Équipe', people: 1, missing: false }],
			adminGroup: { id: 'a', name: 'Administrateurs Orrby', people: 1, missing: false }
		});
		const text = preview()!.textContent!;
		expect(text).toContain('1 compte sera créé');
		expect(text).toContain('1 nom à relier');
		expect(text).toContain('1 deviendra administrateur');
		expect(text).toContain('1 groupe sera créé');
		expect(text).toContain('1 invité laissé de côté');
		const groups = document.querySelector('[data-groups-read]')!.textContent!;
		expect(groups).toContain('Équipe · 1 personne');
		expect(groups).not.toContain('1 personnes');
	});

	it('names the administrators group apart from the synced ones', async () => {
		await open(null, {
			adminGroup: { id: 'a', name: 'Administrateurs Orrby', people: 2, missing: false }
		});
		const admin = document
			.querySelector('[data-admin-group]')!
			.textContent!.replace(/[ \t\r\n]+/g, ' ');
		expect(admin).toContain('Administrateurs\u00a0: Administrateurs Orrby');
		expect(admin).toContain('2 personnes');
		expect(document.querySelectorAll('[data-groups-read] li')).toHaveLength(3);
	});
});

describe('the counts of a held sync', () => {
	it('a held report lists nobody "To link" yet: no link to the list', async () => {
		const report = held(['first']).report;
		await open(held(['first']), { report });
		// The preview says the same words: look for the link itself.
		const link = () => document.querySelector('a[href="/(app)/admin/directory"]');
		expect(link()).toBeNull();
		await unmountAll();
		await open(null, { report: { ...report, held: false, heldFor: [] } });
		expect(link()?.textContent).toContain(m.addon_ldap_conflicts_link({ count: 3 }));
	});
});
