import { flushSync, mount, unmount } from 'svelte';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { api } from '#lib/api/index.ts';
import type { DirectoryHeldSync, LdapStatus, LdapSyncReport, LdapSyncRun } from '#lib/api/types.ts';
import { overwriteGetLocale } from '#lib/paraglide/runtime.js';
import * as m from '#lib/paraglide/messages.js';
import Panel from './DirectorySyncPanel.svelte';

vi.mock('$app/navigation', () => ({ goto: vi.fn() }));
vi.mock('$app/paths', () => ({ resolve: (path: string) => path }));

/*
 * "Latest syncs" lists the syncs the server keeps, not only the last one
 * (found on the real run: one line after eight syncs, 26/11/2026).
 */
let instance: object | null = null;

async function settle() {
	for (let i = 0; i < 8; i++) {
		await Promise.resolve();
		flushSync();
		await new Promise((resolve) => setTimeout(resolve, 5));
	}
}

const done: LdapSyncReport = {
	held: false,
	wouldDisable: 0,
	created: 1,
	updated: 2,
	disabled: 0,
	reenabled: 0,
	missing: 0,
	conflicts: 0,
	groupsCreated: 0,
	groupsUpdated: 0
};

function run(minute: number, extra: Partial<LdapSyncRun> = {}): LdapSyncRun {
	const at = new Date(Date.UTC(2026, 10, 26, 8, 59 - minute)).toISOString();
	return { at, error: '', report: done, ...extra };
}

async function open(history: LdapSyncRun[]) {
	const status: LdapStatus = {
		passwordSet: true,
		lastSync: history[0]?.at ?? null,
		lastError: '',
		failures: 0,
		report: done,
		history
	};
	vi.spyOn(api.directory, 'ldapStatus').mockResolvedValue(status);
	vi.spyOn(api.directory, 'heldSync').mockResolvedValue(null);
	instance = mount(Panel, { target: document.body, props: {} });
	await settle();
}

afterEach(() => {
	if (instance) void unmount(instance);
	instance = null;
	document.body.innerHTML = '';
	vi.restoreAllMocks();
	overwriteGetLocale(() => 'en');
});

const rows = () => [...document.querySelectorAll<HTMLElement>('[data-run]')];

describe('the history of the syncs', () => {
	it('lists each sync the server keeps, newest first', async () => {
		overwriteGetLocale(() => 'fr');
		await open([0, 1, 2, 3, 4, 5, 6, 7].map((i) => run(i)));
		expect(rows()).toHaveLength(8);
		expect(rows()[0].textContent).toContain('1 créés, 2 mis à jour');
	});

	it('says why a sync failed, on its own line', async () => {
		await open([run(0, { error: 'addon_ldap_unreachable', report: null }), run(1)]);
		expect(rows()).toHaveLength(2);
		expect(rows()[0].textContent).not.toContain('created');
		expect(rows()[0].querySelector('.text-destructive')).not.toBeNull();
	});

	it('says what a held sync would have disabled, not "0 disabled"', async () => {
		const held: LdapSyncReport = {
			...done,
			held: true,
			wouldDisable: 4,
			created: 0,
			updated: 0
		};
		await open([run(0, { report: held }), run(1)]);
		const text = rows()[0].textContent ?? '';
		expect(text).toContain('Held');
		expect(text).toContain('4 accounts would be disabled');
		expect(text).not.toContain('0 disabled');
	});

	it('says there is none yet', async () => {
		await open([]);
		expect(rows()).toHaveLength(0);
		expect(document.querySelector('[data-last-sync]')!.textContent).toContain('No sync yet');
	});
});

describe('the sync applied anyway', () => {
	it('joins the history once applied: the list is read again and shows it on top', async () => {
		const heldRun = run(1, { report: { ...done, held: true, wouldDisable: 37 } });
		const applied = run(0, { report: { ...done, created: 0, updated: 0, disabled: 37 } });
		const held: DirectoryHeldSync = {
			heldAt: heldRun.at,
			report: {
				held: true,
				heldFor: ['disable'],
				wouldDisable: 37,
				rejected: 0,
				adminsGranted: 0,
				adminsRevoked: 0,
				membersRemoved: 0,
				created: 0,
				updated: 0,
				disabled: 0,
				reenabled: 0,
				missing: 0,
				conflicts: 0,
				groupsCreated: 0,
				groupsUpdated: 0
			}
		};
		const base = { passwordSet: true, lastError: '' as const, failures: 0, report: done };
		vi.spyOn(api.directory, 'ldapStatus')
			.mockResolvedValueOnce({ ...base, lastSync: heldRun.at, history: [heldRun] })
			.mockResolvedValue({ ...base, lastSync: heldRun.at, history: [applied, heldRun] });
		vi.spyOn(api.directory, 'heldSync').mockResolvedValueOnce(held).mockResolvedValue(null);
		const apply = vi.spyOn(api.directory, 'applyHeld').mockResolvedValue(held.report);
		instance = mount(Panel, { target: document.body, props: {} });
		await settle();
		expect(rows()).toHaveLength(1);
		const button = [...document.querySelectorAll('button')].find(
			(b) => b.textContent?.trim() === m.addon_ldap_held_apply()
		)!;
		button.click();
		await settle();
		document.querySelector<HTMLButtonElement>('[role="dialog"] button[type="submit"]')!.click();
		await settle();
		expect(apply).toHaveBeenCalledWith(heldRun.at);
		expect(rows()).toHaveLength(2);
		expect(rows()[0].textContent).toContain('37 disabled');
		expect(document.querySelector('[data-held]')).toBeNull();
	});
});
