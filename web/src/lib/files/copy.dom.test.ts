import { afterEach, beforeEach, describe, expect, it, vi, type MockInstance } from 'vitest';
import { ApiError } from '#lib/api/client.ts';
import type { CopyConflict, CopyRequest, CopyResponse, FileNode, Task } from '#lib/api/types.ts';
import { activity } from '#lib/tasks/activity.svelte.ts';
import { clipboard } from './clipboard.svelte.ts';
import type { ClipItem } from './clipboard.ts';
import { conflictPrompt } from './conflict.svelte.ts';
import { copyEntries, pasteInto, watchCopyTasks } from './copy.ts';
import { explorer } from './explorer.svelte.ts';
import { spaces } from './spaces.svelte.ts';

/*
 * Copy and paste (#98) against a stubbed route: the requests of 80, the
 * question about a taken name (with "Apply to all" kept across requests), a
 * source that is gone, a large copy that becomes a task, and a Cut-Paste.
 */

const target = { spaceId: 1, parentId: 'dst', name: 'Projets' };

const item = (id: string, over: Partial<ClipItem> = {}): ClipItem => ({
	id,
	name: `${id}.txt`,
	kind: 'doc',
	spaceId: 1,
	parentId: 'src',
	bytes: 10,
	...over
});

const node = (id: string) => ({ id, name: `${id}.txt`, parentId: 'dst', spaceId: 1 }) as FileNode;

const taken = (...ids: string[]): ApiError =>
	new ApiError(422, 'validation', 'taken', {
		fields: { name: 'taken' },
		conflicts: ids.map((sourceId): CopyConflict => ({
			sourceId,
			conflict: { id: `there-${sourceId}`, name: `${sourceId}.txt`, isDir: false, size: 3 }
		}))
	});

const created = (request: CopyRequest): CopyResponse => ({ nodes: request.ids.map(node) });

let copyNodes: MockInstance<(request: CopyRequest) => Promise<CopyResponse>>;

beforeEach(() => {
	clipboard.clear();
	vi.spyOn(spaces, 'changed').mockImplementation(() => {});
	copyNodes = vi.spyOn(explorer.api, 'copyNodes');
});

afterEach(() => {
	clipboard.clear();
	vi.restoreAllMocks();
});

describe('copyEntries', () => {
	it('cuts 300 items into 4 requests of at most 80, in order', async () => {
		copyNodes.mockImplementation(async (request: CopyRequest) => created(request));
		const items = Array.from({ length: 300 }, (_, index) => item(`n${index}`));
		await copyEntries(items, target);
		const sent = copyNodes.mock.calls.map(([request]) => request as CopyRequest);
		expect(sent.map((request) => request.ids.length)).toEqual([80, 80, 80, 60]);
		expect(sent.flatMap((request) => request.ids)).toEqual(items.map((i) => i.id));
		expect(sent.every((request) => request.spaceId === 1 && request.parentId === 'dst')).toBe(
			true
		);
	});

	it('asks about a taken name and sends the answers; "Skip" leaves the item out', async () => {
		copyNodes
			.mockRejectedValueOnce(taken('b', 'c'))
			.mockImplementation(async (request: CopyRequest) => created(request));
		const ask = vi
			.spyOn(conflictPrompt, 'ask')
			.mockResolvedValueOnce({ choice: 'skip', all: false })
			.mockResolvedValueOnce({ choice: 'keep', all: false });
		await copyEntries([item('a'), item('b'), item('c')], target);
		expect(ask).toHaveBeenCalledTimes(2);
		expect(ask.mock.calls[0][2]).toBe('copy');
		const second = copyNodes.mock.calls[1][0] as CopyRequest;
		// "b" was skipped: not in the ids, and no choice for it.
		expect(second.ids).toEqual(['a', 'c']);
		expect(second.onConflict).toEqual({ c: 'keep_both' });
	});

	it('"Replace" is sent as replace', async () => {
		copyNodes
			.mockRejectedValueOnce(taken('a'))
			.mockImplementation(async (request: CopyRequest) => created(request));
		vi.spyOn(conflictPrompt, 'ask').mockResolvedValue({ choice: 'replace', all: false });
		await copyEntries([item('a')], target);
		expect((copyNodes.mock.calls[1][0] as CopyRequest).onConflict).toEqual({ a: 'replace' });
	});

	it('an item the person cannot see in the target is asked about with its name only', async () => {
		copyNodes
			.mockRejectedValueOnce(
				new ApiError(422, 'validation', 'taken', {
					fields: { name: 'taken' },
					conflicts: [{ sourceId: 'a', conflict: { name: 'a.txt' } }]
				})
			)
			.mockImplementation(async (request: CopyRequest) => created(request));
		const ask = vi
			.spyOn(conflictPrompt, 'ask')
			.mockResolvedValue({ choice: 'keep', all: false });
		await copyEntries([item('a')], target);
		expect(ask.mock.calls[0][0].existing).toMatchObject({ name: 'a.txt', hidden: true });
	});

	it('"Apply to all" given once settles the other requests without asking again', async () => {
		let firstOfBatch = true;
		copyNodes.mockImplementation(async (request: CopyRequest) => {
			// Each request first refuses its first item's name, then accepts the answer.
			if (!request.onConflict && firstOfBatch) {
				firstOfBatch = false;
				throw taken(request.ids[0]);
			}
			firstOfBatch = true;
			return created(request);
		});
		const ask = vi
			.spyOn(conflictPrompt, 'ask')
			.mockResolvedValue({ choice: 'keep', all: true });
		const items = Array.from({ length: 160 }, (_, index) => item(`n${index}`));
		await copyEntries(items, target);
		expect(ask).toHaveBeenCalledTimes(1);
		const retried = copyNodes.mock.calls.map(([request]) => request as CopyRequest);
		// Each request is sent again with the answer; only the first one asked.
		expect(retried.filter((request) => request.onConflict)).toHaveLength(2);
		expect(retried.at(-1)?.ids).toHaveLength(80);
	});

	it('a source that is gone (404) leaves the clipboard; the others are copied', async () => {
		clipboard.copy([item('a'), item('b'), item('c')]);
		copyNodes.mockImplementation(async (request: CopyRequest) => {
			if (request.ids.includes('b')) throw new ApiError(404, 'not_found', 'gone');
			return created(request);
		});
		await copyEntries(clipboard.items, target);
		const sent = copyNodes.mock.calls.map(([request]) => (request as CopyRequest).ids);
		expect(sent).toEqual([['a', 'b', 'c'], ['a'], ['b'], ['c']]);
		expect(clipboard.items.map((i) => i.id)).toEqual(['a', 'c']);
	});

	it('a large copy is a task: Activity is told, and it is followed until it ends', async () => {
		const task = {
			id: 7,
			kind: 'files.copy',
			state: 'running',
			progress: 0,
			output: { id: 'dst', name: 'Projets', parentId: null, spaceId: 1 }
		} as unknown as Task;
		copyNodes.mockResolvedValue({ task });
		const announce = vi.spyOn(activity, 'announce').mockImplementation(() => {});
		const invalidate = vi.spyOn(explorer, 'invalidate');
		await copyEntries([item('a')], target);
		expect(announce).toHaveBeenCalledTimes(1);
		invalidate.mockClear();
		watchCopyTasks([task]);
		expect(invalidate).not.toHaveBeenCalled();
		watchCopyTasks([{ ...task, state: 'done' }]);
		expect(invalidate).toHaveBeenCalledWith({ spaceId: 1, parentId: 'dst' });
		// Looked at once: the next change of the panel does nothing more.
		invalidate.mockClear();
		watchCopyTasks([{ ...task, state: 'done' }]);
		expect(invalidate).not.toHaveBeenCalled();
	});

	it('another refusal stops nothing: the other requests still go, the refusal is said', async () => {
		copyNodes
			.mockRejectedValueOnce(new ApiError(413, 'quota_exceeded', 'full'))
			.mockImplementation(async (request: CopyRequest) => created(request));
		const items = Array.from({ length: 100 }, (_, index) => item(`n${index}`));
		await copyEntries(items, target);
		expect(copyNodes).toHaveBeenCalledTimes(2);
	});
});

