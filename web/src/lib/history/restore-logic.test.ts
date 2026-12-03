import { describe, expect, it, vi } from 'vitest';
import type { RestorePlan } from './contract.ts';
import { deleteNote, countForTrash } from './delete-note.ts';
import {
	applyRestore,
	changesAnything,
	isEmptyPlan,
	planLines,
	undoInstant,
	undoRestore
} from './restore.ts';
import { restoreVersionOf } from './versions.ts';
import { historyAvailability, historyAdded, versionsAvailable } from './availability.ts';
import { historyErrorMessage } from './errors.ts';
import { ApiError } from '#lib/api/client.ts';
import * as m from '#lib/paraglide/messages.js';

const plan = (over: Partial<RestorePlan> = {}): RestorePlan => ({
	restored: 0,
	changed: 0,
	moved: 0,
	trashed: 0,
	broughtBack: 0,
	skipped: [],
	fingerprint: 'fp',
	...over
});

describe('the counts of a dry run', () => {
	it('lists only the counts that are not zero, in the order of the confirmation', () => {
		const lines = planLines(
			plan({
				restored: 12,
				changed: 3,
				trashed: 5,
				skipped: [{ id: 'a', name: 'a', reason: 'content_gone' }]
			})
		);
		expect(lines).toEqual([
			{ key: 'restored', count: 12 },
			{ key: 'changed', count: 3 },
			{ key: 'trashed', count: 5 },
			{ key: 'skipped', count: 1 }
		]);
	});

	it('tells an empty plan from one that only skips', () => {
		expect(isEmptyPlan(plan())).toBe(true);
		const skipsOnly = plan({ skipped: [{ id: 'a', name: 'a', reason: 'no_access' }] });
		expect(isEmptyPlan(skipsOnly)).toBe(false);
		expect(changesAnything(skipsOnly)).toBe(false);
		expect(changesAnything(plan({ moved: 1 }))).toBe(true);
	});
});

describe('applying a restore and undoing it', () => {
	it('sends the real request with the fingerprint of the plan, and reads the undo from `undo` and `at`', async () => {
		const restoreToDate = vi.fn(async () => ({
			plan: plan({ changed: 1 }),
			at: 500,
			done: 1,
			remaining: 0,
			undo: { nodeId: 'parent' }
		}));
		const result = await applyRestore(
			{ restoreToDate },
			{ nodeId: 'n1' },
			100,
			plan({ changed: 1, fingerprint: 'fp-9' })
		);
		expect(restoreToDate).toHaveBeenCalledWith({
			nodeId: 'n1',
			at: 100,
			dryRun: false,
			expect: 'fp-9'
		});
		expect(result).toEqual({ undoAt: 499, undoTarget: { nodeId: 'parent' }, remaining: 0 });
	});

	it('offers no undo when the server names none, and passes on what is left', async () => {
		const restoreToDate = vi.fn(async () => ({
			plan: plan({ changed: 3 }),
			at: 500,
			done: 1,
			remaining: 2
		}));
		const result = await applyRestore({ restoreToDate }, { spaceId: 4 }, 100, plan());
		expect(result).toEqual({ undoAt: null, undoTarget: null, remaining: 2 });
	});

	it('says too many restores or counts run at once', () => {
		expect(historyErrorMessage(new ApiError(429, 'rate_limited', 'busy'))).toBe(
			m.history_err_rate_limited()
		);
	});

	it('says another restore of the space is running', () => {
		expect(historyErrorMessage(new ApiError(409, 'restore_busy', 'busy'))).toBe(
			m.history_err_busy()
		);
	});

	it('offers no undo when the answer has no instant, or none before it', () => {
		expect(undoInstant(undefined)).toBeNull();
		expect(undoInstant(null)).toBeNull();
		expect(undoInstant(1)).toBeNull();
		expect(undoInstant(2)).toBe(1);
	});

	it('undoes with a rehearsal at the instant before, then the real request with its fingerprint', async () => {
		const restoreToDate = vi.fn(async (request: { dryRun: boolean }) => ({
			plan: plan({ changed: 1, fingerprint: 'fp-undo' }),
			...(request.dryRun ? {} : { at: 700 })
		}));
		await undoRestore({ restoreToDate }, { nodeId: 'n1' }, 499);
		expect(restoreToDate.mock.calls.map((call) => call[0])).toEqual([
			{ nodeId: 'n1', at: 499, dryRun: true },
			{ nodeId: 'n1', at: 499, dryRun: false, expect: 'fp-undo' }
		]);
	});

	it('does not send an undo that would change nothing', async () => {
		const restoreToDate = vi.fn(async () => ({ plan: plan() }));
		await undoRestore({ restoreToDate }, { nodeId: 'n1' }, 499);
		expect(restoreToDate).toHaveBeenCalledTimes(1);
	});

	it('restores a version and gives the instant before the change as its undo', async () => {
		const restoreVersion = vi.fn(async () => ({ node: {} as never, at: 800 }));
		const historyVersions = vi.fn(async () => ({ floor: 0, versions: [] }));
		const version = {
			id: 'opaque',
			at: 1,
			until: null,
			size: 1,
			sha256: null,
			by: null,
			current: false,
			available: true
		};
		const result = await restoreVersionOf(
			{ restoreVersion, historyVersions, restoreToDate: vi.fn() },
			'f1',
			version
		);
		expect(restoreVersion).toHaveBeenCalledWith('f1', 'opaque');
		expect(result.undoAt).toBe(799);
		restoreVersion.mockResolvedValueOnce({ node: {} as never, at: null as never });
		expect(
			(
				await restoreVersionOf(
					{ restoreVersion, historyVersions, restoreToDate: vi.fn() },
					'f1',
					version
				)
			).undoAt
		).toBeNull();
	});
});

