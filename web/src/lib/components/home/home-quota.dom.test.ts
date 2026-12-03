import { flushSync, mount, unmount } from 'svelte';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { api } from '#lib/api/index.ts';
import type { HomeResponse } from '#lib/api/types.ts';
import { formatBytes } from '#lib/i18n/format.ts';
import { getLocale } from '#lib/i18n/locale.ts';
import * as m from '#lib/paraglide/messages.js';
import HomePage from './HomePage.svelte';

/*
 * What the home page tells an account with a quota: its quota, never the
 * server's disk (the server only sends `disk` when an admin turned the
 * setting on, and then it is one small line).
 */
const GB = 1024 ** 3;
const size = (bytes: number) => formatBytes(bytes, getLocale());

function home(over: Partial<HomeResponse>): HomeResponse {
	return {
		audience: 'personal',
		usage: {
			categories: [{ category: 'image', bytes: 2 * GB, files: 3 }],
			usedBytes: 2 * GB,
			quotaBytes: 10 * GB
		},
		disk: null,
		spaces: [],
		recent: [],
		...over
	};
}

let mounted: object[] = [];

afterEach(() => {
	for (const component of mounted) void unmount(component);
	mounted = [];
	document.body.innerHTML = '';
	vi.restoreAllMocks();
});

async function show(data: HomeResponse): Promise<string> {
	vi.spyOn(api, 'home').mockResolvedValue(data);
	mounted.push(mount(HomePage, { target: document.body }));
	for (let i = 0; i < 5; i++) {
		await new Promise((resolve) => setTimeout(resolve, 10));
		flushSync();
	}
	return document.body.textContent ?? '';
}

describe('home page of an account with a quota', () => {
	it('shows the quota and nothing about the server when the disk is not sent', async () => {
		const text = await show(home({}));
		expect(text).toContain(m.home_tag_quota({ total: size(10 * GB) }));
		expect(text).not.toContain(m.home_server_free({ size: '' }).trim());
		expect(text).not.toContain(m.home_tag_disk({ total: '', percent: '' }).trim());
	});

	it('adds one small line with the free space of the server when the disk is sent (setting on)', async () => {
		const text = await show(home({ disk: { totalBytes: 100 * GB, freeBytes: 40 * GB } }));
		expect(text).toContain(m.home_server_free({ size: size(40 * GB) }));
		// The box stays the quota's: no disk tag next to it.
		expect(text).toContain(m.home_tag_quota({ total: size(10 * GB) }));
		expect(text).not.toContain(size(100 * GB));
	});

	it('has no such line for an account without a quota (its box is the disk)', async () => {
		const text = await show(
			home({
				usage: { categories: [], usedBytes: 2 * GB, quotaBytes: null },
				disk: { totalBytes: 100 * GB, freeBytes: 40 * GB }
			})
		);
		expect(text).not.toContain(m.home_server_free({ size: size(40 * GB) }));
		expect(text).toContain(size(100 * GB));
	});

	it('on a team install, a quota account with no disk is not told "S3 storage"', async () => {
		const text = await show(
			home({
				audience: 'team',
				spaces: [{ id: 1, name: 'Design', kind: 'shared', usedBytes: 2 * GB } as never]
			})
		);
		expect(text).toContain(m.home_tag_quota({ total: size(10 * GB) }));
		expect(text).not.toContain(m.home_tag_s3());
	});
});
