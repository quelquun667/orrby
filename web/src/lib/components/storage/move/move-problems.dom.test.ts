import { flushSync, mount, unmount } from 'svelte';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { api, ApiError } from '#lib/api/index.ts';
import type { StorageMoveProblem } from '#lib/api/types.ts';
import * as m from '#lib/paraglide/messages.js';
import MoveProblems from './MoveProblems.svelte';
import MoveSection from './MoveSection.svelte';
import { button, click, move, settle, storage } from './move-fixtures.ts';

/*
 * The files that were already unreadable: the list, the approval that
 * carries the number the person saw, and the list read again when it changed.
 */
let mounted: object[] = [];
afterEach(() => {
	for (const component of mounted) void unmount(component);
	mounted = [];
	document.body.innerHTML = '';
	vi.restoreAllMocks();
});

const problem = (name: string, kind: StorageMoveProblem['kind'] = 'source_missing') =>
	({ kind, what: 'file', name }) satisfies StorageMoveProblem;

describe('the list', () => {
	it('names each file and says what is wrong with it', async () => {
		vi.spyOn(api, 'storageMoveProblems').mockResolvedValue({
			problems: [problem('a.pdf'), problem('b.jpg', 'source_mismatch')]
		});
		mounted.push(
			mount(MoveProblems, {
				target: document.body,
				props: {
					move: move({ state: 'awaiting_approval', problems: 2 }),
					onapprove: vi.fn(),
					oncancel: vi.fn()
				}
			})
		);
		await settle();
		const text = document.querySelector('[data-testid="move-problems"]')?.textContent ?? '';
		expect(text).toContain(m.move_problems_text({ count: 2 }));
		expect(text).toContain('a.pdf');
		expect(text).toContain(m.move_problem_missing());
		expect(text).toContain(m.move_problem_mismatch());
	});

	it('says how many are not shown when the server shows only the first thousand', async () => {
		vi.spyOn(api, 'storageMoveProblems').mockResolvedValue({
			problems: [problem('a.pdf')]
		});
		mounted.push(
			mount(MoveProblems, {
				target: document.body,
				props: {
					move: move({ state: 'awaiting_approval', problems: 1500 }),
					onapprove: vi.fn(),
					oncancel: vi.fn()
				}
			})
		);
		await settle();
		expect(document.body.textContent).toContain(m.move_problems_more({ count: 1499 }));
	});
});

describe('seen count', () => {
	it('sends the number of files the person saw, not zero', async () => {
		vi.spyOn(api, 'storageMoveProblems').mockResolvedValue({ problems: [problem('a.pdf')] });
		const onapprove = vi.fn();
		mounted.push(
			mount(MoveProblems, {
				target: document.body,
				props: {
					move: move({ state: 'awaiting_approval', problems: 3 }),
					onapprove,
					oncancel: vi.fn()
				}
			})
		);
		await settle();
		click(button(m.move_problems_approve()));
		expect(onapprove).toHaveBeenCalledExactlyOnceWith(3);
	});

	it('reads the list again when the server says the number changed', async () => {
		const waiting = move({ state: 'awaiting_approval', problems: 3 });
		vi.spyOn(api, 'storageMoveProblems').mockResolvedValue({ problems: [problem('a.pdf')] });
		vi.spyOn(api, 'approveStorageMove').mockRejectedValue(
			new ApiError(409, 'move_problems_changed', 'changed')
		);
		const read = vi.spyOn(api, 'storageMove').mockResolvedValue({
			move: { ...waiting, problems: 5 },
			old: null
		});
		mounted.push(
			mount(MoveSection, {
				target: document.body,
				props: { storage: storage({ move: waiting }), onchanged: vi.fn() }
			})
		);
		await settle();
		click(button(m.move_problems_approve()));
		await settle();
		expect(api.approveStorageMove).toHaveBeenCalledWith(3);
		expect(read).toHaveBeenCalled();
		const text = document.body.textContent ?? '';
		expect(text).toContain(m.move_err_problems_changed());
		expect(text).toContain(m.move_problems_text({ count: 5 }));
	});
});
