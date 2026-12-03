import type { TrashItem } from '#lib/api/types.ts';
import { formatBytes } from '#lib/i18n/format.ts';
import { getLocale } from '#lib/i18n/locale.ts';
import {
	addon_history_delete_versions,
	addon_history_delete_versions_count
} from '#lib/paraglide/messages.js';
import { countVersions, type Api, type HistoryCount } from './contract.ts';

/** Most ids one count asks about (the route takes 1 to 1,000). */
const COUNT_CHUNK = 1000;

/**
 * The sentence under "Delete forever" and "Empty trash": the old versions go
 * too, with at least their number and size when there are some. The count
 * covers only what the person may see and change, so it is never worded as a
 * total. `items` is how many items the question is about (singular wording for 1).
 */
export function deleteNote(count: HistoryCount | null, items = 2): string {
	if (count === null) return addon_history_delete_versions({ items });
	if (count.versions === 0) return '';
	return addon_history_delete_versions_count({
		items,
		count: count.versions,
		size: formatBytes(count.bytes, getLocale())
	});
}

/**
 * What deleting these trash items for good takes with them, or, for "all", the
 * whole of the caller's trash (it may hold more than the page has loaded).
 * Items of a mounted space have no history and are left out. Null when it
 * cannot be told (the generic sentence is shown).
 */
export async function countForTrash(
	api: Pick<Api, 'historyCount' | 'historyCountTrash'>,
	what: readonly TrashItem[] | 'all'
): Promise<HistoryCount | null> {
	try {
		if (what === 'all') return await api.historyCountTrash();
		const ids = what.filter((item) => item.spaceKind !== 'mounted').map((item) => item.id);
		if (ids.length === 0) return { versions: 0, bytes: 0 };
		let versions = 0;
		let bytes = 0;
		for (let i = 0; i < ids.length; i += COUNT_CHUNK) {
			const part = await countVersions(api, ids.slice(i, i + COUNT_CHUNK));
			versions += part.versions;
			bytes += part.bytes;
		}
		return { versions, bytes };
	} catch {
		return null;
	}
}
