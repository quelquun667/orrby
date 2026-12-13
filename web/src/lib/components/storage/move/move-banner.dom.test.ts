import { flushSync, mount, unmount } from 'svelte';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { api } from '#lib/api/index.ts';
import { session } from '#lib/auth/session.svelte.ts';
import * as m from '#lib/paraglide/messages.js';
import MoveBanner from './MoveBanner.svelte';
import { move, old, settle } from './move-fixtures.ts';

/*
 * The band of the pages: a copy running, or the old storage kept for over
 * a month. Only administrators see it, and only they ask the server.
 */
let mounted: object[] = [];
afterEach(() => {
	for (const component of mounted) void unmount(component);
	mounted = [];
	document.body.innerHTML = '';
	session.user = null;
	vi.restoreAllMocks();
});

function show(
	isAdmin: boolean,
	answer: { move: ReturnType<typeof move> | null; old: ReturnType<typeof old> | null }
) {
	session.user = { id: 1, username: 'alex', isAdmin } as never;
	const read = vi.spyOn(api, 'storageMove').mockResolvedValue(answer);
	mounted.push(mount(MoveBanner, { target: document.body }));
	flushSync();
	return read;
}

const band = () => document.querySelector('[data-slot="move-banner"]');

describe('admins only', () => {
	it('shows nothing to a person who is not an administrator, and asks nothing', async () => {
		const read = show(false, { move: move(), old: null });
		await settle();
		expect(read).not.toHaveBeenCalled();
		expect(band()).toBeNull();
	});

	it('says the copy to an administrator, with a link to the page', async () => {
		show(true, { move: move(), old: null });
		await settle();
		expect(band()?.textContent).toMatch(/Storage change in progress: 31\sGB \/ 112\sGB\./);
		expect(band()?.querySelector('a')?.getAttribute('href')).toBe('/(app)/admin/storage');
	});
});

describe('the old storage', () => {
	it('is said once it has been kept for over 30 days', async () => {
		show(true, { move: null, old: old({ remind: true }) });
		await settle();
		expect(band()?.textContent).toContain(m.move_banner_old());
	});

	it('is not said before', async () => {
		show(true, { move: null, old: old() });
		await settle();
		expect(band()).toBeNull();
	});

	it('stays away when the server does not know the move', async () => {
		session.user = { id: 1, username: 'alex', isAdmin: true } as never;
		vi.spyOn(api, 'storageMove').mockRejectedValue(new Error('404'));
		mounted.push(mount(MoveBanner, { target: document.body }));
		await settle();
		expect(band()).toBeNull();
	});
});
