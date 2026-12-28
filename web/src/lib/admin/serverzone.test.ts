import { describe, expect, it } from 'vitest';
import type { ServerZoneMachine } from '#lib/api/types.ts';
import {
	cityOf,
	formatNextBackup,
	formatZoneOf,
	machineName,
	machineText,
	offsetMinutes,
	offsetOfLabel,
	serverZoneOf,
	startsWithVowel,
	zoneNotice,
	zoneOfChoice
} from './serverzone.ts';

/*
 * The rules of the server's time zone screens (1.15, #168), without a page.
 * Each time is checked in both seasons, as 1.14.0 taught: winter (CET, +01:00)
 * and summer (CEST, +02:00) in Paris.
 */
const WINTER = Date.parse('2027-01-14T12:00:00Z');
const SUMMER = Date.parse('2027-07-14T12:00:00Z');

const docker: ServerZoneMachine = {
	name: null,
	label: 'CET (UTC+01:00)',
	source: 'localtime',
	candidates: ['Europe/Monaco', 'Europe/Paris']
};
const binary: ServerZoneMachine = {
	name: 'Europe/Paris',
	label: 'Europe/Paris',
	source: 'link',
	candidates: []
};
const noMount: ServerZoneMachine = { name: 'UTC', label: 'UTC', source: 'none', candidates: [] };
const zones = ['Europe/Monaco', 'Europe/Paris', 'America/New_York', 'UTC'];

describe('the name of "Like the machine"', () => {
	it('is the name the server knows', () => {
		expect(machineName(binary, 'America/New_York')).toBe('Europe/Paris');
		expect(machineText(binary, 'America/New_York')).toBe('Europe/Paris');
	});

	it('is the browser zone when it is one of the candidates', () => {
		expect(machineName(docker, 'Europe/Paris')).toBe('Europe/Paris');
		expect(machineText(docker, 'Europe/Monaco')).toBe('Europe/Monaco');
	});

	it('is the label of the machine when the browser zone is not a candidate', () => {
		expect(machineName(docker, 'America/New_York')).toBeNull();
		expect(machineText(docker, 'America/New_York')).toBe('CET (UTC+01:00)');
	});
});

describe('offsets', () => {
	it('reads Paris at +60 in winter and +120 in summer', () => {
		expect(offsetMinutes('Europe/Paris', WINTER)).toBe(60);
		expect(offsetMinutes('Europe/Paris', SUMMER)).toBe(120);
		expect(offsetMinutes('America/New_York', WINTER)).toBe(-300);
		expect(offsetMinutes('UTC', SUMMER)).toBe(0);
	});

	it('is null for a zone the platform does not know', () => {
		expect(offsetMinutes('Mars/Olympus', WINTER)).toBeNull();
	});

	it('reads the offset of a label', () => {
		expect(offsetOfLabel('CET (UTC+01:00)')).toBe(60);
		expect(offsetOfLabel('IST (UTC+05:30)')).toBe(330);
		expect(offsetOfLabel('EST (UTC-05:00)')).toBe(-300);
		expect(offsetOfLabel('UTC')).toBeNull();
	});

	it('writes the offset of the label for Intl when no name is known', () => {
		const zone = zoneOfChoice('machine', { ...docker, candidates: [] }, 'America/New_York');
		expect(formatZoneOf(zone)).toBe('+01:00');
		expect(formatZoneOf(zoneOfChoice('machine', docker, 'America/New_York'))).toBe(
			'Europe/Monaco'
		);
	});
});

describe('the zone the server runs in', () => {
	it('is null for a server before 1.15, which sends nothing', () => {
		expect(serverZoneOf({}, 'Europe/Paris')).toBeNull();
	});

	it('is the named zone, or the machine', () => {
		expect(
			serverZoneOf({ timeZone: 'America/New_York', timeZoneMachine: docker }, 'Europe/Paris')
		).toMatchObject({ name: 'America/New_York', text: 'America/New_York' });
		expect(
			serverZoneOf({ timeZone: 'machine', timeZoneMachine: docker }, 'Europe/Paris')
		).toMatchObject({
			name: 'Europe/Paris'
		});
		expect(
			serverZoneOf({ timeZone: 'machine', timeZoneMachine: docker }, 'America/New_York')
		).toMatchObject({ name: null, text: 'CET (UTC+01:00)', probe: 'Europe/Monaco' });
	});
});

