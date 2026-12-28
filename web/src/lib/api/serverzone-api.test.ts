import { describe, expect, it } from 'vitest';
import { ApiError } from './client.ts';
import { createMockApi, MOCK_SETUP_CODE, type MockOptions } from './mock.ts';
import { nextBackupAt } from './mock-serverzone.ts';
import type { UpdateAdminSettingsRequest } from './types.ts';

/*
 * The server's time zone in the mock (1.15, #168): the three fields of the
 * settings, the check of PATCH, and GET /admin/backup with `next_at` and
 * `?zone=`, so that the screens can be written against it.
 */
const PASSWORD = 'Tr0ub4dor&3xyz';

async function demo(options: MockOptions = {}, now = '2027-01-13T12:00:00Z') {
	const store = new Map<string, string>();
	const api = createMockApi({
		latencyMs: 0,
		storage: { getItem: (k) => store.get(k) ?? null, setItem: (k, v) => void store.set(k, v) },
		now: () => Date.parse(now),
		...options
	});
	await api.setup(MOCK_SETUP_CODE, {
		admin: { username: 'alex', password: PASSWORD },
		audience: 'team',
		storage: { mode: 'managed', backend: 'local', mounts: [] }
	});
	return api;
}

const daily = (time: string) => ({
	enabled: true,
	frequency: 'daily' as const,
	weekday: 0,
	time,
	keep: 7
});

describe('the three fields of the settings', () => {
	it('is a server in UTC that kept its time, without the option', async () => {
		const settings = await (await demo()).adminSettings();
		expect(settings.timeZone).toBe('UTC');
		expect(settings.timeZoneMachine).toEqual({
			name: 'UTC',
			label: 'UTC',
			source: 'none',
			candidates: []
		});
		expect(settings.timeZones).toContain('Europe/Paris');
		expect(settings.timeZones).toContain('UTC');
	});

	it('is Docker with the mount: the machine has no name, two candidates, a label', async () => {
		const settings = await (await demo({ demoZone: 'docker' })).adminSettings();
		expect(settings.timeZone).toBe('machine');
		expect(settings.timeZoneMachine).toEqual({
			name: null,
			label: 'CET (UTC+01:00)',
			source: 'localtime',
			candidates: ['Europe/Monaco', 'Europe/Paris']
		});
	});

	it('is a binary whose machine has a name', async () => {
		const settings = await (await demo({ demoZone: 'binary' })).adminSettings();
		expect(settings.timeZone).toBe('machine');
		expect(settings.timeZoneMachine).toMatchObject({ name: 'Europe/Paris', source: 'link' });
	});
});

describe('PATCH /admin/settings and the time zone', () => {
	it('saves a name or `machine`, and answers with it', async () => {
		const api = await demo();
		expect((await api.updateAdminSettings({ timeZone: 'America/New_York' })).timeZone).toBe(
			'America/New_York'
		);
		expect((await api.adminSettings()).timeZone).toBe('America/New_York');
		expect((await api.updateAdminSettings({ timeZone: 'machine' })).timeZone).toBe('machine');
	});

	it.each(['', 'Local', 'Mars/Olympus', '/usr/share/zoneinfo/UTC', 'europe/paris'])(
		'refuses %j with 422 validation on timeZone, and keeps the old value',
		async (value) => {
			const api = await demo();
			const error = await api
				.updateAdminSettings({ timeZone: value })
				.catch((e: unknown) => e);
			expect(error).toBeInstanceOf(ApiError);
			expect((error as ApiError).status).toBe(422);
			expect((error as ApiError).code).toBe('validation');
			expect((error as ApiError).fields).toEqual({ timeZone: 'invalid' });
			expect((await api.adminSettings()).timeZone).toBe('UTC');
		}
	);

	it('refuses a number and the three read-only fields', async () => {
		const api = await demo();
		for (const [key, value] of [
			['timeZone', 3],
			['timeZoneChosen', true],
			['timeZoneMachine', { name: 'UTC' }],
			['timeZones', ['UTC']]
		] as const) {
			const error = await api
				.updateAdminSettings({ [key]: value } as unknown as UpdateAdminSettingsRequest)
				.catch((e: unknown) => e);
			expect((error as ApiError).status).toBe(422);
			expect((error as ApiError).fields).toEqual({ [key]: 'invalid' });
		}
	});
});

