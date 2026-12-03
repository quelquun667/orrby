import { describe, expect, it } from 'vitest';
import { buildGroups, LOCAL_LIMIT, matchLocal, type LocalPlace } from './model.ts';

/*
 * The places the app already knows are searched on the keystroke, before the
 * server answers, and the server's rows only come after them (issue #174).
 */
const labels = { folders: 'Folders', files: 'Files', commands: 'Commands', myFiles: 'My files' };

function place(id: string, name: string, isDir = false): LocalPlace {
	return {
		id,
		name,
		isDir,
		kind: isDir ? 'folder' : 'pdf',
		parentId: null,
		spaceId: 1,
		spaceKind: 'personal',
		detail: 'My files'
	};
}

function server(id: string) {
	return {
		id,
		spaceId: 1,
		parentId: null,
		name: `${id}.pdf`,
		isDir: false,
		size: 1,
		mime: 'application/pdf',
		thumbnail: 'none' as const,
		createdAt: '',
		modifiedAt: '',
		spaceName: 'Alex',
		spaceKind: 'personal' as const,
		path: []
	};
}

describe('matchLocal', () => {
	it('finds a name by a part of it, ignoring case and accents, folders first', () => {
		const found = matchLocal(
			[place('a', 'Résumé.pdf'), place('b', 'Resumes', true), place('c', 'other.txt')],
			'RESUM'
		);
		expect(found.map((p) => p.id)).toEqual(['b', 'a']);
	});

	it('finds nothing for an empty query', () => {
		expect(matchLocal([place('a', 'a.pdf')], '  ')).toEqual([]);
	});

	it('keeps at most LOCAL_LIMIT of each kind', () => {
		const many = Array.from({ length: 20 }, (_, i) => place(`f${i}`, `doc-${i}.pdf`));
		expect(matchLocal(many, 'doc')).toHaveLength(LOCAL_LIMIT);
	});
});

describe('buildGroups with known places', () => {
	it('lists them with no server answer, and keeps them first when it arrives, without a duplicate', () => {
		const local = [place('a', 'report.pdf')];
		const base = { query: 'rep', commands: [], added: [], labels, local };
		const before = buildGroups({ ...base, response: null });
		expect(before.map((g) => g.id)).toEqual(['files']);
		expect(before[0].rows.map((r) => r.key)).toEqual(['file:a']);

		const after = buildGroups({
			...base,
			response: {
				folders: [],
				files: [server('b'), server('a')],
				addons: [],
				unavailable: [],
				nextCursor: null
			}
		});
		expect(after[0].rows.map((r) => r.key)).toEqual(['file:a', 'file:b']);
	});
});
