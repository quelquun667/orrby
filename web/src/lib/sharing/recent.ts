import type { LinksResponse, ShareLink } from '#lib/api/types.ts';

/*
 * After one's own password change, the Account page lists the links this
 * account created lately (owner's decision, 2026-12-02): a link someone else
 * made with a stolen session stays active through the change, so the person
 * is shown what to check.
 */

/** How far back the list goes. */
export const RECENT_LINK_DAYS = 30;

const RECENT_MS = RECENT_LINK_DAYS * 24 * 60 * 60 * 1000;

/** The most pages of GET /links read for the list (100 links a page). */
export const RECENT_LINK_PAGES = 20;

/**
 * Whether a link created at `createdAt` is recent at `now`: created at most
 * 30 days before (exactly 30 days still counts), or later than `now` (a
 * clock ahead of the browser's). An unreadable date counts too: a link is
 * never left out of the list by a date it cannot read.
 */
export function isRecentLink(createdAt: string, now: Date): boolean {
	const at = Date.parse(createdAt);
	if (Number.isNaN(at)) return true;
	return now.getTime() - at <= RECENT_MS;
}

/** The recent links among `links`, in their order. */
export function recentLinks(links: ShareLink[], now: Date): ShareLink[] {
	return links.filter((link) => isRecentLink(link.createdAt, now));
}

/**
 * Reads the person's links page by page (GET /links, newest first) and keeps
 * the recent ones; it stops at the first page that holds an older link, at
 * the last page, or after RECENT_LINK_PAGES pages. `more` is true when it
 * stopped at that limit with pages left: the list is then not the whole
 * truth, and the person is sent to Shared.
 */
export async function loadRecentLinks(
	list: (cursor?: string) => Promise<LinksResponse>,
	now: Date
): Promise<{ links: ShareLink[]; more: boolean }> {
	const out: ShareLink[] = [];
	let more = false;
	let cursor: string | undefined;
	for (let page = 0; page < RECENT_LINK_PAGES; page++) {
		const answer = await list(cursor);
		const recent = recentLinks(answer.links, now);
		out.push(...recent);
		if (answer.cursor === null || recent.length < answer.links.length) break;
		cursor = answer.cursor;
		more = page === RECENT_LINK_PAGES - 1;
	}
	return { links: out, more };
}