describe('timeZoneChosen in the demo', () => {
	it.each<MockOptions['demoZone']>([undefined, 'utc', 'docker', 'binary'])(
		'is false in every state (%s) until a PATCH of timeZone, kept value included',
		async (demoZone) => {
			const api = await demo({ demoZone });
			expect((await api.adminSettings()).timeZoneChosen).toBe(false);
			const current = (await api.adminSettings()).timeZone;
			await api.updateAdminSettings({ updateCheck: false });
			expect((await api.adminSettings()).timeZoneChosen).toBe(false);
			expect((await api.updateAdminSettings({ timeZone: current })).timeZoneChosen).toBe(
				true
			);
			expect((await api.adminSettings()).timeZoneChosen).toBe(true);
			expect((await api.adminSettings()).timeZone).toBe(current);
		}
	);

	it('stays false after a refused PATCH', async () => {
		const api = await demo();
		await api.updateAdminSettings({ timeZone: 'Mars/Olympus' }).catch(() => undefined);
		expect((await api.adminSettings()).timeZoneChosen).toBe(false);
	});
});

describe('GET /admin/backup with the time zone', () => {
	it('tells the zone of the server and the next backup, in UTC; null when it is off', async () => {
		const api = await demo({ demoBackup: 'set', demoZone: 'binary' });
		await api.updateAdminSettings({ timeZone: 'Europe/Paris' });
		const off = await api.serverBackup.saveSchedule({ ...daily('02:00'), enabled: false });
		expect(off.schedule.next_at).toBeNull();
		const on = await api.serverBackup.saveSchedule(daily('02:00'));
		expect(on.schedule.time_zone).toBe('Europe/Paris');
		// 02:00 in Paris in January is 01:00 UTC.
		expect(on.schedule.next_at).toBe('2027-01-14T01:00:00Z');
	});

	it('shows the hour of summer too: 02:00 in Paris is 00:00 UTC in July', async () => {
		const api = await demo({ demoBackup: 'set', demoZone: 'binary' }, '2027-07-13T12:00:00Z');
		await api.updateAdminSettings({ timeZone: 'Europe/Paris' });
		const on = await api.serverBackup.saveSchedule(daily('02:00'));
		expect(on.schedule.next_at).toBe('2027-07-14T00:00:00Z');
	});

	it('follows `?zone=` without saving it', async () => {
		const api = await demo({ demoBackup: 'set', demoZone: 'utc' });
		await api.serverBackup.saveSchedule(daily('02:00'));
		const there = await api.serverBackup.state({ zone: 'America/New_York' });
		expect(there.schedule.time_zone).toBe('America/New_York');
		expect(there.schedule.next_at).toBe('2027-01-14T07:00:00Z');
		const unchanged = await api.serverBackup.state();
		expect(unchanged.schedule.time_zone).toBe('UTC');
		expect(unchanged.schedule.next_at).toBe('2027-01-14T02:00:00Z');
		expect((await api.adminSettings()).timeZone).toBe('UTC');
	});

	it('reads `?zone=machine` as the machine of the server', async () => {
		const api = await demo({ demoBackup: 'set', demoZone: 'docker' });
		await api.updateAdminSettings({ timeZone: 'America/New_York' });
		await api.serverBackup.saveSchedule(daily('02:00'));
		const state = await api.serverBackup.state({ zone: 'machine' });
		expect(state.schedule.time_zone).toBe('CET (UTC+01:00)');
		expect(state.schedule.next_at).toBe('2027-01-14T01:00:00Z');
	});

	it('refuses a zone that is not in the list with 422 validation on zone', async () => {
		const api = await demo({ demoBackup: 'set' });
		for (const zone of ['Mars/Olympus', '', 'Local']) {
			const error = await api.serverBackup.state({ zone }).catch((e: unknown) => e);
			expect(error).toBeInstanceOf(ApiError);
			expect((error as ApiError).status).toBe(422);
			expect((error as ApiError).fields).toEqual({ zone: 'invalid' });
		}
	});
});

describe('nextBackupAt, the demo server', () => {
	const schedule = { enabled: true, frequency: 'daily' as const, weekday: 0, time: '02:00' };

	it('runs a time that a change of time skips after it, once (29 March 2026 in Paris)', () => {
		// 02:30 does not exist that night: it is 03:30 in Paris, 01:30 UTC.
		const next = nextBackupAt(
			{ ...schedule, time: '02:30' },
			'Europe/Paris',
			Date.parse('2026-03-29T00:00:00Z')
		);
		expect(next).toBe('2026-03-29T01:30:00Z');
	});

	it('waits for the right weekday', () => {
		// 2027-01-13 is a Wednesday; the next Sunday is the 17th.
		const next = nextBackupAt(
			{ ...schedule, frequency: 'weekly', weekday: 0 },
			'UTC',
			Date.parse('2027-01-13T12:00:00Z')
		);
		expect(next).toBe('2027-01-17T02:00:00Z');
	});
});
