import type { EntryLevel, Space, SpaceScan } from '#lib/api/types.ts';
import { getLocale } from '#lib/i18n/locale.ts';
import * as m from '#lib/paraglide/messages.js';

/*
 * The part of the mounted-space rules the first screen needs (the sidebar, the
 * explorer's write check, the layout's scan poll). It is a file of its own so
 * the opening does not carry the texts of the mount forms in `mounts.ts`
 * (scripts/js-budget.mjs): add here only what the first screen reads.
 */

/** A count in the person's language: "18 432" or "18,432". */
export const formatCount = (value: number): string =>
	new Intl.NumberFormat(getLocale()).format(value);

/** The scan is still working: the folder can be browsed, the list grows. */
export const isScanning = (scan: SpaceScan | undefined): boolean =>
	scan?.state === 'scanning' || scan?.state === 'pending';

/** What keeps a person from changing things in a space; null when nothing does. */
export type WriteBlock = 'read_only' | 'offline' | 'no_right';

/**
 * Why the person cannot write in this space, for the reason shown where the
 * actions are missing. A personal or shared space only has `no_right`.
 */
export function writeBlock(
	space: Pick<Space, 'readOnly' | 'scan'> | null,
	access: EntryLevel
): WriteBlock | null {
	if (space?.scan?.state === 'offline') return 'offline';
	if (space?.readOnly) return 'read_only';
	return access === 'write' || access === 'full' ? null : 'no_right';
}

/** The state of a space in the sidebar: a word and its kind, or null when there is nothing to say. */
export function sidebarStatus(
	space: Pick<Space, 'kind' | 'readOnly' | 'scan'>
): { label: string; kind: 'scanning' | 'offline' | 'problem' | 'read_only' } | null {
	if (space.kind !== 'mounted' || !space.scan) return null;
	const { state, files } = space.scan;
	if (state === 'scanning' || state === 'pending') {
		return {
			label: m.mount_side_scanning({ files: formatCount(files) }),
			kind: 'scanning'
		};
	}
	if (state === 'offline') return { label: m.mount_side_offline(), kind: 'offline' };
	if (state === 'suspect_empty' || state === 'error') {
		return { label: m.mount_side_problem(), kind: 'problem' };
	}
	if (space.readOnly) return { label: m.mount_side_read_only(), kind: 'read_only' };
	return null;
}
