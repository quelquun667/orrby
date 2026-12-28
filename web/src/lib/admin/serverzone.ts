import type { AdminSettings, ServerZoneMachine } from '#lib/api/types.ts';
import type { Locale } from '#lib/i18n/locale.ts';

/*
 * The server's time zone in Administration (1.15, #168): the pure rules the
 * screens share, tested without a page. The server's zone is the one its logs
 * and the automatic backup follow. Calendar and Reminders never read it.
 */

/** The value of `AdminSettings.timeZone` that follows the machine. */
export const FOLLOW_MACHINE = 'machine';

/** The zone of this browser, as the platform names it ("UTC" for its UTC aliases). */
export function browserZone(): string {
	let zone = 'UTC';
	try {
		zone = new Intl.DateTimeFormat().resolvedOptions().timeZone || 'UTC';
	} catch {
		// A platform without Intl zones: UTC.
	}
	return zone === 'Etc/UTC' || zone === 'GMT' || zone === 'Etc/GMT' ? 'UTC' : zone;
}

/**
 * The name the machine's zone goes by on this screen: its own name when the
 * server knows it, else the browser's zone when it is one of the candidates
 * (the machine and the browser then follow the same changes of time), else
 * null.
 */
export function machineName(machine: ServerZoneMachine, browser: string): string | null {
	if (machine.name) return machine.name;
	return machine.candidates.includes(browser) ? browser : null;
}

/** What "Like the machine" shows in brackets: `machineName`, else the server's label ("CET (UTC+01:00)"). */
export function machineText(machine: ServerZoneMachine, browser: string): string {
	return machineName(machine, browser) ?? machine.label;
}

/** The zone the server runs in now, as this screen can name and read it. */
export interface ServerZone {
	/** The name when it is known: `AdminSettings.timeZone`, or the machine's. */
	name: string | null;
	/** What to say of it: the name, else the label of the machine. */
	text: string;
	/**
	 * A zone name that has the server's changes of time, to read its offset or
	 * to write a time in it; null when only the label of the machine is known.
	 */
	probe: string | null;
	/** The label of the machine ("CET (UTC+01:00)"), when the zone is the machine's. */
	label: string | null;
}

/** The server's zone from the settings; null for a server that does not send the fields (before 1.15). */
export function serverZoneOf(
	settings: Pick<AdminSettings, 'timeZone' | 'timeZoneMachine'>,
	browser: string
): ServerZone | null {
	const value = settings.timeZone;
	const machine = settings.timeZoneMachine;
	if (value === undefined || !machine) return null;
	if (value !== FOLLOW_MACHINE) return { name: value, text: value, probe: value, label: null };
	return zoneOfMachine(machine, browser);
}

/** The machine's zone (what the choice "Like the machine" gives). */
export function zoneOfMachine(machine: ServerZoneMachine, browser: string): ServerZone {
	const name = machineName(machine, browser);
	return {
		name,
		text: name ?? machine.label,
		probe: name ?? machine.candidates[0] ?? null,
		label: machine.label
	};
}

/** The zone a choice of the field gives: `machine`, or a name. */
export function zoneOfChoice(
	choice: string,
	machine: ServerZoneMachine,
	browser: string
): ServerZone {
	return choice === FOLLOW_MACHINE
		? zoneOfMachine(machine, browser)
		: { name: choice, text: choice, probe: choice, label: null };
}

/** Minutes east of UTC that `zone` is at, at the instant `at` (ms); null when the platform does not know the zone. */
export function offsetMinutes(zone: string, at: number): number | null {
	try {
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
		const offset = Math.round((wall - Math.floor(at / 1000) * 1000) / 60_000);
		return Number.isFinite(offset) ? offset : null;
	} catch {
		return null;
	}
}

/** The offset a label of the server writes ("CET (UTC+01:00)", "UTC+05:30"), in minutes; null when it has none. */
export function offsetOfLabel(label: string): number | null {
	const found = /UTC([+-])(\d{2}):(\d{2})/.exec(label);
	if (!found) return null;
	const minutes = Number(found[2]) * 60 + Number(found[3]);
	return found[1] === '-' ? -minutes : minutes;
}