describe('the notice that the server is at another time', () => {
	const utc = { timeZone: 'UTC', timeZoneMachine: noMount, timeZones: zones };

	it('shows for a server in UTC with a browser in Paris, in both seasons', () => {
		for (const now of [WINTER, SUMMER]) {
			expect(zoneNotice(utc, 'Europe/Paris', now)).toEqual({
				server: 'UTC',
				browser: 'Europe/Paris',
				usable: true
			});
		}
	});

	it('does not show when the offsets are equal, even for two names', () => {
		// London is at +00:00 in winter, like Abidjan: nothing to say. In summer it is not.
		const london = { timeZone: 'Europe/London', timeZoneMachine: noMount, timeZones: zones };
		expect(zoneNotice(london, 'Africa/Abidjan', WINTER)).toBeNull();
		expect(zoneNotice(london, 'Africa/Abidjan', SUMMER)).not.toBeNull();
	});

	it('does not show when the server follows the same offset under another name', () => {
		const server = { timeZone: 'Europe/Berlin', timeZoneMachine: noMount, timeZones: zones };
		expect(zoneNotice(server, 'Europe/Paris', WINTER)).toBeNull();
		expect(zoneNotice(server, 'Europe/Paris', SUMMER)).toBeNull();
	});

	it('does not show when the browser zone is one of the machine candidates', () => {
		const server = { timeZone: 'machine', timeZoneMachine: docker, timeZones: zones };
		expect(zoneNotice(server, 'Europe/Paris', WINTER)).toBeNull();
		// Another browser: the machine (CET) is at another offset.
		expect(zoneNotice(server, 'America/New_York', WINTER)).toMatchObject({
			server: 'CET (UTC+01:00)'
		});
	});

	it('reads a machine with no name and no candidate by the offset of its label', () => {
		const odd = {
			timeZone: 'machine',
			timeZoneMachine: { ...docker, candidates: [] },
			timeZones: zones
		};
		expect(zoneNotice(odd, 'Europe/Paris', WINTER)).toBeNull();
		expect(zoneNotice(odd, 'America/New_York', WINTER)).not.toBeNull();
	});

	it('is not offered for a browser zone the server does not list', () => {
		expect(zoneNotice(utc, 'Asia/Tokyo', WINTER)).toEqual({
			server: 'UTC',
			browser: 'Asia/Tokyo',
			usable: false
		});
	});

	it('does not show for a server that does not send the fields', () => {
		expect(zoneNotice({}, 'Europe/Paris', WINTER)).toBeNull();
	});
});

describe('the next backup, in the zone of the server', () => {
	it('writes 02:00 in Paris in winter (01:00 UTC), whatever the browser', () => {
		expect(formatNextBackup('2027-01-14T01:00:00Z', 'Europe/Paris', 'en')).toBe(
			'Thursday, January 14 at 02:00'
		);
		expect(formatNextBackup('2027-01-14T01:00:00Z', 'Europe/Paris', 'fr')).toContain('02:00');
	});

	it('writes 02:00 in Paris in summer (00:00 UTC): the hour of CEST, not of CET', () => {
		expect(formatNextBackup('2027-07-14T00:00:00Z', 'Europe/Paris', 'en')).toBe(
			'Wednesday, July 14 at 02:00'
		);
	});

	it('writes the time of another zone, and falls back to UTC for an unknown one', () => {
		expect(formatNextBackup('2027-01-14T01:00:00Z', 'America/New_York', 'en')).toBe(
			'Wednesday, January 13 at 20:00'
		);
		expect(formatNextBackup('2027-01-14T01:00:00Z', 'Mars/Olympus', 'en')).toBe(
			'Thursday, January 14 at 01:00'
		);
		expect(formatNextBackup('2027-01-14T01:00:00Z', '+01:00', 'en')).toBe(
			'Thursday, January 14 at 02:00'
		);
	});
});

describe('how a zone is said', () => {
	it('takes the city of a name', () => {
		expect(cityOf('Europe/Paris')).toBe('Paris');
		expect(cityOf('America/Argentina/Buenos_Aires')).toBe('Buenos Aires');
		expect(cityOf('UTC')).toBe('UTC');
	});

	it('knows the names French writes with d’', () => {
		expect(startsWithVowel('Auckland')).toBe(true);
		expect(startsWithVowel('Honolulu')).toBe(true);
		expect(startsWithVowel('Paris')).toBe(false);
	});

	it('knows the aspirated h of Hong Kong and Ho Chi Minh', () => {
		expect(startsWithVowel('Hong Kong')).toBe(false);
		expect(startsWithVowel('Ho Chi Minh')).toBe(false);
		expect(startsWithVowel('Honolulu')).toBe(true);
	});
});

describe('the notice once an administrator has chosen (1.15, #168)', () => {
	const utc = { timeZone: 'UTC', timeZoneMachine: noMount, timeZones: zones };

	it('is gone when timeZoneChosen is true, kept or changed, in both seasons', () => {
		for (const now of [WINTER, SUMMER]) {
			expect(zoneNotice({ ...utc, timeZoneChosen: true }, 'Europe/Paris', now)).toBeNull();
		}
	});

	it('stays when nobody has chosen: false, or not sent', () => {
		expect(
			zoneNotice({ ...utc, timeZoneChosen: false }, 'Europe/Paris', WINTER)
		).not.toBeNull();
		expect(zoneNotice(utc, 'Europe/Paris', WINTER)).not.toBeNull();
	});
});
