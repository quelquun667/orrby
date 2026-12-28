import { goto } from '$app/navigation';
import { flushSync, mount, unmount } from 'svelte';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { api, ApiError } from '#lib/api/index.ts';
import AboutPage from '../../routes/(app)/admin/about/+page.svelte';

/*
 * Administration > About: the page shows what the server reports (version,
 * data folder, database schema), not fixed values; a failed read offers
 * "Retry"; a lost session goes to the sign-in page.
 */
let instance: object | null = null;

const rows = () =>
	[...document.querySelectorAll('dl > div')].map((row) => [
		row.querySelector('dt')?.textContent?.trim(),
		row.querySelector('dd')?.textContent?.trim()
	]);

function open() {
	instance = mount(AboutPage, { target: document.body });
	flushSync();
}

beforeEach(() => {
	vi.mocked(goto).mockClear();
	vi.mocked(goto).mockResolvedValue(undefined);
	// "Server time" (1.15) reads GET /admin/settings on its own: a server before
	// 1.15 answers without a zone, so the section stays out of these tests.
	vi.spyOn(api, 'adminSettings').mockResolvedValue({
		homeDiskForQuotaUsers: false,
		linkCreation: 'everyone',
		updateCheck: true,
		personalExport: true
	});
});

afterEach(() => {
	if (instance) void unmount(instance);
	instance = null;
	document.body.innerHTML = '';
	vi.restoreAllMocks();
});

describe('the About page', () => {
	it('shows a placeholder while loading, then the values the server reports', async () => {
		vi.spyOn(api, 'adminAbout').mockResolvedValue({
			version: 'v1.2.3',
			dataDir: '/srv/orrby-data',
			schemaVersion: 14
		});
		open();
		expect(document.querySelector('[aria-busy="true"]')).not.toBeNull();
		await vi.waitFor(() => expect(document.querySelector('dl')).not.toBeNull());
		expect(document.querySelector('[aria-busy="true"]')).toBeNull();
		const text = document.body.textContent ?? '';
		expect(text).not.toContain('0.1.0-dev');
		const values = rows().map(([, value]) => value);
		expect(values).toContain('v1.2.3');
		expect(values).toContain('/srv/orrby-data');
		expect(values).toContain('14');
		expect(rows()).toHaveLength(3);
	});

	it('says it could not read, and Retry reads again', async () => {
		const read = vi
			.spyOn(api, 'adminAbout')
			.mockRejectedValueOnce(new ApiError(500, 'internal', 'boom'))
			.mockResolvedValue({ version: 'abc1234', dataDir: '/data', schemaVersion: 14 });
		open();
		await vi.waitFor(() => expect(document.querySelector('[role="alert"]')).not.toBeNull());
		expect(document.querySelector('dl')).toBeNull();
		const retry = [...document.querySelectorAll('button')].find((b) => b.textContent?.trim());
		expect(retry).toBeDefined();
		retry!.click();
		flushSync();
		await vi.waitFor(() => expect(document.querySelector('dl')).not.toBeNull());
		expect(read).toHaveBeenCalledTimes(2);
		expect(rows().map(([, value]) => value)).toContain('abc1234');
		expect(document.querySelector('[role="alert"]')).toBeNull();
	});

	it('says on its own when the server time could not be read, and keeps the rows', async () => {
		vi.spyOn(api, 'adminAbout').mockResolvedValue({
			version: 'abc1234',
			dataDir: '/data',
			schemaVersion: 14
		});
		vi.spyOn(api, 'adminSettings').mockRejectedValue(new ApiError(500, 'internal', 'boom'));
		open();
		await vi.waitFor(() => expect(document.querySelector('dl')).not.toBeNull());
		await vi.waitFor(() => expect(document.querySelectorAll('[role="alert"]')).toHaveLength(1));
		expect(document.querySelector('#server-time [role="alert"]')).not.toBeNull();
		expect(rows().map(([, value]) => value)).toContain('abc1234');
	});

	it('goes to the sign-in page when the session is gone', async () => {
		vi.spyOn(api, 'adminAbout').mockRejectedValue(new ApiError(401, 'unauthenticated', 'no'));
		open();
		await vi.waitFor(() => expect(goto).toHaveBeenCalledWith('/login'));
		expect(document.querySelector('[role="alert"]')).toBeNull();
	});
});
