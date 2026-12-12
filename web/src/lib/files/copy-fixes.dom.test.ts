import { afterEach, beforeEach, describe, expect, it, vi, type MockInstance } from 'vitest';
import { toast } from 'svelte-sonner';
import { ApiError } from '#lib/api/client.ts';
import type { CopyConflict, CopyRequest, CopyResponse, FileNode } from '#lib/api/types.ts';
import * as m from '#lib/paraglide/messages.js';
import { getLocale, setLocale } from '#lib/paraglide/runtime.js';
import { copyTaskDone } from '#lib/tasks/copy-text.ts';
import { taskErrorText } from '#lib/tasks/error-text.ts';
import { clipboard } from './clipboard.svelte.ts';
import type { ClipItem } from './clipboard.ts';
import { conflictPrompt } from './conflict.svelte.ts';
import { copyEntries, copyErrorMessage, pasteInto } from './copy.ts';
import { explorer } from './explorer.svelte.ts';
import { spaces } from './spaces.svelte.ts';

/* The fixes of the review of the copy page (#98): the answers kept, one message, the words of each refusal. */

const target = { spaceId: 1, parentId: 'dst', name: 'Projets' };
const item = (id: string): ClipItem => ({
	id,
	name: `${id}.txt`,
	kind: 'doc',
	spaceId: 1,
	parentId: 'src',
	bytes: 10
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

let copyNodes: MockInstance<(request: CopyRequest) => Promise<CopyResponse>>;
const locale = getLocale();

beforeEach(() => {
	clipboard.clear();
	vi.spyOn(spaces, 'changed').mockImplementation(() => {});
	vi.spyOn(explorer, 'invalidate').mockImplementation(() => {});
	vi.spyOn(explorer, 'reload').mockResolvedValue(undefined as never);
	copyNodes = vi.spyOn(explorer.api, 'copyNodes');
});
afterEach(() => {
	clipboard.clear();
	vi.restoreAllMocks();
	setLocale(locale, { reload: false });
});

describe('the answers given to the questions of a copy', () => {
	it('are kept when a 404 sends the items one by one: no question is asked twice', async () => {
		const ask = vi
			.spyOn(conflictPrompt, 'ask')
			.mockResolvedValue({ choice: 'keep', all: false });
		copyNodes.mockImplementation(async (request: CopyRequest) => {
			const answered = request.onConflict ?? {};
			const open = ['n1', 'n2'].filter((id) => request.ids.includes(id) && !answered[id]);
			if (open.length > 0) throw taken(...open);
			if (request.ids.includes('n50')) throw new ApiError(404, 'not_found', '');
			return { nodes: request.ids.map(node) };
		});
		const items = Array.from({ length: 100 }, (_, index) => item(`n${index}`));
		await copyEntries(items, target);
		expect(ask).toHaveBeenCalledTimes(2);
		const lone = copyNodes.mock.calls
			.map(([request]) => request as CopyRequest)
			.find((request) => request.ids.length === 1 && request.ids[0] === 'n1')!;
		expect(lone.onConflict).toEqual({ n1: 'keep_both' });
		// The second batch (20 items) and the 78 others of the first went through.
		const sent = copyNodes.mock.calls.flatMap(([request]) => (request as CopyRequest).ids);
		expect(sent).toContain('n99');
	});

	it('are sent only for the items of the request, never a key outside `ids`', async () => {
		vi.spyOn(conflictPrompt, 'ask').mockResolvedValue({ choice: 'replace', all: false });
		copyNodes.mockImplementation(async (request: CopyRequest) => {
			for (const key of Object.keys(request.onConflict ?? {})) {
				if (!request.ids.includes(key)) throw new ApiError(422, 'validation', 'invalid');
			}
			const open = ['a', 'b'].filter(
				(id) => request.ids.includes(id) && !request.onConflict?.[id]
			);
			if (open.length > 0) throw taken(...open);
			if (request.ids.length > 1 && request.ids.includes('c')) {
				throw new ApiError(404, 'not_found', '');
			}
			if (request.ids.includes('c')) throw new ApiError(404, 'not_found', '');
			return { nodes: request.ids.map(node) };
		});
		await copyEntries([item('a'), item('b'), item('c')], target);
		const refused = copyNodes.mock.results.filter((r) => r.type === 'throw');
		expect(
			refused.every(
				(r) =>
					!(
						r.value instanceof ApiError &&
						r.value.status === 422 &&
						r.value.message === 'invalid'
					)
			)
		).toBe(true);
	});
});

describe('a cut whose source is gone', () => {
	it('says so once, with its name, not twice', async () => {
		clipboard.cut([item('x')]);
		vi.spyOn(explorer, 'move').mockRejectedValue(new ApiError(404, 'not_found', ''));
		const error = vi.spyOn(toast, 'error').mockReturnValue('' as never);
		await pasteInto({ spaceId: 1, parentId: 'dst', name: 'Projets' });
		expect(error).toHaveBeenCalledTimes(1);
		expect(error).toHaveBeenCalledWith(m.clip_note_gone({ name: 'x.txt' }));
		expect(clipboard.isEmpty).toBe(true);
	});

	it('still says why another refusal happened', async () => {
		clipboard.cut([item('x')]);
		vi.spyOn(explorer, 'move').mockRejectedValue(new ApiError(403, 'forbidden', ''));
		const error = vi.spyOn(toast, 'error').mockReturnValue('' as never);
		await pasteInto({ spaceId: 1, parentId: 'dst', name: 'Projets' });
		expect(error).toHaveBeenCalledTimes(1);
		expect(error).toHaveBeenCalledWith(m.err_file_forbidden());
		expect(clipboard.count).toBe(1);
	});
});

describe('the words of a refused copy', () => {
	it('quota_exceeded talks about the quota', () => {
		const text = copyErrorMessage(new ApiError(413, 'quota_exceeded', ''));
		expect(text).toBe(m.copy_err_quota());
		expect(text).toContain(getLocale() === 'fr' ? 'quota' : 'quota');
	});

	it('the words of a task that ran out of disk are the ones of the panel', () => {
		expect(taskErrorText('no_space')).toBe(m.task_files_copy_err_no_space());
		expect(taskErrorText('quota_exceeded')).toBe(m.activity_error_quota());
	});

	it("disk_full talks about the server's disk, not the quota", () => {
		const text = copyErrorMessage(new ApiError(413, 'disk_full', ''));
		expect(text).toBe(m.copy_err_disk_full());
		expect(text).not.toBe(m.copy_err_quota());
		expect(text).toContain(getLocale() === 'fr' ? 'disque du serveur' : 'server’s disk');
	});

	it('quota_exceeded is not the generic words of a 413', () => {
		expect(copyErrorMessage(new ApiError(413, 'quota_exceeded', ''))).not.toBe(m.err_quota());
	});
});

describe('the summary of a copy that copied nothing', () => {
	const report = (copied: number) => ({ result: { copied, bytes: 0, skipped: [] } }) as never;

	it('does not say "0 o" in French', () => {
		setLocale('fr', { reload: false });
		expect(copyTaskDone(report(0))).toBe('Aucun fichier copié');
		expect(copyTaskDone(report(1))).toMatch(/^Un fichier copié, /);
	});

	it('says no files in English', () => {
		setLocale('en', { reload: false });
		expect(copyTaskDone(report(0))).toBe('No files copied');
		expect(copyTaskDone(report(2))).toMatch(/^2 files copied, /);
	});
});
