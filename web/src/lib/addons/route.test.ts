import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { api, ApiError } from '#lib/api/index.ts';
import type { AddedAddon, MeResponse } from '#lib/api/types.ts';
import { session } from '#lib/auth/session.svelte.ts';
import { load } from '../../routes/(app)/a/[id]/[...rest]/+page.ts';
import { useFrontends } from './registry.ts';

/*
 * `/a/<id>`: the screens of a component open only while it is added. The
 * list is read again at each opening, so a component removed since (from
 * another tab or device) shows the 404 page at once.
 */
const Screen = (() => {}) as never;
let restore: (() => void) | null = null;
let served: AddedAddon[] = [];

const sampleAdded: AddedAddon = { id: 'sample', state: 'added', menu: [] };

function open(id: string, rest?: string) {
	return load({ params: { id, rest }, parent: async () => ({}) } as never);
}

beforeEach(() => {
	restore = useFrontends([
		{ id: 'sample', screen: async () => ({ default: Screen }), menuLabels: {} }
	]);
	served = [sampleAdded];
	vi.spyOn(api, 'me').mockImplementation(
		async () => ({ user: { id: 1 }, addons: served }) as unknown as MeResponse
	);
	session.addons = [];
});

afterEach(() => {
	restore?.();
	vi.restoreAllMocks();
	session.addons = [];
});

describe('the lazy route /a/<id>', () => {
	it('loads the screens of an added component, with what follows the id', async () => {
		const data = await open('sample', 'inbox/3');
		expect(data).toEqual({ screen: Screen, rest: 'inbox/3' });
	});

	it('shows the 404 page once the component is removed, even when the list was cached', async () => {
		await open('sample');
		expect(session.addons).toEqual([sampleAdded]);
		served = [];
		await expect(open('sample')).rejects.toMatchObject({ status: 404 });
	});

	it('is the 404 page for a component that was never added, or the web app has no screens for', async () => {
		served = [];
		await expect(open('sample')).rejects.toMatchObject({ status: 404 });
		served = [{ id: 'other', state: 'added', menu: [] }];
		await expect(open('other')).rejects.toMatchObject({ status: 404 });
	});

	it('says unavailable (503) for a component in error', async () => {
		served = [{ ...sampleAdded, state: 'error' }];
		await expect(open('sample')).rejects.toMatchObject({ status: 503 });
	});

	it('still works from what is known when the list cannot be read again', async () => {
		session.addons = [sampleAdded];
		vi.spyOn(api, 'me').mockRejectedValue(new Error('offline'));
		expect(await open('sample')).toMatchObject({ rest: '' });
	});
});

describe('/a/<id> once the session has ended (review of #120)', () => {
	it('sends to the sign-in page, then back to the same page, rather than to the 404 page', async () => {
		const before = session.setupDone;
		session.setupDone = true;
		vi.spyOn(api, 'me').mockRejectedValue(
			new ApiError(401, 'unauthenticated', 'Sign in first')
		);
		try {
			await expect(
				load({
					params: { id: 'sample', rest: 'inbox' },
					parent: async () => ({}),
					url: new URL('http://orrby.test/a/sample/inbox?tag=x')
				} as never)
			).rejects.toMatchObject({
				status: 307,
				location: `/login?next=${encodeURIComponent('/a/sample/inbox?tag=x')}`
			});
		} finally {
			session.setupDone = before;
		}
	});
});
