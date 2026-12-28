import { ApiError } from './client.ts';
import type { AdminSettings, ServerZoneMachine } from './types.ts';

/*
 * The server's time zone in the mock (dev:mock, `&mockZone=`), 1.15 (#168).
 * Three servers, chosen by the address:
 *   - `utc`: a server installed before 1.15, in UTC, that kept its time (the
 *     notice offers the browser's zone). This is also the demo without the option;
 *   - `docker`: Docker with `/etc/localtime` mounted from a host in Paris: the
 *     machine has no name (`name` null), two candidates, a label with the offset;
 *   - `binary`: a binary whose system zone has a name (`Europe/Paris`, a link).
 * Like the server, it refuses a name that is not in the list (422
 * `validation`, `fields.timeZone`).
 */

export type ZoneDemo = 'utc' | 'docker' | 'binary';

/** The zones the demo accepts: the platform's own, plus UTC (the real list has about 440 names). */
export const MOCK_ZONES: string[] = (() => {
	let names: string[];
	try {
		names = Intl.supportedValuesOf('timeZone');
	} catch {
		names = ['Europe/Paris', 'Europe/Monaco', 'America/New_York'];
	}
	return [...new Set([...names, 'UTC'])].sort();
})();

/** The machine of each demo. */
export function mockMachine(demo: ZoneDemo | undefined): ServerZoneMachine {
	if (demo === 'docker') {
		return {
			name: null,
			label: 'CET (UTC+01:00)',
			source: 'localtime',
			candidates: ['Europe/Monaco', 'Europe/Paris']
		};
	}
	if (demo === 'binary') {
		return { name: 'Europe/Paris', label: 'Europe/Paris', source: 'link', candidates: [] };
	}
	return { name: 'UTC', label: 'UTC', source: 'none', candidates: [] };
}

/** What the setting holds before an administrator picks one: a server that kept its time, or the machine's. */
export function initialZone(demo: ZoneDemo | undefined): string {
	return demo === 'docker' || demo === 'binary' ? 'machine' : 'UTC';
}

/** The three fields of 1.15 in GET and PATCH /admin/settings. */
export function zoneFields(
	stored: string | undefined,
	demo: ZoneDemo | undefined,
	chosen?: boolean
): Required<Pick<AdminSettings, 'timeZone' | 'timeZoneChosen' | 'timeZoneMachine' | 'timeZones'>> {
	return {
		timeZone: stored ?? initialZone(demo),
		// Nobody has chosen in any of the demo's states until a PATCH of timeZone.
		timeZoneChosen: chosen === true,
		timeZoneMachine: mockMachine(demo),
		timeZones: MOCK_ZONES
	};
}

/** The PATCH value check: `machine` or a name of the list, else 422 `validation` on `timeZone`. */
export function checkZone(value: unknown): boolean {
	return value === 'machine' || (typeof value === 'string' && MOCK_ZONES.includes(value));
}

/** The 422 of an unknown zone, for `?zone=` of GET /admin/backup (the field is `zone`). */
export function zoneRefused(): ApiError {
	return new ApiError(422, 'validation', 'Invalid time zone', { fields: { zone: 'invalid' } });
}

/**
 * The zone name a value stands for: `machine` is the machine's own zone (its
 * name, else the first candidate, else UTC).
 */
export function zoneName(value: string, machine: ServerZoneMachine): string {
	if (value !== 'machine') return value;
	return machine.name ?? machine.candidates[0] ?? 'UTC';
}

/** What "Server time (…)" shows: the name, else the label of the machine. */
export function zoneLabel(value: string, machine: ServerZoneMachine): string {
	return value === 'machine' ? (machine.name ?? machine.label) : value;
}

function offsetOf(zone: string, at: number): number {
	const parts = new Intl.DateTimeFormat('en-US', {
		timeZone: zone,
		hourCycle: 'h23',
		year: 'numeric',
		month: 'numeric',
		day: 'numeric',
		hour: 'numeric',
		minute: 'numeric',
		second: 'numeric'
	}).formatToParts(new Date(at));
	const part = (type: string) => Number(parts.find((p) => p.type === type)?.value);
	const wall = Date.UTC(
		part('year'),
		part('month') - 1,
		part('day'),
		part('hour'),
		part('minute'),
		part('second')
	);
	return Math.round((wall - Math.floor(at / 1000) * 1000) / 60_000);
}

/** The instant (ms) at which the clock of `zone` reads that wall time; the offset is read twice, for the hour that a change of time moves. */
function wallToInstant(zone: string, y: number, mo: number, d: number, h: number, mi: number) {
	const naive = Date.UTC(y, mo, d, h, mi);
	const first = naive - offsetOf(zone, naive) * 60_000;
	return naive - offsetOf(zone, first) * 60_000;
}

/** The schedule the mock needs to tell the next backup. */
export interface MockSchedule {
	enabled: boolean;
	frequency: 'daily' | 'weekly';
	/** 0 (Sunday) to 6. */
	weekday: number;
	/** HH:MM. */
	time: string;
}

/**
 * The instant, as ISO UTC, of the next automatic backup after `now` (ms),
 * the "HH:MM" of the schedule read in `zone`; null when it is off. Like the
 * server, a time that a change of time skips runs once, after it.
 */
export function nextBackupAt(schedule: MockSchedule, zone: string, now: number): string | null {
	if (!schedule.enabled) return null;
	const [h, mi] = schedule.time.split(':').map(Number);
	// The day the clock of the zone reads now, then each day after it.
	const today = new Date(now + offsetOf(zone, now) * 60_000);
	for (let add = 0; add < 9; add++) {
		const day = new Date(
			Date.UTC(today.getUTCFullYear(), today.getUTCMonth(), today.getUTCDate() + add)
		);
		if (schedule.frequency === 'weekly' && day.getUTCDay() !== schedule.weekday) continue;
		const at = wallToInstant(
			zone,
			day.getUTCFullYear(),
			day.getUTCMonth(),
			day.getUTCDate(),
			h,
			mi
		);
		if (at > now) return new Date(at).toISOString().replace('.000Z', 'Z');
	}
	return null;
}
