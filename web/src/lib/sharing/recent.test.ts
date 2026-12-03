import { describe, expect, it, vi } from 'vitest';
import type { LinksResponse, ShareLink } from '#lib/api/types.ts';
import { isRecentLink, loadRecentLinks, RECENT_LINK_PAGES, recentLinks } from './recent.ts';

/* The links listed after one's own password change: created in the last 30 days. */

const now = new Date('2026-12-02T12:00:00.000Z');
const DAY = 24 * 60 * 60 * 1000;
const ago = (ms: number) => new Date(now.getTime() - ms).toISOString();

const link = (id: number, createdAt: string): ShareLink => ({
	id,
	kind: 'share',
	state: 'active',
	item: null,
	createdBy: { id: 1, username: 'alex' },
	createdAt,
	expiresAt: null,
	disabledAt: null,
	hasPassword: false,
	maxDownloads: null,
	downloads: 0,
	maxFiles: null,
	maxFileBytes: null,
	filesReceived: 0,
	lastReceivedAt: null,
	optionsLocked: false
});

describe('isRecentLink', () => {
	it('keeps a link created exactly 30 days ago', () => {
		expect(isRecentLink(ago(30 * DAY), now)).toBe(true);
	});

	it('leaves out a link created one millisecond earlier', () => {
		expect(isRecentLink(ago(30 * DAY + 1), now)).toBe(false);
	});

	it('keeps one created now, and one dated after now (a clock ahead)', () => {
		expect(isRecentLink(ago(0), now)).toBe(true);
		expect(isRecentLink(ago(-DAY), now)).toBe(true);
	});

	it('keeps one whose date it cannot read', () => {
		expect(isRecentLink('not a date', now)).toBe(true);
	});

	it('filters a list in its order', () => {
		const list = [link(3, ago(DAY)), link(2, ago(31 * DAY)), link(1, ago(29 * DAY))];
		expect(recentLinks(list, now).map((l) => l.id)).toEqual([3, 1]);
	});
});

describe('loadRecentLinks', () => {
	it('reads the next page while every link of a page is recent', async () => {
		const pages: Record<string, LinksResponse> = {
			first: { links: [link(5, ago(DAY)), link(4, ago(2 * DAY))], cursor: '4' },
			'4': { links: [link(3, ago(3 * DAY)), link(2, ago(40 * DAY))], cursor: '2' },
			'2': { links: [link(1, ago(50 * DAY))], cursor: null }
		};
		const list = vi.fn((cursor?: string) => Promise.resolve(pages[cursor ?? 'first']));
		const answer = await loadRecentLinks(list, now);
		expect(answer.links.map((l) => l.id)).toEqual([5, 4, 3]);
		expect(answer.more).toBe(false);
		expect(list.mock.calls).toEqual([[undefined], ['4']]);
	});

	it('stops at the last page', async () => {
		const list = vi.fn(() => Promise.resolve({ links: [link(1, ago(DAY))], cursor: null }));
		const answer = await loadRecentLinks(list, now);
		expect(answer.links).toHaveLength(1);
		expect(answer.more).toBe(false);
		expect(list).toHaveBeenCalledTimes(1);
	});

	it('reads at most RECENT_LINK_PAGES pages', async () => {
		let n = 100;
		const list = vi.fn(() => Promise.resolve({ links: [link(n--, ago(DAY))], cursor: 'more' }));
		const answer = await loadRecentLinks(list, now);
		expect(answer.links).toHaveLength(RECENT_LINK_PAGES);
		expect(list).toHaveBeenCalledTimes(RECENT_LINK_PAGES);
		// It stopped with pages left: the person is told (#329).
		expect(answer.more).toBe(true);
	});

	it('does not say "more" when the last page it may read is the last page there is', async () => {
		let page = 0;
		const list = vi.fn(() => {
			page++;
			return Promise.resolve({
				links: [link(page, ago(DAY))],
				cursor: page === RECENT_LINK_PAGES ? null : 'more'
			});
		});
		const answer = await loadRecentLinks(list, now);
		expect(answer.links).toHaveLength(RECENT_LINK_PAGES);
		expect(answer.more).toBe(false);
	});
});
