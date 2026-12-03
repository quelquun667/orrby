import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { shell } from '#lib/shell/shell.svelte.ts';
import { submitName } from './actions.ts';
import { nameMessage } from './errors.ts';
import { explorer, files } from './explorer.svelte.ts';
import type { FileEntry } from './model.ts';

/*
 * A name is refused when the folder shows it, but a row sliding to the
 * trash no longer holds its name: it can be taken again at once.
 */
function entry(id: string, name: string): FileEntry {
	return {
		id,
		spaceId: 1,
		parentId: 'dir-1',
		mime: '',
		thumbnail: 'none',
		kind: 'pdf',
		name,
		bytes: 0,
		format: '',
		modifiedAt: new Date(),
		createdAt: new Date()
	};
}

beforeEach(() => {
	files.entries = [entry('a', 'a.pdf'), entry('b', 'b.pdf')];
	shell.dialog = { kind: 'rename', id: 'a' };
});

afterEach(() => {
	files.leavingIds.clear();
	files.entries = [];
	shell.dialog = null;
	vi.restoreAllMocks();
});

describe('a name held by a row that is leaving', () => {
	it('is refused while the other row is in the folder', () => {
		const rename = vi.spyOn(explorer, 'rename').mockResolvedValue(undefined as never);
		expect(submitName('b.pdf')).toBe(nameMessage('taken'));
		expect(rename).not.toHaveBeenCalled();
	});

	it('is accepted while the row slides to the trash', () => {
		const rename = vi.spyOn(explorer, 'rename').mockResolvedValue(undefined as never);
		files.leavingIds.add('b');
		expect(submitName('b.pdf')).toBeNull();
		expect(rename).toHaveBeenCalledWith('a', 'b.pdf');
	});
});