/** The zone as `Intl` takes it for formatting: a name, else the fixed offset of the label ("+01:00"); null when neither. */
export function formatZoneOf(zone: ServerZone): string | null {
	if (zone.probe) return zone.probe;
	const offset = zone.label ? offsetOfLabel(zone.label) : null;
	if (offset === null) return null;
	const sign = offset < 0 ? '-' : '+';
	const abs = Math.abs(offset);
	return `${sign}${String(Math.floor(abs / 60)).padStart(2, '0')}:${String(abs % 60).padStart(2, '0')}`;
}

/**
 * The zone to write times in from the server's own label ("Europe/Paris", or
 * "CET (UTC+01:00)" for a machine without a known name): the name when the
 * platform knows it, else the fixed offset of the label; null when neither.
 */
export function zoneFromLabel(label: string): string | null {
	if (!label) return null;
	try {
		new Intl.DateTimeFormat('en', { timeZone: label });
		return label;
	} catch {
		return formatZoneOf({ name: null, text: label, probe: null, label });
	}
}

/** The offset of the server's zone at `at`, in minutes; null when it cannot be told. */
export function serverOffset(zone: ServerZone, at: number): number | null {
	if (zone.probe) return offsetMinutes(zone.probe, at);
	return zone.label ? offsetOfLabel(zone.label) : null;
}

/** The notice of the server's zone, when it is not the browser's. */
export interface ZoneNotice {
	/** How to say the server's zone: a name, else the label of the machine. */
	server: string;
	/** The browser's zone name. */
	browser: string;
	/** The browser's zone is one the server accepts: the notice can offer it. */
	usable: boolean;
}

/**
 * The notice that the server is at another time than this browser: when the
 * server's offset, now, differs from the browser's. Not when the server
 * follows the same offset, nor when the browser's zone is one of the machine's
 * candidates (the machine then follows it), nor once an administrator has
 * chosen a zone in Orrby, kept one included (`timeZoneChosen`). Never changes
 * anything.
 */
export function zoneNotice(
	settings: Pick<AdminSettings, 'timeZone' | 'timeZoneChosen' | 'timeZoneMachine' | 'timeZones'>,
	browser: string,
	now: number
): ZoneNotice | null {
	if (settings.timeZoneChosen === true) return null;
	const server = serverZoneOf(settings, browser);
	if (!server) return null;
	if (server.name === browser) return null;
	const there = serverOffset(server, now);
	const here = offsetMinutes(browser, now);
	if (there === null || here === null || there === here) return null;
	return {
		server: server.text,
		browser,
		usable: (settings.timeZones ?? []).includes(browser)
	};
}

/** "Europe/Paris" -> "Paris", "America/Argentina/Buenos_Aires" -> "Buenos Aires"; "UTC" stays. */
export function cityOf(name: string): string {
	const last = name.split('/').pop() ?? name;
	return last.replace(/_/g, ' ');
}

/**
 * True when the city name starts with a vowel or a silent "h" (French writes
 * "d'Auckland", "d'Honolulu", "de Paris"). The aspirated "h" of the few zone
 * names that have one is listed: "de Hong Kong", "de Ho Chi Minh".
 */
export function startsWithVowel(city: string): boolean {
	if (/^(hong|ho)(\s|$)/i.test(city)) return false;
	return /^[aeiouyhàâäéèêëîïôöùûüœ]/i.test(city);
}

/**
 * A time in the server's zone: "mardi 14 juillet à 02:00". `at` is an ISO
 * instant; `zone` is what `formatZoneOf` gives. A zone the platform does not
 * know falls back to UTC, and the caller says which zone it is.
 */
export function formatNextBackup(iso: string, zone: string | null, locale: Locale): string {
	const date = new Date(iso);
	const options: Intl.DateTimeFormatOptions = {
		weekday: 'long',
		day: 'numeric',
		month: 'long',
		hour: '2-digit',
		minute: '2-digit',
		hourCycle: 'h23'
	};
	try {
		return new Intl.DateTimeFormat(locale, { ...options, timeZone: zone ?? 'UTC' }).format(
			date
		);
	} catch {
		return new Intl.DateTimeFormat(locale, { ...options, timeZone: 'UTC' }).format(date);
	}
}
