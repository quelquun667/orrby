import { flushSync, mount, unmount } from 'svelte';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { goto } from '$app/navigation';
import { api, ApiError } from '#lib/api/index.ts';
import type { AdminOverview, OverviewEntry } from '#lib/api/types.ts';
import { session } from '#lib/auth/session.svelte.ts';
import { overwriteGetLocale } from '#lib/paraglide/runtime.js';
import OverviewPage from './+page.svelte';

vi.mock('$app/navigation', () => ({ goto: vi.fn(), beforeNavigate: vi.fn() }));
vi.mock('$app/paths', () => ({ resolve: (path: string) => path.replace('/(app)', '') }));

/*
 * Administration > Overview (#278), mounted for real over a fixed answer of
 * GET /admin/overview: the four cards, the links to the tab that sets each
 * thing, the people and groups switch, the empty and the unmeasured cases,
 * the error with its retry. The page saves nothing.
 */
const GB = 1024 ** 3;

const entry = (e: Partial<OverviewEntry> & Pick<OverviewEntry, 'kind' | 'id' | 'name'>) =>
	({ usedBytes: 0, limitBytes: null, state: 'ok', ...e }) as OverviewEntry;

function fixture(over: Partial<AdminOverview> = {}): AdminOverview {
	return {
		disk: {
			totalBytes: 2048 * GB,
			usedBytes: 612 * GB,
			freeBytes: 1400 * GB,
			growth30dBytes: 38 * GB
		},
		split: { personalBytes: 150 * GB, teamBytes: 460 * GB, versionsAndTrashBytes: 2 * GB },
		topUsers: [
			entry({
				kind: 'user',
				id: 3,
				name: 'sami',
				usedBytes: 47 * GB,
				limitBytes: 50 * GB,
				state: 'alert'
			}),
			entry({
				kind: 'user',
				id: 2,
				name: 'camille',
				usedBytes: 20 * GB,
				limitBytes: 50 * GB
			}),
			entry({ kind: 'user', id: 5, name: 'zoe', usedBytes: 5 * GB })
		],
		topGroups: [entry({ kind: 'group', id: 1, name: 'Graphisme', usedBytes: 60 * GB })],
		teamSpaces: [
			entry({
				kind: 'space',
				id: 7,
				name: 'Clients',
				usedBytes: 248 * GB,
				limitBytes: 400 * GB
			}),
			entry({ kind: 'space', id: 8, name: 'Commun', usedBytes: 31 * GB })
		],
		// The lines above, trash included; the split's team figure leaves the trash out.
		teamSpacesBytes: 279 * GB,
		watch: [
			entry({
				kind: 'user',
				id: 3,
				name: 'sami',
				usedBytes: 47 * GB,
				limitBytes: 50 * GB,
				state: 'alert'
			})
		],
		refused30d: { quota: 0, fileType: 0 },
		findings: [],
		...over
	};
}

let mounted: object[] = [];
const host = () => document.body;

async function settle() {
	for (let i = 0; i < 6; i++) {
		await Promise.resolve();
		flushSync();
		await new Promise((resolve) => setTimeout(resolve, 5));
	}
}

async function open(answer: AdminOverview | Error) {
	const spy = vi.spyOn(api.teams.overview, 'get');
	if (answer instanceof Error) spy.mockRejectedValue(answer);
	else spy.mockResolvedValue(answer);
	mounted.push(mount(OverviewPage, { target: host() }));
	await settle();
	return spy;
}

const hrefs = (root: ParentNode) =>
	[...root.querySelectorAll('a')].map((a) => a.getAttribute('href'));

beforeEach(() => {
	overwriteGetLocale(() => 'fr');
	vi.mocked(goto).mockClear();
});

afterEach(() => {
	for (const instance of mounted) void unmount(instance);
	mounted = [];
	vi.restoreAllMocks();
	document.body.innerHTML = '';
});

