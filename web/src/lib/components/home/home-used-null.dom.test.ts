import { flushSync, mount, unmount } from 'svelte';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { api } from '#lib/api/index.ts';
import type { HomeResponse } from '#lib/api/types.ts';
import { formatBytes } from '#lib/i18n/format.ts';
import { getLocale } from '#lib/i18n/locale.ts';
import HomePage from './HomePage.svelte';

/*
 * A team space the caller reaches only in part comes with `usedBytes: null`
 * (the total is not known, or would count what they cannot browse): the home
 * page names it and shows no figure for it, and the others keep theirs.
 */
const GB = 1024 ** 3;
const size = (bytes: number) => formatBytes(bytes, getLocale());

function home(): HomeResponse {
	return {
		audience: 'team',
		usage: { categories: [], usedBytes: 0, quotaBytes: null },
		disk: null,
		spaces: [
			{ id: 1, name: 'Secret-ish team', kind: 'shared', usedBytes: null },
			{ id: 2, name: 'Plain team', kind: 'shared', usedBytes: 5 * GB }
		],
		recent: []
	};
}

let mounted: object[] = [];

afterEach(() => {
	for (const component of mounted) void unmount(component);
	mounted = [];
	document.body.innerHTML = '';
	vi.restoreAllMocks();
});

async function show(data: HomeResponse): Promise<void> {
	vi.spyOn(api, 'home').mockResolvedValue(data);
	mounted.push(mount(HomePage, { target: document.body }));
	for (let i = 0; i < 5; i++) {
		await new Promise((resolve) => setTimeout(resolve, 10));
		flushSync();
	}
}

const rowOf = (name: string): HTMLElement | null =>
	[...document.querySelectorAll<HTMLElement>('.stack-row')].find((row) =>
		row.textContent?.includes(name)
	) ?? null;

describe('home page, a team space without a figure', () => {
	it('lists it with a dash and no size, and keeps the figure of the others', async () => {
		await show(home());
		const unknown = rowOf('Secret-ish team');
		expect(unknown).not.toBeNull();
		expect(unknown?.textContent).toContain('—');
		expect(unknown?.textContent).not.toMatch(/\d/);
		expect(rowOf('Plain team')?.textContent).toContain(size(5 * GB));
	});

	it('counts it for nothing in the total of the team spaces', async () => {
		await show(home());
		expect(document.body.textContent).toContain(size(5 * GB));
		expect(rowOf('Plain team')?.textContent).toContain('100');
	});

	it('is not taken for an empty home when it is the only space', async () => {
		const data = home();
		data.spaces = [data.spaces[0]!];
		await show(data);
		expect(rowOf('Secret-ish team')).not.toBeNull();
	});
});
