import type { ConvertOffer } from './client.ts';

/*
 * The dialog's decisions, without Svelte or the network: what several files
 * can all be given, how a format is named, and whether a size is valid.
 */

/** The bounds of the size of a picture (internal/addons/convert/actions). */
export const SIZE_MIN = 16;
export const SIZE_MAX = 8192;
/** What the field starts with: big enough for any screen, much lighter than a photo. */
export const SIZE_DEFAULT = 1600;

/**
 * The conversions every file can be given, in the order of the first file's
 * list. A conversion that keeps the format of one of the files needs a size
 * for the whole selection. Empty when one file has nothing offered.
 */
export function commonOffers(lists: readonly (readonly ConvertOffer[])[]): ConvertOffer[] {
	if (lists.length === 0) return [];
	const [first, ...rest] = lists;
	const out: ConvertOffer[] = [];
	for (const offer of first) {
		const same = rest.map((list) => list.find((other) => other.id === offer.id));
		if (same.some((other) => other === undefined)) continue;
		out.push({
			...offer,
			needsSize: offer.needsSize || same.some((other) => other?.needsSize)
		});
	}
	return out;
}

/** The name of a result format: ".webp" is "WebP", the others are upper case (a format's name is not translated). */
export function formatName(ext: string): string {
	const bare = ext.replace(/^\./, '').toLowerCase();
	return bare === 'webp' ? 'WebP' : bare.toUpperCase();
}

/** The size typed, a whole number of pixels within the bounds; null when it is not one. */
export function parseSize(text: string): number | null {
	const trimmed = text.trim();
	if (!/^\d{1,5}$/.test(trimmed)) return null;
	const value = Number(trimmed);
	return value >= SIZE_MIN && value <= SIZE_MAX ? value : null;
}