describe('the texts of the delete-forever confirmation', () => {
	it('says the old versions go too, with their number and size when there are some', () => {
		expect(deleteNote(null)).toBe(m.addon_history_delete_versions({ items: 2 }));
		expect(deleteNote({ versions: 0, bytes: 0 })).toBe('');
		const text = deleteNote({ versions: 3, bytes: 3 * 1024 * 1024 });
		expect(text).toContain('3');
		expect(text).toContain('3');
		expect(text).toMatch(/MB|Mo/);
	});

	it('uses the singular for one item and one version', () => {
		const one = { versions: 1, bytes: 1024 * 1024 };
		expect(deleteNote(null, 1)).not.toBe(deleteNote(null, 2));
		expect(deleteNote(one, 1)).not.toBe(deleteNote(one, 2));
		expect(deleteNote(null, 1)).toMatch(/this item|cet élément/);
		expect(deleteNote(one, 1)).toMatch(/this item|cet élément/);
		expect(deleteNote(one, 1)).toMatch(/1 version\b/);
		expect(deleteNote(one, 1)).not.toMatch(/these items|ces éléments|\d versions/);
		expect(deleteNote({ versions: 3, bytes: 1 }, 2)).toMatch(/these items|ces éléments/);
	});

	it('counts what the trash holds in chunks of 1,000 and skips mounted spaces', async () => {
		const items = Array.from({ length: 2500 }, (_, i) => ({
			id: `n${i}`,
			spaceKind: i === 0 ? 'mounted' : 'shared'
		}));
		const historyCount = vi.fn(async (ids: string[]) => ({ versions: ids.length, bytes: 10 }));
		const historyCountTrash = vi.fn();
		const total = await countForTrash({ historyCount, historyCountTrash }, items as never);
		expect(historyCount).toHaveBeenCalledTimes(3);
		expect(historyCount.mock.calls[0][0]).toHaveLength(1000);
		expect(historyCount.mock.calls[0][0]).not.toContain('n0');
		expect(total).toEqual({ versions: 2499, bytes: 30 });
		expect(historyCountTrash).not.toHaveBeenCalled();
	});

	it('counts the whole trash with { trash: true }, not the page that is loaded', async () => {
		const historyCount = vi.fn();
		const historyCountTrash = vi.fn(async () => ({ versions: 7, bytes: 70 }));
		expect(await countForTrash({ historyCount, historyCountTrash }, 'all')).toEqual({
			versions: 7,
			bytes: 70
		});
		expect(historyCount).not.toHaveBeenCalled();
	});

	it('never words a count as a total: it is what the person sees ("at least")', () => {
		const text = deleteNote({ versions: 3, bytes: 3 * 1024 * 1024 });
		expect(text).toMatch(/au moins|at least/);
	});

	it('gives null, so the generic sentence stays, when the count fails', async () => {
		const historyCount = vi.fn(async () => {
			throw new Error('down');
		});
		const historyCountTrash = vi.fn(async () => {
			throw new Error('down');
		});
		expect(
			await countForTrash({ historyCount, historyCountTrash }, [
				{ id: 'a', spaceKind: 'shared' }
			] as never)
		).toBeNull();
		expect(await countForTrash({ historyCount, historyCountTrash }, 'all')).toBeNull();
	});
});

