import { flushSync, mount, unmount } from 'svelte';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { createMockApi } from '#lib/api/mock.ts';
import type { Api, HistoryUsage } from '#lib/api/types.ts';
import { session } from '#lib/auth/session.svelte.ts';
import { SpacesStore, spaces } from '#lib/files/spaces.svelte.ts';
import { formatBytes, formatExactDate } from '#lib/i18n/format.ts';
import { getLocale } from '#lib/i18n/locale.ts';
import * as m from '#lib/paraglide/messages.js';
import { StoragePageStore } from '#lib/storage/page.svelte.ts';
import StoragePage from './StoragePage.svelte';

/*
 * The room the old versions take, on the Storage page (1.1.0, #9): shown
 * only with the History component added, as the API tells it to this person,
 * and never more than the API told.
 */
const size = (bytes: number) => formatBytes(bytes, getLocale());

let mounted: object[] = [];

afterEach(() => {
	for (const component of mounted) void unmount(component);
	mounted = [];
	document.body.innerHTML = '';
	spaces.list = [];
	session.addons = [];
	vi.restoreAllMocks();
});

const wait = async (ms = 30) => {
	await new Promise((resolve) => setTimeout(resolve, ms));
	flushSync();
};

async function mockApi(): Promise<Api> {
	let saved: string | null = null;
	const api = createMockApi({
		latencyMs: 0,
		now: () => Date.parse('2026-11-18T12:00:00Z'),
		preset: 'ready',
		demoCleanup: true,
		storage: { getItem: () => saved, setItem: (_k, value) => (saved = value) }
	});
	spaces.list = (await api.listSpaces()).spaces;
	return api;
}

const added = () => {
	session.addons = [{ id: 'history', state: 'added', menu: [] }];
};

async function show(api: Api) {
	const store = new StoragePageStore(api, new SpacesStore(api));
	mounted.push(
		mount(StoragePage, {
			target: document.body,
			props: { store, spaceId: undefined, onselectspace: vi.fn() }
		})
	);
	await wait();
	return store;
}

const section = () => document.querySelector<HTMLElement>('[data-history-usage]');
const text = (el: Element | null) => (el?.textContent ?? '').replace(/[ \t\r\n]+/g, ' ').trim();

/** The usage answer, for the personal space the page opens on. */
async function usageFor(api: Api, line: Partial<HistoryUsage['spaces'][number]>, extra = {}) {
	const own = (await api.storageReport()).space.id;
	return {
		spaces: [
			{
				spaceId: own,
				bytes: 4_000_000,
				versions: 3,
				floor: 1_700_000_000,
				capBytes: null,
				...line
			}
		],
		unquotedBytes: null,
		unquotedMaxBytes: null,
		...extra
	} satisfies HistoryUsage;
}

describe('the room of the old versions on the Storage page', () => {
	it('shows nothing, and asks nothing, without the History component', async () => {
		const api = await mockApi();
		const ask = vi.spyOn(api, 'historyUsage');
		await show(api);
		expect(section()).toBeNull();
		expect(ask).not.toHaveBeenCalled();
	});

	it('tells the room, the versions, the cap and the date it goes back to', async () => {
		const api = await mockApi();
		added();
		vi.spyOn(api, 'historyUsage').mockResolvedValue(
			await usageFor(api, { capBytes: 9_000_000 })
		);
		await show(api);
		const lines = [...section()!.querySelectorAll('p')].map(text);
		expect(lines).toEqual([
			m.stp_hist_used({ size: size(4_000_000), versions: m.stp_hist_versions({ count: 3 }) }),
			m.stp_hist_cap({ cap: size(9_000_000) }),
			m.stp_hist_floor({ date: formatExactDate(new Date(1_700_000_000_000), getLocale()) })
		]);
	});

	it('tells the bytes alone when the versions are not told (another person’s space, seen by an administrator)', async () => {
		const api = await mockApi();
		added();
		vi.spyOn(api, 'historyUsage').mockResolvedValue(
			await usageFor(api, { versions: null, floor: null })
		);
		await show(api);
		expect([...section()!.querySelectorAll('p')].map(text)).toEqual([
			m.stp_hist_bytes({ size: size(4_000_000) })
		]);
	});

	it('adds the total of the spaces without a quota, for the administrator who is told it', async () => {
		const api = await mockApi();
		added();
		vi.spyOn(api, 'historyUsage').mockResolvedValue(
			await usageFor(api, {}, { unquotedBytes: 6_000_000, unquotedMaxBytes: 50_000_000 })
		);
		await show(api);
		expect(text(section()!.querySelector('[data-history-shared]'))).toBe(
			m.stp_hist_shared({ size: size(6_000_000), max: size(50_000_000) })
		);
	});

	it('tells no total of the spaces without a quota to someone who is not told it', async () => {
		const api = await mockApi();
		added();
		vi.spyOn(api, 'historyUsage').mockResolvedValue(await usageFor(api, {}));
		await show(api);
		expect(section()).not.toBeNull();
		expect(section()!.querySelector('[data-history-shared]')).toBeNull();
	});

	it('shows nothing for a space the answer has no line for', async () => {
		const api = await mockApi();
		added();
		vi.spyOn(api, 'historyUsage').mockResolvedValue({
			spaces: [],
			unquotedBytes: null,
			unquotedMaxBytes: null
		});
		await show(api);
		expect(section()).toBeNull();
	});

	it('shows nothing, and the page stays whole, when the room cannot be told', async () => {
		const api = await mockApi();
		added();
		vi.spyOn(api, 'historyUsage').mockRejectedValue(new Error('network'));
		await show(api);
		expect(section()).toBeNull();
		expect(document.querySelector('[data-total]')).not.toBeNull();
	});

	it('shows the room the real mock tells to the account that is signed in', async () => {
		const api = await mockApi();
		added();
		const usage = await api.historyUsage();
		const own = (await api.storageReport()).space.id;
		const line = usage.spaces.find((s) => s.spaceId === own)!;
		await show(api);
		expect(text(section()!.querySelector('p'))).toContain(size(line.bytes));
	});
});
