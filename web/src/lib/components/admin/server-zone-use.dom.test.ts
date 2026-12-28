import { flushSync, mount, unmount } from 'svelte';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { api } from '#lib/api/index.ts';
import type { AdminSettings } from '#lib/api/types.ts';
import type { BackupState } from '#lib/serverbackup/types.ts';
import { pending } from '#lib/forms/pending.svelte.ts';
import ServerZoneSection from './ServerZoneSection.svelte';

const pageState = vi.hoisted(() => ({ url: new URL('http://localhost/admin/about') }));
vi.mock('$app/state', () => ({ page: pageState }));

/*
 * Administration > About, "Server time" opened from the notice of the Backup
 * page (`?use=`, 1.15, #168): the choice is made, nothing is saved, and the
 * save bar is on. A zone the list refuses is ignored.
 */
const ZONES = ['America/New_York', 'Europe/Paris', 'UTC'];

function settings(over: Partial<AdminSettings> = {}): AdminSettings {
	return {
		homeDiskForQuotaUsers: false,
		linkCreation: 'everyone',
		updateCheck: true,
		personalExport: true,
		timeZone: 'UTC',
		timeZoneMachine: { name: null, label: 'UTC', source: 'localtime', candidates: [] },
		timeZones: ZONES,
		...over
	};
}

let instance: object | null = null;

async function open(search: string, read: AdminSettings = settings(), saved: AdminSettings = read) {
	pageState.url = new URL(`http://localhost/admin/about${search}`);
	vi.spyOn(api, 'adminSettings').mockResolvedValue(read);
	const update = vi.spyOn(api, 'updateAdminSettings').mockResolvedValue(saved);
	instance = mount(ServerZoneSection, { target: document.body, props: { onexpired: vi.fn() } });
	await vi.waitFor(() => expect(field()).not.toBeNull());
	return update;
}

function choose(text: string) {
	const input = field()!;
	input.focus();
	input.value = text;
	input.dispatchEvent(new Event('input', { bubbles: true }));
	flushSync();
	for (const key of ['ArrowDown', 'Enter'])
		input.dispatchEvent(new KeyboardEvent('keydown', { key, bubbles: true, cancelable: true }));
	flushSync();
}

const field = () => document.querySelector<HTMLInputElement>('#server-time-field');

afterEach(() => {
	if (instance) void unmount(instance);
	instance = null;
	document.body.innerHTML = '';
	pending.discard();
	vi.restoreAllMocks();
});

describe('the section opened with ?use=', () => {
	it('has the zone chosen, saves nothing, and "Save" is on', async () => {
		const update = await open('?use=Europe/Paris');
		expect(field()!.value).toBe('Europe/Paris');
		expect(update).not.toHaveBeenCalled();
		expect(pending.count).toBe(1);
	});

	it('ignores a zone the list refuses', async () => {
		const update = await open('?use=Mars/Olympus');
		expect(field()!.value).toBe('UTC');
		expect(update).not.toHaveBeenCalled();
		expect(pending.count).toBe(0);
	});

	it('keeps the saved choice without ?use=', async () => {
		await open('');
		expect(field()!.value).toBe('UTC');
		expect(pending.count).toBe(0);
	});
});

describe('?use= is read once (review 1.15, #168)', () => {
	it('is not read again after "Save": the field shows the saved choice, the bar is closed', async () => {
		vi.spyOn(api.serverBackup, 'state').mockResolvedValue({
			schedule: { enabled: false }
		} as BackupState);
		const update = await open(
			'?use=Europe/Paris',
			settings(),
			settings({ timeZone: 'America/New_York' })
		);
		expect(field()!.value).toBe('Europe/Paris');
		choose('new york');
		expect(field()!.value).toBe('America/New_York');
		await pending.save();
		expect(update).toHaveBeenCalledWith({ timeZone: 'America/New_York' });
		expect(field()!.value).toBe('America/New_York');
		expect(pending.count).toBe(0);
	});

	it('is ignored once a zone has been chosen: nothing changes, the bar stays closed', async () => {
		const update = await open('?use=Europe/Paris', settings({ timeZoneChosen: true }));
		expect(field()!.value).toBe('UTC');
		expect(update).not.toHaveBeenCalled();
		expect(pending.count).toBe(0);
	});
});
