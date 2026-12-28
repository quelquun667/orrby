import { cityOf, startsWithVowel } from '#lib/admin/serverzone.ts';
import * as m from '#lib/paraglide/messages.js';

/**
 * A zone as a sentence says it, after "the time of": "Europe/Paris" as "de Paris"
 * (French) or "Paris", "America/New_York" as "de New York"; "UTC" and a label
 * ("CET (UTC+01:00)") as they are. The full name stays in the list of the
 * choice and in the address (`?use=`).
 */
export function zonePhrase(text: string): string {
	if (!text.includes('/')) return text;
	const city = cityOf(text);
	// "Etc/UTC" is said like "UTC": never "d'UTC".
	if (city === 'UTC') return city;
	return startsWithVowel(city)
		? m.serverzone_phrase_vowel({ city })
		: m.serverzone_phrase_city({ city });
}