describe('pasteInto', () => {
	it('a copy pasted stays held: it can be pasted again elsewhere', async () => {
		clipboard.copy([item('a')]);
		copyNodes.mockImplementation(async (request: CopyRequest) => created(request));
		await pasteInto(target);
		expect(copyNodes).toHaveBeenCalledTimes(1);
		expect(clipboard.count).toBe(1);
	});

	it('a cut that worked is no longer held', async () => {
		clipboard.cut([item('a'), item('b')]);
		const move = vi.spyOn(explorer, 'move').mockResolvedValue(node('x'));
		await pasteInto(target);
		expect(move.mock.calls.map((call) => call[0])).toEqual(['a', 'b']);
		expect(move.mock.calls.every((call) => call[1] === 'dst')).toBe(true);
		expect(clipboard.isEmpty).toBe(true);
	});

	it('what could not move stays held, for another try', async () => {
		clipboard.cut([item('a'), item('b')]);
		vi.spyOn(explorer, 'move').mockImplementation(async (id: string) => {
			if (id === 'b') throw new ApiError(403, 'forbidden', 'no');
			return node(id);
		});
		await pasteInto(target);
		expect(clipboard.items.map((i) => i.id)).toEqual(['b']);
	});

	it('a source that is gone leaves the clipboard', async () => {
		clipboard.cut([item('a')]);
		vi.spyOn(explorer, 'move').mockRejectedValue(new ApiError(404, 'not_found', 'gone'));
		await pasteInto(target);
		expect(clipboard.isEmpty).toBe(true);
	});

	it('a cut pasted where it came from moves nothing and is given up', async () => {
		clipboard.cut([item('a', { parentId: 'dst' })]);
		const move = vi.spyOn(explorer, 'move');
		await pasteInto(target);
		expect(move).not.toHaveBeenCalled();
		expect(clipboard.isEmpty).toBe(true);
	});

	it('a cut from another space asks for no request at all', async () => {
		clipboard.cut([item('a', { spaceId: 2 })]);
		const move = vi.spyOn(explorer, 'move');
		await pasteInto(target);
		expect(move).not.toHaveBeenCalled();
		expect(copyNodes).not.toHaveBeenCalled();
		// Still held: "Copy here" offers the copy.
		expect(clipboard.count).toBe(1);
	});

	it('does nothing when nothing is held', async () => {
		await pasteInto(target);
		expect(copyNodes).not.toHaveBeenCalled();
	});
});
