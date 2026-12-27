/*
 * The time zone of an event or a reminder, said under its times when it is
 * not the browser's: the fields keep the wall clock of that zone, so the
 * grid (read in the browser's zone) and the fields may show two hours.
 */
import * as m from '#lib/paraglide/messages.js';

/** "America/New_York" -> "New York", "Etc/GMT+5" -> "GMT+5". */
export function zoneCity(zone: string): string {
	const last = zone.split('/').pop() ?? zone;
	return last.replaceAll('_', ' ');
}

/**
 * The line under the times of an item written in another zone than `browser`
 * ("New York time (America/New_York)"), null when it is the same zone or the
 * item has none.
 */
export function otherZoneNote(zone: string | null | undefined, browser: string): string | null {
	if (!zone || zone === browser) return null;
	return m.device_zone_other({ city: zoneCity(zone), zone });
}

/**
 * The line under the times of a repeating series a device wrote on UTC's
 * clock (#135): the fields show the browser's clock, the series keeps UTC's
 * until a time or the repeat changes. A box that cannot save says only where
 * the series comes from.
 */
export function utcSeriesNote(readOnly: boolean): string {
	return readOnly ? m.device_series_utc() : m.device_series_utc_edit();
}
