import { afterEach, describe, expect, it, vi } from 'vitest';
import type { AddedAddon, PlacedNode, SearchResponse } from '#lib/api/types.ts';
import { useFrontends, type AddonFrontend } from '#lib/addons/registry.ts';
import {
	buildGroups,
	flatRows,
	isSearchable,
	matchCommands,
	moveActive,
	placeOf,
	queryLength,
	unavailableNames,
	type GroupLabels,
	type PaletteCommand
} from './model.ts';

const labels: GroupLabels = {
	folders: 'Folders',
	files: 'Files',
	commands: 'Commands',
	myFiles: 'My files'
};

function node(
	id: string,
	name: string,
	isDir: boolean,
	over: Partial<PlacedNode> = {}
): PlacedNode {
	return {
		id,
		spaceId: 1,
		parentId: null,
		name,
		isDir,
		size: 0,
		mime: isDir ? '' : 'text/plain',
		thumbnail: 'none',
		createdAt: '2026-11-01T00:00:00Z',
		modifiedAt: '2026-11-01T00:00:00Z',
		spaceName: 'Alex',
		spaceKind: 'personal',
		path: [],
		...over
	};
}

const response = (over: Partial<SearchResponse> = {}): SearchResponse => ({
	folders: [],
	files: [],
	addons: [],
	unavailable: [],
	nextCursor: null,
	...over
});

const command = (id: string, label: string, keywords: string[] = []): PaletteCommand => ({
	id,
	label,
	keywords,
	icon: (() => {}) as never,
	run: vi.fn()
});

const notes: AddedAddon = {
	id: 'notes',
	state: 'added',
	menu: [{ id: 'notes', labelKey: 'k', path: '/a/notes', icon: 'notebook-pen' }]
};
const notesFront: AddonFrontend = {
	id: 'notes',
	screen: async () => ({ default: (() => {}) as never }),
	menuLabels: {},
	searchGroupLabel: () => 'Notes'
};

let restore: (() => void) | null = null;
afterEach(() => {
	restore?.();
	restore = null;
});

describe('the length of a query', () => {
	it('ignores the blanks around it and counts a character once', () => {
		expect(queryLength('  a ')).toBe(1);
		expect(queryLength('😀😀')).toBe(2);
		expect(isSearchable('a')).toBe(false);
		expect(isSearchable(' ab ')).toBe(true);
		expect(isSearchable('')).toBe(false);
	});
});

describe('matchCommands', () => {
	const list = [
		command('trash', 'Corbeille', ['bin']),
		command('theme', 'Changer de thème', ['dark']),
		command('home', 'Accueil')
	];

	it('keeps every command for an empty query', () => {
		expect(matchCommands(list, '').map((c) => c.id)).toEqual(['trash', 'theme', 'home']);
	});

	it('finds by label without caring for case or accents', () => {
		expect(matchCommands(list, 'THEME').map((c) => c.id)).toEqual(['theme']);
		expect(matchCommands(list, 'corb').map((c) => c.id)).toEqual(['trash']);
	});

	it('finds by keyword, and finds nothing for an unknown word', () => {
		expect(matchCommands(list, 'dark').map((c) => c.id)).toEqual(['theme']);
		expect(matchCommands(list, 'zzz')).toEqual([]);
	});
});

describe('placeOf', () => {
	it('writes the space and the folders, and calls the personal space "My files"', () => {
		const n = node('1', 'a.txt', false, { path: [{ id: 'p', name: 'Docs' }] });
		expect(placeOf(n, 'My files')).toBe('My files / Docs');
		expect(placeOf({ ...n, spaceKind: 'shared', spaceName: 'Team' }, 'My files')).toBe(
			'Team / Docs'
		);
	});
});

describe('buildGroups', () => {
	it('orders Folders, Files, components, then Commands, and drops the empty ones', () => {
		restore = useFrontends([notesFront]);
		const groups = buildGroups({
			response: response({
				folders: [node('f1', 'Reports', true)],
				files: [node('x1', 'report.pdf', false, { mime: 'application/pdf' })],
				addons: [
					{
						addon: 'notes',
						items: [
							{ id: '7', title: 'Report notes', detail: 'Work', path: '/a/notes/7' }
						]
					}
				]
			}),
			query: 'rep',
			commands: [command('trash', 'Trash', ['report'])],
			added: [notes],
			labels
		});
		expect(groups.map((g) => g.label)).toEqual(['Folders', 'Files', 'Notes', 'Commands']);
		expect(groups[1].rows[0].fileKind).toBe('pdf');
		expect(groups[2].rows[0]).toMatchObject({ detail: 'Work', action: { path: '/a/notes/7' } });
		expect(flatRows(groups).map((r) => r.key)).toEqual([
			'folder:f1',
			'file:x1',
			'addon:notes:7',
			'command:trash'
		]);
	});

	it('shows only the commands when there is no answer', () => {
		const groups = buildGroups({
			response: null,
			query: '',
			commands: [command('a', 'A'), command('b', 'B')],
			added: [],
			labels
		});
		expect(groups.map((g) => g.id)).toEqual(['commands']);
		expect(groups[0].rows).toHaveLength(2);
	});

	it('keeps an empty component group out, and so a group the web app has no heading for', () => {
		restore = useFrontends([notesFront]);
		const items = [{ id: '7', title: 'N', detail: null, path: '/a/notes/7' }];
		const groups = buildGroups({
			response: response({
				addons: [
					{ addon: 'notes', items: [] },
					{ addon: 'other', items }
				]
			}),
			query: 'xx',
			commands: [],
			added: [notes, { id: 'other', state: 'added', menu: [] }],
			labels
		});
		expect(groups).toEqual([]);
	});

	it('never lets a result of a component lead out of its pages', () => {
		restore = useFrontends([notesFront]);
		const groups = buildGroups({
			response: response({
				addons: [
					{
						addon: 'notes',
						items: [{ id: '1', title: 'N', detail: null, path: '/admin' }]
					}
				]
			}),
			query: 'xx',
			commands: [],
			added: [notes],
			labels
		});
		expect(groups[0].rows[0].action).toEqual({ type: 'addon', path: '/a/notes' });
	});
});

describe('moveActive', () => {
	it('wraps at both ends and lands on the ends from nowhere', () => {
		expect(moveActive(0, 3, 1)).toBe(1);
		expect(moveActive(2, 3, 1)).toBe(0);
		expect(moveActive(0, 3, -1)).toBe(2);
		expect(moveActive(-1, 3, 1)).toBe(0);
		expect(moveActive(-1, 3, -1)).toBe(2);
		expect(moveActive(0, 0, 1)).toBe(-1);
	});
});

describe('unavailableNames', () => {
	it('names a slow component by its heading, or by its id when it has none', () => {
		restore = useFrontends([notesFront]);
		const slow = response({ unavailable: ['notes', 'calendar'] });
		expect(unavailableNames(slow, [notes])).toEqual(['Notes', 'calendar']);
		expect(unavailableNames(null, [notes])).toEqual([]);
	});
});
