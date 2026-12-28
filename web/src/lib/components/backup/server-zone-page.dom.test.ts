import { flushSync, mount, unmount } from 'svelte';
import { afterAll, afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest';
import { api } from '#lib/api/index.ts';
import type { AdminSettings, ServerZoneMachine } from '#lib/api/types.ts';
import type { BackupState } from '#lib/serverbackup/types.ts';
import BackupPage from './BackupPage.svelte';

/*
 * The Backup page and the server's zone (1.15, #168): "Server time (...)" with
 * "Change", the next backup written in the zone of the server (never the
 * browser's: the machine of this test is in New York), in winter and in
 * summer, and the notice when the server is at another time.
 */
const where = vi.hoisted(() => ({ browser: 'America/New_York' }));
vi.mock('#lib/admin/serverzone.ts', async (original) => ({
	...(await original<typeof import('#lib/admin/serverzone.ts')>()),
	browserZone: () => where.browser
}));

const noMount: ServerZoneMachine = { name: 'UTC', label: 'UTC', source: 'none', candidates: [] };
const docker: ServerZoneMachine = {
	name: null,
	label: 'CET (UTC+01:00)',
	source: 'localtime',
	candidates: ['Europe/Monaco', 'Europe/Paris']
};
const settings = (over: Partial<AdminSettings>): AdminSettings => ({
	homeDiskForQuotaUsers: false,
	linkCreation: 'everyone',
	updateCheck: true,
	personalExport: true,
	timeZone: 'Europe/Paris',
	timeZoneMachine: noMount,
	timeZones: ['America/New_York', 'Europe/Monaco', 'Europe/Paris', 'UTC'],
	...over
});

function state(zone: string, nextAt: string | null | undefined, enabled = true): BackupState {
	return {
		estimate: { database_bytes: 1, objects: 1, object_bytes: 1 },
		running: null,
		schedule: {
			enabled,
			frequency: 'daily',
			weekday: 0,
			time: '02:00',
			time_zone: zone,
			...(nextAt === undefined ? {} : { next_at: nextAt }),
			keep: 7,
			passphrase_set: true,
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
	} as BackupState;
}

let instance: object | null = null;
const realTZ = process.env.TZ;
beforeAll(() => {
	process.env.TZ = 'America/New_York';
});
afterAll(() => {
	if (realTZ === undefined) delete process.env.TZ;
	else process.env.TZ = realTZ;
});
beforeEach(() => {
	where.browser = 'America/New_York';
});
afterEach(() => {
	if (instance) void unmount(instance);
	instance = null;
	document.body.innerHTML = '';
	vi.restoreAllMocks();
});

async function open(backup: BackupState, read: AdminSettings | Error) {
	vi.spyOn(api.serverBackup, 'state').mockResolvedValue(backup);
	const spy = vi.spyOn(api, 'adminSettings');
	if (read instanceof Error) spy.mockRejectedValue(read);
	else spy.mockResolvedValue(read);
	instance = mount(BackupPage, { target: document.body });
	await vi.waitFor(() => expect(document.querySelector('[data-backup-zone]')).not.toBeNull());
	await new Promise((resolve) => setTimeout(resolve, 20));
	flushSync();
}
const next = () => document.querySelector('[data-backup-next]')?.textContent ?? null;
const notice = () => document.querySelector('[data-server-zone-notice]');

describe('the next backup on the Backup page', () => {
	it('is written at 02:00 in Paris in winter (01:00 UTC), whatever the browser', async () => {
		await open(state('Europe/Paris', '2027-01-14T01:00:00Z'), settings({}));
		expect(next()).toContain('02:00');
		expect(next()).not.toContain('20:00');
	});

	it('is written at 02:00 in Paris in summer (00:00 UTC), not at 01:00', async () => {
		await open(state('Europe/Paris', '2027-07-14T00:00:00Z'), settings({}));
		expect(next()).toContain('02:00');
		expect(next()).not.toContain('01:00');
		expect(next()).not.toContain('20:00');
	});

	it('reads the zone of a machine that has no name from the candidates, for the summer too', async () => {
		where.browser = 'Europe/Paris';
		await open(
			state('CET (UTC+01:00)', '2027-07-14T00:00:00Z'),
			settings({ timeZone: 'machine', timeZoneMachine: docker })
		);
		expect(next()).toContain('02:00');
	});

	it('is written from the label when the settings cannot be read', async () => {
		await open(state('Europe/Paris', '2027-07-14T00:00:00Z'), new Error('offline'));
		expect(next()).toContain('02:00');
	});

	it('is not shown without a next backup (off, or a server before 1.15)', async () => {
		await open(state('Europe/Paris', null, false), settings({}));
		expect(next()).toBeNull();
		document.body.innerHTML = '';
		await open(state('UTC', undefined), new Error('offline'));
		expect(next()).toBeNull();
		expect(document.querySelector('[data-backup-zone-change]')).toBeNull();
	});

	it('says the zone of the server and links "Change" to the section', async () => {
		await open(state('Europe/Paris', '2027-01-14T01:00:00Z'), settings({}));
		expect(document.querySelector('[data-backup-zone]')!.textContent).toContain('Europe/Paris');
		const link = document.querySelector<HTMLAnchorElement>('[data-backup-zone-change]')!;
		expect(link.getAttribute('href')).toMatch(/admin\/about#server-time$/);
	});
});

describe('the notice on the Backup page', () => {
	it('shows when the server is at another time, with a link that makes the choice in the section', async () => {
		where.browser = 'Europe/Paris';
		await open(state('UTC', '2027-01-14T02:00:00Z'), settings({ timeZone: 'UTC' }));
		expect(notice()).not.toBeNull();
		expect(notice()!.textContent).toContain('UTC');
		const use = document.querySelector<HTMLAnchorElement>('[data-server-zone-use]')!;
		expect(use.getAttribute('href')).toMatch(/admin\/about\?use=Europe%2FParis#server-time$/);
	});

	it('does not show once an administrator has chosen a zone, kept one included', async () => {
		where.browser = 'Europe/Paris';
		await open(
			state('UTC', '2027-01-14T02:00:00Z'),
			settings({ timeZone: 'UTC', timeZoneChosen: true })
		);
		expect(notice()).toBeNull();
		document.body.innerHTML = '';
		await open(
			state('UTC', '2027-01-14T02:00:00Z'),
			settings({ timeZone: 'UTC', timeZoneChosen: false })
		);
		expect(notice()).not.toBeNull();
	});

	it('does not show when the server follows the same offset as the browser', async () => {
		where.browser = 'Europe/Paris';
		await open(
			state('Europe/Berlin', '2027-01-14T01:00:00Z'),
			settings({ timeZone: 'Europe/Berlin', timeZones: ['Europe/Berlin', 'Europe/Paris'] })
		);
		expect(notice()).toBeNull();
	});

	it('does not show when the browser zone is a candidate of the machine', async () => {
		where.browser = 'Europe/Paris';
		await open(
			state('CET (UTC+01:00)', '2027-01-14T01:00:00Z'),
			settings({ timeZone: 'machine', timeZoneMachine: docker })
		);
		expect(notice()).toBeNull();
	});
});
