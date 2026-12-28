import { flushSync, mount, unmount } from 'svelte';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { api } from '#lib/api/index.ts';
import type { AdminSettings, ServerZoneMachine } from '#lib/api/types.ts';
import { pending } from '#lib/forms/pending.svelte.ts';
import ServerZoneSection from './ServerZoneSection.svelte';

/*
 * The notice in Administration > About (1.15, #168): "The server is at UTC,
 * your browser at Paris time". Its button makes the choice and never saves.
 */
const where = vi.hoisted(() => ({ browser: 'Europe/Paris' }));
vi.mock('#lib/admin/serverzone.ts', async (original) => ({
	...(await original<typeof import('#lib/admin/serverzone.ts')>()),
	browserZone: () => where.browser
}));

const none: ServerZoneMachine = { name: 'UTC', label: 'UTC', source: 'none', candidates: [] };
const docker: ServerZoneMachine = {
	name: null,
	label: 'CET (UTC+01:00)',
	source: 'localtime',
	candidates: ['Europe/Monaco', 'Europe/Paris']
};
const ZONES = ['Europe/Berlin', 'Europe/Monaco', 'Europe/Paris', 'UTC'];

function settings(over: Partial<AdminSettings> = {}): AdminSettings {
	return {
		homeDiskForQuotaUsers: false,
		linkCreation: 'everyone',
		updateCheck: true,
		personalExport: true,
		timeZone: 'UTC',
		timeZoneMachine: none,
		timeZones: ZONES,
		...over
	};
}

let instance: object | null = null;

async function open(read: AdminSettings) {
	vi.spyOn(api, 'adminSettings').mockResolvedValue(read);
	instance = mount(ServerZoneSection, { target: document.body, props: { onexpired: vi.fn() } });
	await vi.waitFor(() => expect(field()).not.toBeNull());
}

const field = () => document.querySelector<HTMLInputElement>('#server-time-field');
const notice = () => document.querySelector('[data-server-zone-notice]');
const use = () => document.querySelector<HTMLButtonElement>('button[data-server-zone-use]');

beforeEach(() => {
	where.browser = 'Europe/Paris';
});

afterEach(() => {
	if (instance) void unmount(instance);
	instance = null;
	document.body.innerHTML = '';
	vi.restoreAllMocks();
});

describe('the notice of the server time', () => {
	it('shows when the server is at another time than the browser', async () => {
		await open(settings());
		expect(notice()).not.toBeNull();
		expect(notice()!.textContent).toContain('UTC');
		expect(notice()!.textContent).toMatch(/Paris/);
		expect(use()!.textContent).toContain('Use Paris time');
	});

	it('does not show when the server follows the same offset as the browser', async () => {
		await open(settings({ timeZone: 'Europe/Berlin' }));
		expect(notice()).toBeNull();
	});

	it('does not show when the browser zone is a candidate of the machine', async () => {
		await open(settings({ timeZone: 'machine', timeZoneMachine: docker }));
		expect(notice()).toBeNull();
	});

	it('does not show when the server follows the browser zone by name', async () => {
		await open(settings({ timeZone: 'Europe/Paris' }));
		expect(notice()).toBeNull();
	});

	it('shows when the browser is far from the server (New York against UTC)', async () => {
		where.browser = 'America/New_York';
		await open(settings({ timeZones: [...ZONES, 'America/New_York'] }));
		expect(notice()).not.toBeNull();
	});

	it('its button makes the choice and saves nothing: the administrator saves', async () => {
		const patch = vi.spyOn(api, 'updateAdminSettings');
		await open(settings());
		expect(pending.count).toBe(0);
		use()!.click();
		flushSync();
		expect(field()!.value).toBe('Europe/Paris');
		expect(pending.count).toBe(1);
		expect(patch).not.toHaveBeenCalled();
		expect(use()).toBeNull();
		expect(document.querySelector('[data-server-zone-chosen]')).not.toBeNull();
	});

	it('offers no button when the server does not accept the browser zone', async () => {
		where.browser = 'Asia/Kolkata';
		await open(settings());
		expect(notice()).not.toBeNull();
		expect(use()).toBeNull();
	});
});
