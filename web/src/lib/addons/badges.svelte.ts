import type { AddedAddon, AddonId } from '#lib/api/types.ts';
import { frontendFor } from './registry.ts';

/*
 * The counts shown on the sidebar entries of the added addons (Reminders:
 * how many are overdue). Each addon with a `badge` in frontends.ts gives a
 * small loader; the sidebar asks again when the page changes and every
 * minute, and an addon's screens ask at once after a change (`force`).
 */
class Badges {
	counts = $state<Record<AddonId, number>>({});
}

export const badges = new Badges();

let last = 0;
/** Bumped when the counts are cleared, so a read still in flight does not bring them back. */
let generation = 0;

/** Forgets every count: the session ended, and the next account must not see them. */
export function clearBadges(): void {
	generation++;
	last = 0;
	for (const id of Object.keys(badges.counts)) delete badges.counts[id];
}

/** Reads the counts again, at most every 5 seconds unless `force`. */
export async function refreshBadges(added: readonly AddedAddon[], force = false): Promise<void> {
	const t = Date.now();
	if (!force && t - last < 5000) return;
	last = t;
	const mine = generation;
	await Promise.all(
		added.map(async (addon) => {
			const badge = addon.state === 'added' ? frontendFor(addon.id)?.badge : undefined;
			if (!badge) return;
			try {
				const count = await badge.load();
				if (mine === generation) badges.counts[addon.id] = count;
			} catch {
				// Kept as it was: a count is a help, not worth an error.
			}
		})
	);
}

/** The count of an addon and the words that say it, or undefined when there is nothing to show. */
export function badgeOf(id: AddonId): { count: number; label: string } | undefined {
	const count = badges.counts[id] ?? 0;
	const badge = frontendFor(id)?.badge;
	return badge && count > 0 ? { count, label: badge.label(count) } : undefined;
}
