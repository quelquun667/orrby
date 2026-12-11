import { describe, expect, it } from 'vitest';
import type { CopyReport, Task } from '#lib/api/types.ts';
import * as m from '#lib/paraglide/messages.js';
import {
	COPY_KIND,
	copyTaskCancelled,
	copyTaskInterrupted,
	copyTaskKept,
	copyTaskShowName,
	copyTaskTitle
} from './copy-text.ts';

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

describe('the title of a copy (ESS98)', () => {
	const spaces = [
		{ id: 1, kind: 'personal' as const, name: 'alex' },
		{ id: 2, kind: 'shared' as const, name: 'Équipe' }
	];
	const titled = (result: Partial<CopyReport> | null, output: Task['output'] = null) => ({
		output,
		result
	});

	it('names the only item and where it goes', () => {
		expect(copyTaskTitle(titled({ count: 1, source: 'Gros', spaceId: 1 }), spaces)).toBe(
			m.task_files_copy_title_one({ source: 'Gros', target: m.nav_my_files() })
		);
		expect(
			copyTaskTitle(
				titled({ count: 1, source: 'Gros', target: 'Projets', spaceId: 2 }),
				spaces
			)
		).toBe(m.task_files_copy_title_one({ source: 'Gros', target: 'Projets' }));
		expect(copyTaskTitle(titled({ count: 1, source: 'Gros', spaceId: 2 }), spaces)).toBe(
			m.task_files_copy_title_one({ source: 'Gros', target: 'Équipe' })
		);
	});

	it('counts several items, and a drop folder names no item', () => {
		expect(copyTaskTitle(titled({ count: 3, target: 'Projets', spaceId: 2 }), spaces)).toBe(
			m.task_files_copy_title_many({ count: 3, target: 'Projets' })
		);
		expect(
			copyTaskTitle(titled({ count: 1, target: 'Dépôt', blind: true, spaceId: 2 }), spaces)
		).toBe(m.task_files_copy_title_many({ count: 1, target: 'Dépôt' }));
	});

	it('falls back on the folder for a task without the words', () => {
		const out = { id: 'f', name: 'Projets', parentId: null, spaceId: 2 };
		expect(copyTaskTitle(titled(null, out), spaces)).toBe(
			m.task_files_copy_title({ name: 'Projets' })
		);
		expect(copyTaskTitle(titled(null), spaces)).toBe(m.task_files_copy_title_root());
	});

	it('writes the numbers the French way', () => {
		const many = m.task_files_copy_title_many({ count: 2500, target: 'P' }, { locale: 'fr' });
		expect(many).toContain('2\u202f500');
		const kept = m.task_files_copy_kept(
			{ count: 1900, total: 2500, names: '«\u00a0Gros (2)\u00a0»' },
			{ locale: 'fr' }
		);
		expect(kept).toBe(
			'1\u202f900 fichiers sur 2\u202f500 copiés, gardés dans «\u00a0Gros (2)\u00a0»'
		);
		expect(m.task_files_copy_done({ count: 2500, size: '72 Mo' }, { locale: 'fr' })).toBe(
			'2\u202f500 fichiers copiés, 72 Mo'
		);
		expect(m.task_files_copy_part({ count: 1900, total: 2500 }, { locale: 'en' })).toBe(
			'1,900 files of 2,500 copied'
		);
	});
});

describe('the status of a copy', () => {
	it('"Show" names the copy made', () => {
		expect(copyTaskShowName(cut({ items: [{ id: 'x', name: 'Gros (6)' }] }))).toBe('Gros (6)');
		expect(copyTaskShowName(cut({ items: [] }))).toBeNull();
	});

	it('says nothing was copied when cancelled before the first chunk', () => {
		expect(copyTaskCancelled(cut(null), 'Annulé')).toBe(m.task_files_copy_cancelled_none());
		expect(copyTaskCancelled(cut({ copied: 0, planned: 2500 }), 'Annulé')).toBe(
			m.task_files_copy_cancelled_none()
		);
		expect(
			copyTaskCancelled(cut({ copied: 1900, planned: 2500, kept: ['Gros (2)'] }), 'Annulé')
		).toBe(
			`Annulé · ${m.task_files_copy_kept({ count: 1900, total: 2500, names: m.task_files_copy_quoted({ name: 'Gros (2)' }) })}`
		);
	});

	it('tells a copy a restart cut, and what it kept', () => {
		const task = {
			...cut({ copied: 1900, planned: 2500, kept: ['Gros (2)'] }),
			errorCode: 'interrupted'
		};
		expect(copyTaskInterrupted(task)).toBe(
			m.task_files_copy_interrupted_kept({ kept: copyTaskKept(task) ?? '' })
		);
		expect(copyTaskInterrupted({ ...cut(null), errorCode: 'interrupted' })).toBe(
			m.task_files_copy_err_interrupted()
		);
		expect(copyTaskInterrupted({ ...task, errorCode: 'failed' })).toBeNull();
	});
});
