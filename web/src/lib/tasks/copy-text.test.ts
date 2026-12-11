import { describe, expect, it } from 'vitest';
import type { CopyReport, Task } from '#lib/api/types.ts';
import * as m from '#lib/paraglide/messages.js';
import { COPY_KIND, copyTaskKept } from './copy-text.ts';

const cut = (
	result: Partial<CopyReport> | null,
	kind = COPY_KIND
): Pick<Task, 'kind' | 'result'> => ({
	kind,
	result
});

describe('what a copy cut kept', () => {
	it('says how many into a drop folder, never where', () => {
		expect(copyTaskKept(cut({ copied: 2, planned: 7, blind: true }))).toBe(
			m.task_files_copy_part({ count: 2, total: 7 })
		);
	});

	it('says how many files of how many, and where', () => {
		expect(copyTaskKept(cut({ copied: 2, planned: 7, kept: ['Docs (2)'] }))).toBe(
			m.task_files_copy_kept({
				count: 2,
				total: 7,
				names: m.task_files_copy_quoted({ name: 'Docs (2)' })
			})
		);
	});

	it('names every item kept', () => {
		const text = copyTaskKept(cut({ copied: 3, planned: 9, kept: ['A', 'B (2)'] }));
		expect(text).toContain(m.task_files_copy_quoted({ name: 'A' }));
		expect(text).toContain(m.task_files_copy_quoted({ name: 'B (2)' }));
	});

	it('says nothing when nothing was kept, or for another kind of task', () => {
		expect(copyTaskKept(cut(null))).toBeNull();
		expect(copyTaskKept(cut({ copied: 0, planned: 7, kept: ['Docs (2)'] }))).toBeNull();
		expect(copyTaskKept(cut({ copied: 2, planned: 7 }))).toBeNull();
		expect(
			copyTaskKept(cut({ copied: 2, planned: 7, kept: ['X'] }, 'convert.image'))
		).toBeNull();
	});
});
