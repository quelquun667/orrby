import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { api, ApiError } from '#lib/api/index.ts';
import type { AddedAddon, User } from '#lib/api/types.ts';
import { badges } from '#lib/addons/badges.svelte.ts';
import { session } from './session.svelte.ts';

/*
 * The reads of GET /auth/me can overlap (two saves in a row on the Components
 * page, a forced load while a refresh runs) and their answers can arrive in
 * any order. Only the last read asked for may apply.
 */
const user = { id: 'u1', username: 'alex', role: 'admin' } as unknown as User;
const added = (...ids: string[]) => ids.map((id) => ({ id })) as unknown as AddedAddon[];

/** A call of `me` that stays open until the test answers it. */
function held() {
	const calls: Array<{ ok: (addons: AddedAddon[]) => void; fail: (error: unknown) => void }> = [];
	vi.spyOn(api, 'me').mockImplementation(
		() =>
			new Promise((resolve, reject) => {
				calls.push({
					ok: (addons) => resolve({ user, addons } as never),
					fail: reject
				});
			})
	);
	return calls;
}

const ids = () => session.addons.map((a) => a.id);

beforeEach(() => {
	session.expire();
	session.user = user;
	session.setupDone = true;
});

afterEach(() => {
	vi.restoreAllMocks();
});

describe('overlapping reads of the session', () => {
	it('a refresh answered late does not overwrite a newer one', async () => {
		const calls = held();
		const first = session.refreshAddons();
		const second = session.refreshAddons();
		expect(calls).toHaveLength(2);
		// The newer read answers first, the older one afterwards.
		calls[1].ok(added('notes', 'calendar'));
		expect(await second).toBe(true);
		calls[0].ok(added('notes'));
		expect(await first).toBe(true);
		expect(ids()).toEqual(['notes', 'calendar']);
	});

	it('in the natural order, the last one asked for is what stays', async () => {
		const calls = held();
		const first = session.refreshAddons();
		const second = session.refreshAddons();
		calls[0].ok(added('notes'));
		// The older read has been replaced: it applies nothing, and waits for the newer one.
		await Promise.resolve();
		expect(ids()).toEqual([]);
		calls[1].ok(added('notes', 'calendar'));
		expect(await Promise.all([first, second])).toEqual([true, true]);
		expect(ids()).toEqual(['notes', 'calendar']);
	});

	it('an older failure arriving late does not undo a newer answer', async () => {
		const calls = held();
		const first = session.refreshAddons();
		const second = session.refreshAddons();
		calls[1].ok(added('notes'));
		await second;
		calls[0].fail(new ApiError(401, 'unauthenticated', 'gone'));
		await first;
		expect(session.user).not.toBeNull();
		expect(ids()).toEqual(['notes']);
	});

	it('a forced load answered before an older refresh keeps its own answer', async () => {
		vi.spyOn(api, 'setupStatus').mockResolvedValue({ done: true } as never);
		const calls = held();
		const refresh = session.refreshAddons();
		const load = session.load(true);
		await vi.waitFor(() => expect(calls).toHaveLength(2));
		calls[1].ok(added('notes', 'calendar'));
		await load;
		calls[0].ok(added('notes'));
		await refresh;
		expect(ids()).toEqual(['notes', 'calendar']);
	});

	it('a read in flight when the session ends does not bring it back', async () => {
		const calls = held();
		const read = session.refreshAddons();
		session.expire();
		calls[0].ok(added('notes'));
		expect(await read).toBe(false);
		expect(session.user).toBeNull();
		expect(ids()).toEqual([]);
	});
});

describe('the counts of the sidebar belong to the account', () => {
	it('are forgotten when the session ends, by a 401 or by signing out', async () => {
		badges.counts['reminders'] = 4;
		session.expire();
		expect(badges.counts).toEqual({});
		badges.counts['reminders'] = 4;
		vi.spyOn(api, 'logout').mockResolvedValue(undefined as never);
		await session.logout();
		expect(badges.counts).toEqual({});
	});
});

describe('the shared read of the menu (#78)', () => {
	it('gives the calls that cross the read in flight, inside the gap and past it', async () => {
		const calls = held();
		const first = session.refreshAddonsShared(0);
		// Inside the gap: the read in flight, not null (nothing read).
		const crossing = session.refreshAddonsShared(5_000);
		// Past the gap (a read slower than the gap): the same read, no second one.
		const late = session.refreshAddonsShared(0);
		expect(calls).toHaveLength(1);
		expect(crossing).toBe(first);
		expect(late).toBe(first);
		calls[0].ok(added('notes'));
		expect(await crossing).toBe(true);
		// Once it has answered, a call past the gap reads again.
		const next = session.refreshAddonsShared(0);
		expect(calls).toHaveLength(2);
		calls[1].ok(added('notes', 'calendar'));
		expect(await next).toBe(true);
		expect(ids()).toEqual(['notes', 'calendar']);
	});
});
