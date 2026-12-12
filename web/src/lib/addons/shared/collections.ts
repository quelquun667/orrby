/*
 * What the Calendar's calendars and the Reminders' lists have in common
 * (1.9.0): the colours, the two groups of the column ("mine", "shared with
 * me"), and the colour a person sees for one. Pure.
 */
import type { AccessLevel, OwnerRef } from './sharing';

/** The seven colours of the palette, as the server knows them, and how they show. */
export const PALETTE: Record<string, string> = {
	teal: '#0e7490',
	blue: '#2563eb',
	green: '#15803d',
	amber: '#b45309',
	red: '#b91c1c',
	violet: '#6d28d9',
	grey: '#52525b'
};
export const PALETTE_NAMES = Object.keys(PALETTE);

/** The most calendars (or lists) one account owns, and shows at once. */
export const MAX_COLLECTIONS = 50;

/** A calendar or a list, as the column needs it. */
export interface ColumnItem {
	id: string;
	/** "" for one that was never named: the app shows the default name. */
	name: string;
	legacy: boolean;
	colour: string;
	level: AccessLevel;
	/** null for one's own. */
	owner: OwnerRef | null;
	hidden: boolean;
	myColour: string | null;
	ordering: number;
	shared: number;
}

const byOrder = <T extends ColumnItem>(a: T, b: T) => a.ordering - b.ordering;

/** Mine first, then what is shared with me, each in the order the person set. */
export function groups<T extends ColumnItem>(items: T[]): { mine: T[]; shared: T[] } {
	return {
		mine: items.filter((i) => i.owner === null).sort(byOrder),
		shared: items.filter((i) => i.owner !== null).sort(byOrder)
	};
}

export const displayName = (item: { name: string }, fallback: string) => item.name || fallback;

/** The colour the person sees: their own choice, else the owner's. */
export const colourOf = (item: { colour: string; myColour: string | null }): string =>
	item.myColour ?? item.colour;

/** The hex of a colour name; the grey of the palette for one it does not know. */
export const hexOf = (name: string): string => PALETTE[name] ?? PALETTE.grey;

/** The ids of what is shown, for the occurrences and the reminders asked for. */
export const shownIds = (items: ColumnItem[]): string[] =>
	items.filter((i) => !i.hidden).map((i) => i.id);

/** The first calendar (or list) the person owns: where a new item goes by default. */
export const defaultOf = <T extends ColumnItem>(items: T[]): T | undefined =>
	groups(items).mine.find((i) => i.legacy) ?? groups(items).mine[0];

/** What the person may add to: their own, and what is shared to edit. */
export const writable = <T extends ColumnItem>(items: T[]): T[] =>
	[...groups(items).mine, ...groups(items).shared].filter(
		(i) => i.level === 'owner' || i.level === 'edit'
	);