describe('the overview page', () => {
	it('shows the disk, the split and the growth', async () => {
		await open(fixture());
		const disk = host().querySelector('[data-card="disk"]')!;
		expect(disk.querySelector('[data-testid="disk-used"]')!.textContent).toContain('612');
		expect(disk.textContent).toContain('2');
		expect(disk.querySelector('[data-testid="growth"]')!.textContent).toContain('38');
		expect(
			[...disk.querySelectorAll('[data-part]')].map((p) => p.getAttribute('data-part'))
		).toEqual(['personal', 'team', 'other']);
		expect(disk.querySelector('[data-testid="disk-unknown"]')).toBeNull();
	});

	it('writes the shares of the split with the decimal sign of the language (#298)', async () => {
		await open(fixture());
		const part = (id: string) =>
			host().querySelector(`[data-card="disk"] [data-part="${id}"]`)!.textContent!;
		expect(part('personal')).toContain('24,5');
		expect(part('team')).toContain('75,2');
		expect(part('other')).toContain('0,3');
		expect(host().querySelector('[data-card="disk"]')!.textContent).not.toMatch(/\d\.\d %/);
	});

	it('hides the growth until the server has the history, and says when the disk is not measured', async () => {
		await open(
			fixture({
				disk: { totalBytes: 0, usedBytes: 612 * GB, freeBytes: 0, growth30dBytes: null }
			})
		);
		const disk = host().querySelector('[data-card="disk"]')!;
		expect(disk.querySelector('[data-testid="growth"]')).toBeNull();
		expect(disk.querySelector('[data-testid="disk-unknown"]')).not.toBeNull();
		expect(disk.querySelectorAll('[data-part]')).toHaveLength(3);
	});

	it('ranks the people, and switches to the groups', async () => {
		await open(fixture());
		const top = host().querySelector('[data-card="top"]')!;
		const names = () =>
			[...top.querySelectorAll('li[data-entry] a')].map((a) => a.textContent?.trim());
		expect(names()).toEqual(['sami', 'camille', 'zoe']);
		const rows = [...top.querySelectorAll('li[data-entry]')];
		expect(rows[0].getAttribute('data-state')).toBe('alert');
		expect(rows[0].textContent).toContain('Presque plein, 94 %');
		expect(rows[1].textContent).toContain('40 % du quota');
		expect(rows[2].textContent).toContain('sans quota');

		const [people, groups] = [...top.querySelectorAll('button')];
		expect(people.getAttribute('aria-pressed')).toBe('true');
		groups.click();
		flushSync();
		expect(groups.getAttribute('aria-pressed')).toBe('true');
		expect(names()).toEqual(['Graphisme']);
		expect(hrefs(top)).toContain('/admin/groups');
	});

	it('links each line to the tab that sets it', async () => {
		await open(fixture());
		const top = host().querySelector('[data-card="top"]')!;
		expect(hrefs(top)).toEqual([
			'/admin/users',
			'/admin/users',
			'/admin/users',
			'/admin/users'
		]);
		const spaces = host().querySelector('[data-card="spaces"]')!;
		expect(new Set(hrefs(spaces))).toEqual(new Set(['/admin/spaces']));
		const watch = host().querySelector('[data-card="watch"]')!;
		expect(hrefs(watch)).toEqual(['/admin/users', '/admin/quotas']);
	});

	it('watches the quotas past their threshold', async () => {
		await open(fixture());
		const tile = host().querySelector('[data-card="watch"] [data-watch]')!;
		expect(tile.getAttribute('data-state')).toBe('alert');
		expect(tile.textContent).toContain('sami est à 94 % de son quota');
		expect(tile.textContent).toContain('47');
		expect(host().querySelector('[data-testid="watch-empty"]')).toBeNull();
	});

	it('words a full quota and one that is over', async () => {
		await open(
			fixture({
				watch: [
					entry({
						kind: 'space',
						id: 7,
						name: 'Clients',
						usedBytes: 400 * GB,
						limitBytes: 400 * GB,
						state: 'full'
					}),
					entry({
						kind: 'user',
						id: 4,
						name: 'inès',
						usedBytes: 60 * GB,
						limitBytes: 50 * GB,
						state: 'over'
					})
				]
			})
		);
		const tiles = [...host().querySelectorAll('[data-card="watch"] [data-watch]')];
		expect(tiles[0].textContent).toContain('Clients a atteint son quota');
		expect(tiles[1].textContent).toContain('inès a dépassé son quota');
		expect(tiles[0].querySelector('a')!.getAttribute('href')).toBe('/admin/spaces');
	});

	it('lists the alerts of the storage checkup, problems first, linking to Storage', async () => {
		await open(
			fixture({
				watch: [],
				findings: [
					{
						id: 'disk.free',
						status: 'warning',
						reason: 'low',
						params: {
							freeBytes: 5 * GB,
							totalBytes: 100 * GB,
							freePercent: 5,
							path: '/data',
							backend: 'local',
							lowBytes: 10 * GB,
							veryLowBytes: 2 * GB
						}
					},
					{
						id: 'data.writable',
						status: 'problem',
						reason: 'not_writable',
						params: { path: '/data', error: 'EACCES' }
					}
				]
			})
		);
		const tiles = [...host().querySelectorAll('[data-card="watch"] [data-finding]')];
		expect(tiles.map((t) => t.getAttribute('data-status'))).toEqual(['problem', 'warning']);
		expect(tiles[0].querySelector('a')!.getAttribute('href')).toBe('/admin/storage');
		expect(host().querySelector('[data-testid="watch-empty"]')).toBeNull();
	});

	it('says nothing is wrong when nothing is', async () => {
		await open(fixture({ watch: [] }));
		expect(host().querySelector('[data-testid="watch-empty"]')!.textContent).toContain(
			'Rien à surveiller'
		);
	});

	it('shows the refused uploads only once they are counted', async () => {
		await open(fixture());
		expect(host().querySelector('[data-testid="watch-refused"]')).toBeNull();
		await unmount(mounted.pop()!);
		vi.restoreAllMocks();
		await open(fixture({ refused30d: { quota: 3, fileType: 4 } }));
		const tile = host().querySelector('[data-testid="watch-refused"]')!;
		expect(tile.textContent).toContain('7 envois refusés ces 30 jours');
		expect(tile.textContent).toContain('Par un quota : 3');
	});

	it('shows the team spaces with their quota, and an empty list', async () => {
		await open(fixture());
		const rows = [...host().querySelectorAll('[data-card="spaces"] [data-space]')];
		expect(rows.map((r) => r.getAttribute('data-space'))).toEqual(['7', '8']);
		expect(rows[0].textContent).toContain('62 %');
		expect(rows[1].textContent).toContain('sans quota');
		// The total is what the lines add up to, trash included, not the split's team figure (#298).
		const total = host().querySelector('[data-card="spaces"] > div span')!.textContent!;
		expect(total).toContain('279');
		expect(total).not.toContain('460');
		await unmount(mounted.pop()!);
		vi.restoreAllMocks();
		await open(fixture({ teamSpaces: [] }));
		expect(host().querySelector('[data-testid="spaces-empty"]')).not.toBeNull();
	});

	it('answers an error with a retry that asks again', async () => {
		const spy = await open(new ApiError(500, 'internal', 'boom'));
		expect(host().querySelector('[role="alert"]')!.textContent).toContain('ne se charge pas');
		spy.mockResolvedValue(fixture());
		const retry = [...host().querySelectorAll('button')].find(
			(b) => b.textContent?.trim() === 'Réessayer'
		);
		expect(retry).toBeDefined();
		retry!.click();
		await settle();
		expect(host().querySelector('[data-card="disk"]')).not.toBeNull();
		expect(spy).toHaveBeenCalledTimes(2);
	});

	it('goes back to the sign-in page when the session ended', async () => {
		const expire = vi.spyOn(session, 'expire').mockImplementation(() => {});
		await open(new ApiError(401, 'unauthenticated', 'no'));
		expect(expire).toHaveBeenCalled();
		expect(goto).toHaveBeenCalledWith('/login');
	});

	it('saves nothing: it only reads', async () => {
		const spy = await open(fixture());
		expect(spy).toHaveBeenCalledTimes(1);
		expect(host().querySelector('form, input, [role="alertdialog"]')).toBeNull();
	});
});
