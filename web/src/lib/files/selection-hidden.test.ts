import { describe, expect, it } from 'vitest';
import { FilesStore } from './files.svelte.ts';
import type { FileEntry } from './model.ts';

/*
 * A single selected row that the search hides is not a target: Delete or F2
 * pressed with the focus on the page would act on a row nobody sees.
 */
function entry(name: string): FileEntry {
	return {
		id: name,
		spaceId: 1,
		parentId: null,
		mime: 'text/plain',
		thumbnail: 'none',
		kind: 'doc',
		name: `${name}.txt`,
		bytes: 1,
		format: 'TXT',
		modifiedAt: new Date(0),
		createdAt: new Date(0)
	};
}

describe('a single selected row hidden by the search', () => {
	it('is not a target, and is again once the search shows it', () => {
		const files = new FilesStore(['red', 'blue'].map(entry), () => 'en');
		files.select('red');
		expect(files.targets.map((e) => e.id)).toEqual(['red']);

		files.query = 'blue';
		expect(files.visible.map((e) => e.id)).toEqual(['blue']);
		expect(files.targets).toEqual([]);
		expect(files.selected?.id).toBe('red');

		files.query = '';
		expect(files.targets.map((e) => e.id)).toEqual(['red']);
	});
});
