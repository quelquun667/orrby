import type {
	CategoryUsage,
	DuplicateGroup,
	ExtensionUsage,
	FileNode,
	StorageFolderResponse,
	StorageReport
} from '#lib/api/types.ts';

/*
 * The pure part of the Storage page: what the numbers of the API become
 * (shares, filters, breadcrumb) and the one rule about duplicates. No state
 * and no UI in here, so it is unit-tested.
 */

/** The extension of a name as the server writes it: lower case, no dot, "" for none. */
export function extensionOf(name: string): string {
	const dot = name.lastIndexOf('.');
	return dot <= 0 ? '' : name.slice(dot + 1).toLowerCase();
}

/** The part of `whole` that `part` is, between 0 and 1 (0 for an empty whole). */
export function share(part: number, whole: number): number {
	return whole > 0 ? Math.min(1, Math.max(0, part / whole)) : 0;
}

/**
 * A share as a percentage in the reader's language. Something small but not empty
 * never reads "0 %": below what the digits can show it reads "< 1 %" ("< 0.1 %" with
 * one decimal), so a few KB are not mistaken for nothing.
 */
export function formatShare(part: number, whole: number, locale: string, digits = 0): string {
	const fraction = share(part, whole);
	const format = new Intl.NumberFormat(locale, {
		style: 'percent',
		maximumFractionDigits: digits
	});
	const smallest = 10 ** -(digits + 2); // 1 % with no decimal, 0.1 % with one
	if (part > 0 && fraction > 0 && fraction < smallest / 2) return `< ${format.format(smallest)}`;
	// Never reads 100 % while something is left: 99.6 % reads "> 99 %".
	if (fraction < 1 && fraction >= 1 - smallest / 2) return `> ${format.format(1 - smallest)}`;
	return format.format(fraction);
}

/** The categories that hold something, in the server's order: the layers of the bar. */
export function usedCategories(report: Pick<StorageReport, 'categories'>): CategoryUsage[] {
	return report.categories.filter((c) => c.bytes > 0 || c.files > 0);
}

export interface ExtensionTotals {
	files: number;
	bytes: number;
}

/** What the extension rows add up to: the live files, the trash left out. */
export function extensionTotals(extensions: readonly ExtensionUsage[]): ExtensionTotals {
	return extensions.reduce(
		(sum, e) => ({ files: sum.files + e.files, bytes: sum.bytes + e.bytes }),
		{ files: 0, bytes: 0 }
	);
}

/** The files of one extension among a list ("" is the files without one); null keeps all. */
export function onlyExtension<T extends Pick<FileNode, 'name'>>(
	files: readonly T[],
	extension: string | null
): T[] {
	return extension === null ? [...files] : files.filter((f) => extensionOf(f.name) === extension);
}

export interface Crumb {
	/** The folder id; null for the root of the space. */
	id: string | null;
	name: string;
}

/** The breadcrumb of a folder: the space, the folders down to it, then the folder itself. */
export function crumbs(spaceName: string, response: StorageFolderResponse | null): Crumb[] {
	const root: Crumb = { id: null, name: spaceName };
	if (!response) return [root];
	return [
		root,
		...response.path.map((p) => ({ id: p.id, name: p.name })),
		{ id: response.folder.id, name: response.folder.name }
	];
}

/** A key for a group of duplicates (the API has no id for them). */
export function groupKey(group: Pick<DuplicateGroup, 'sha256' | 'size'>): string {
	return `${group.size}:${group.sha256}`;
}

/**
 * Whether `id` may be ticked in `group` given the copies already ticked: never
 * the last one that is not. A copy already ticked can always be unticked.
 */
export function canPick(group: DuplicateGroup, picked: readonly string[], id: string): boolean {
	if (picked.includes(id)) return true;
	if (!group.copies.some((c) => c.id === id)) return false;
	return picked.length + 1 < group.copies.length;
}

/** "Keep this one": every other copy of the group is ticked, this one never. */
export function keepOnly(group: DuplicateGroup, id: string): string[] {
	if (!group.copies.some((c) => c.id === id)) return [];
	return group.copies.filter((c) => c.id !== id).map((c) => c.id);
}

/**
 * What may be sent to the trash for a group: the ticked copies that are still
 * in it, and never all of them (the oldest copy, the likely original, stays
 * if the ticks covered everything). Guards the rule even if a tick got through.
 */
export function safePicks(group: DuplicateGroup, picked: readonly string[]): string[] {
	const ids = group.copies.map((c) => c.id).filter((id) => picked.includes(id));
	return ids.length >= group.copies.length ? ids.slice(1) : ids;
}

/** Drops the ticks of copies that are no longer on screen, and of groups that are gone. */
export function prunePicks(
	groups: readonly DuplicateGroup[],
	picks: Readonly<Record<string, string[]>>
): Record<string, string[]> {
	const next: Record<string, string[]> = {};
	for (const group of groups) {
		const kept = safePicks(group, picks[groupKey(group)] ?? []);
		if (kept.length > 0) next[groupKey(group)] = kept;
	}
	return next;
}
