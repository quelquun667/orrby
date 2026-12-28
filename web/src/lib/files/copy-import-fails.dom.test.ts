import { afterEach, beforeEach, describe, expect, it, vi, type MockInstance } from 'vitest';
import { toast } from 'svelte-sonner';
import { ApiError } from '#lib/api/client.ts';
import type { CopyConflict, CopyRequest, CopyResponse } from '#lib/api/types.ts';
import { files_action_unavailable } from '#lib/paraglide/messages.js';
import { staleVersion } from '#lib/shell/stale.svelte.ts';
import { clipboard } from './clipboard.svelte.ts';
import type { ClipItem } from './clipboard.ts';
import { copyEntries, pasteInto } from './copy.ts';
import { explorer } from './explorer.svelte.ts';
import { spaces } from './spaces.svelte.ts';

/*
 * The paste fetches the move and the conflict question when it needs them
 * (#166). When that code cannot be fetched (the network dropped, or the page
 * is out of date) the person is told, like for the other gestures, and the
 * paste stops without an unhandled rejection.
 */

vi.mock('./move.ts', () => {
	throw new Error('Failed to fetch dynamically imported module');
});
vi.mock('./conflict.svelte.ts', () => {
	throw new Error('Failed to fetch dynamically imported module');
});

const target = { spaceId: 1, parentId: 'dst', name: 'Projets' };
const item = (id: string): ClipItem => ({
	id,
	name: `${id}.txt`,
	kind: 'doc',
	spaceId: 1,
	parentId: 'src',
	bytes: 10
});
const taken = (...ids: string[]): ApiError =>
	new ApiError(422, 'validation', 'taken', {
		fields: { name: 'taken' },
		conflicts: ids.map((sourceId): CopyConflict => ({
			sourceId,
			conflict: { id: `there-${sourceId}`, name: `${sourceId}.txt`, isDir: false, size: 3 }
		}))
	});

let copyNodes: MockInstance<(request: CopyRequest) => Promise<CopyResponse>>;
let error: MockInstance<typeof toast.error>;
let report: MockInstance<typeof staleVersion.report>;

beforeEach(() => {
	clipboard.clear();
	vi.spyOn(spaces, 'changed').mockImplementation(() => {});
	copyNodes = vi.spyOn(explorer.api, 'copyNodes');
	error = vi.spyOn(toast, 'error').mockImplementation(() => '');
	report = vi.spyOn(staleVersion, 'report').mockImplementation(() => {});
});
afterEach(() => {
	clipboard.clear();
	vi.restoreAllMocks();
});

describe('a paste whose code cannot be fetched', () => {
	it('tells it and moves nothing when the move cannot be fetched', async () => {
		clipboard.cut([item('a'), item('b')]);
		await expect(pasteInto(target)).resolves.toBeUndefined();
		expect(error).toHaveBeenCalledTimes(1);
		expect(error).toHaveBeenCalledWith(files_action_unavailable());
		expect(report).toHaveBeenCalledTimes(1);
		// What was cut stays held, for another try.
		expect(clipboard.clip?.items.map((held) => held.id)).toEqual(['a', 'b']);
	});

	it('tells it once and skips the taken names when the question cannot be fetched', async () => {
		copyNodes.mockImplementation(async (request: CopyRequest) => {
			if (request.onConflict) return { nodes: [] };
			throw taken('a', 'b');
		});
		await expect(copyEntries([item('a'), item('b')], target)).resolves.toBeUndefined();
		expect(
			error.mock.calls.filter(([text]) => text === files_action_unavailable())
		).toHaveLength(1);
		expect(report).toHaveBeenCalledTimes(1);
	});
});