describe('when the clock shows', () => {
	const added = [{ id: 'history', state: 'added' as const, menu: [] }];
	const managed = { kind: 'personal' as const, history: true };
	const place = { collection: null, space: managed, ready: true };

	it('shows with the component, in a managed space that the history records', () => {
		expect(historyAvailability(added, place)).toBe('ready');
		expect(historyAdded(added)).toBe(true);
	});

	it('is hidden in a managed space that the history does not record (Space.history false)', () => {
		expect(
			historyAvailability(added, { ...place, space: { kind: 'shared', history: false } })
		).toBe('hidden');
		expect(versionsAvailable(added, { kind: 'shared', history: false })).toBe(false);
		expect(versionsAvailable(added, managed)).toBe(true);
		expect(versionsAvailable(added, undefined)).toBe(false);
	});

	it('is hidden without the component, in an error, in a collection or before the folder loads', () => {
		expect(historyAvailability([], place)).toBe('hidden');
		expect(historyAvailability([{ ...added[0], state: 'error' as const }], place)).toBe(
			'hidden'
		);
		expect(historyAvailability(added, { ...place, collection: 'recent' })).toBe('hidden');
		expect(historyAvailability(added, { ...place, ready: false })).toBe('hidden');
	});

	it('is greyed out, with the reason, in a mounted space', () => {
		expect(
			historyAvailability(added, { ...place, space: { kind: 'mounted', history: false } })
		).toBe('unavailable');
		expect(
			historyAvailability([], { ...place, space: { kind: 'mounted', history: false } })
		).toBe('hidden');
	});
});

describe('the messages of the failures', () => {
	const error = (status: number, code: string, floor?: number) =>
		new ApiError(status, code as never, 'x', floor === undefined ? {} : { floor });

	it('has its own words for each failure of the contract', () => {
		expect(historyErrorMessage(error(409, 'history_unavailable'))).toBe(
			m.history_err_unavailable()
		);
		expect(historyErrorMessage(error(410, 'version_gone'))).toBe(m.history_err_version_gone());
		expect(historyErrorMessage(error(422, 'before_floor', 1000))).toContain('1970');
		expect(historyErrorMessage(error(413, 'restore_too_large'))).toContain('20');
		expect(historyErrorMessage(error(409, 'plan_changed'))).toBe(m.history_err_plan_changed());
		expect(historyErrorMessage(error(422, 'not_then'))).toBe(m.history_err_not_then());
		expect(historyErrorMessage(error(409, 'in_trash'))).toBe(m.history_err_in_trash());
		expect(historyErrorMessage(error(413, 'quota_exceeded'))).toBe(m.history_err_quota());
	});
});
