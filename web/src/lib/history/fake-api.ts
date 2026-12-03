import { ApiError } from '#lib/api/client.ts';
import type { HistoryChildren, RestorePlan } from './contract.ts';

/** A stand-in API for the time machine's component tests: fixed instants, a fixed plan. */
export const FLOOR = 1_700_000_000;
export const DAY = 86_400;

export const CHANGES = [
	{ at: FLOOR + 1 * DAY + 3600, n: 2 },
	{ at: FLOOR + 1 * DAY + 7200, n: 1 },
	{ at: FLOOR + 3 * DAY, n: 4 }
];

/**
 * `planChangedOnce`: the first real restore answers 409 `plan_changed` and the
 * rehearsals after it give a new plan (fingerprint `fp-2`).
 */
export function fakeApi(plan?: Partial<RestorePlan>, options: { planChangedOnce?: boolean } = {}) {
	const restoreRequests: unknown[] = [];
	let changed = false;
	const api = {
		historyActivity: async () => ({ floor: FLOOR, changes: CHANGES, more: false }),
		historyChildren: async (
			_space: number,
			folder: string | null,
			at: number
		): Promise<HistoryChildren> => ({
			at,
			floor: FLOOR,
			folder: null,
			path: [],
			items: [],
			addedSince: [],
			...(folder ? {} : {})
		}),
		restoreToDate: async (request: { dryRun: boolean }) => {
			restoreRequests.push(request);
			if (!request.dryRun && options.planChangedOnce && !changed) {
				changed = true;
				throw new ApiError(409, 'plan_changed', 'The tree changed');
			}
			return {
				...(request.dryRun
					? {}
					: { at: FLOOR + 5 * DAY, done: 6, remaining: 0, undo: { nodeId: 'n1' } }),
				plan: {
					fingerprint: changed ? 'fp-2' : 'fp-1',
					restored: 2,
					changed: 1,
					moved: 0,
					trashed: 3,
					broughtBack: 0,
					skipped: [{ id: 's1', name: 'old.png', reason: 'content_gone' as const }],
					...plan
				}
			};
		},
		restoreVersion: async () => ({ node: {} as never })
	};
	return { api, restoreRequests };
}
