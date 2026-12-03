import { afterEach, describe, expect, it, vi } from 'vitest';
import type { AddedAddon } from '#lib/api/types.ts';
import {
	addonPath,
	commands,
	linkActions,
	linkingAddons,
	menuEntries,
	menuEntryAt,
	pageFor,
	searchGroupLabel,
	useFrontends,
	type AddonFrontend
} from './registry.ts';

/*
 * The registry as a later change uses it: Notes brings a menu entry, a
 * "+ Link" action, a palette group and a command by adding one entry to
 * frontends.ts; here a test list stands in for it.
 */
const run = vi.fn();
const notesFront: AddonFrontend = {
	id: 'notes',
	screen: async () => ({ default: (() => {}) as never }),
	menuLabels: { addon_notes_menu: () => 'Notes' },
	linkActions: [{ id: 'link-note', label: () => 'Link a note', run }],
	linkGroupLabel: () => 'Notes',
	searchGroupLabel: () => 'Notes',
	commands: [{ id: 'new-note', label: () => 'New note', keywords: ['write'], run }]
};
const videoFront: AddonFrontend = {
	id: 'videopreviews',
	screen: async () => ({ default: (() => {}) as never }),
	menuLabels: {}
};

const menu = [
	{ id: 'notes', labelKey: 'addon_notes_menu', path: '/a/notes', icon: 'notebook-pen' }
];
const added = (id: string, state: AddedAddon['state'], entries = menu): AddedAddon => ({
	id,
	state,
	menu: entries
});

let restore: (() => void) | null = null;
function withFronts(...list: AddonFrontend[]) {
	restore = useFrontends(list);
}
afterEach(() => {
	restore?.();
	restore = null;
});

describe('the menu', () => {
	it('shows the entries of a running addon the web app has screens for', () => {
		withFronts(notesFront);
		expect(menuEntries([added('notes', 'added')])).toEqual([
			{ addon: 'notes', id: 'notes', label: 'Notes', path: '/a/notes', icon: 'notebook-pen' }
		]);
	});

	it('names the page of an entry, and of a page under it, for the top bar title', () => {
		withFronts(notesFront);
		const list = [added('notes', 'added')];
		expect(menuEntryAt(list, '/a/notes')?.label).toBe('Notes');
		expect(menuEntryAt(list, '/a/notes/7')?.label).toBe('Notes');
		expect(menuEntryAt(list, '/a/notesy')).toBeUndefined();
		expect(menuEntryAt(list, '/storage')).toBeUndefined();
		expect(menuEntryAt([], '/a/notes')).toBeUndefined();
	});

	it('shows nothing for an addon in error, waiting for Tools, not added, or without a front end', () => {
		withFronts(notesFront);
		expect(menuEntries([added('notes', 'error')])).toEqual([]);
		expect(menuEntries([added('notes', 'waiting_tools')])).toEqual([]);
		expect(menuEntries([])).toEqual([]);
		expect(menuEntries([added('sample', 'added')])).toEqual([]);
	});

	it('shows nothing at all while no addon has a front end (v0.2 before its screens)', () => {
		withFronts();
		expect(menuEntries([added('notes', 'added')])).toEqual([]);
	});

	it('keeps a path under the addon: an entry cannot lead elsewhere', () => {
		expect(addonPath('notes', '/a/notes')).toBe('/a/notes');
		expect(addonPath('notes', '/a/notes/inbox')).toBe('/a/notes/inbox');
		for (const bad of [
			'/admin/users',
			'/a/notesx',
			'//evil.example',
			'https://evil.example',
			'/a/other'
		]) {
			expect(addonPath('notes', bad), bad).toBe('/a/notes');
		}
	});
});

describe('a menu path that only looks like a page of the addon (review of #120)', () => {
	it('is replaced by the addon home when the browser would follow it elsewhere', () => {
		for (const bad of [
			'/a/notes/../../admin/components',
			'/a/notes/%2e%2e/%2E%2E/admin',
			'/a/notes/..\\..\\admin',
			'/a/notes/./../other'
		]) {
			expect(addonPath('notes', bad), bad).toBe('/a/notes');
		}
		// What stays under /a/notes once followed is kept as it is.
		expect(addonPath('notes', '/a/notes/inbox/../archive')).toBe('/a/notes/inbox/../archive');
		expect(addonPath('notes', '/a/notes/inbox?tag=x')).toBe('/a/notes/inbox?tag=x');
	});
});

describe('what the next changes plug into', () => {
	it('gives the link actions, the palette group and the commands of running addons only', () => {
		withFronts(notesFront, videoFront);
		const list = [added('notes', 'added'), added('videopreviews', 'added', [])];
		expect(linkActions(list).map((l) => [l.addon, l.action.id])).toEqual([
			['notes', 'link-note']
		]);
		expect(commands(list).map((c) => [c.addon, c.command.id])).toEqual([['notes', 'new-note']]);
		expect(searchGroupLabel(list, 'notes')).toBe('Notes');
		expect(searchGroupLabel(list, 'videopreviews')).toBeNull();

		const broken = [added('notes', 'error')];
		expect(linkActions(broken)).toEqual([]);
		expect(commands(broken)).toEqual([]);
		expect(searchGroupLabel(broken, 'notes')).toBeNull();
	});

	it('names the running addons that link, for the details panel', () => {
		withFronts(notesFront, videoFront);
		const list = [added('notes', 'added'), added('videopreviews', 'added', [])];
		expect(linkingAddons(list)).toEqual([{ addon: 'notes', label: 'Notes' }]);
		expect(linkingAddons([added('notes', 'error')])).toEqual([]);
		expect(linkingAddons([added('videopreviews', 'added', [])])).toEqual([]);
		expect(linkingAddons([])).toEqual([]);
	});
});

describe('the /a/<id> page', () => {
	it('is missing when the addon is not added, so the 404 page shows', () => {
		withFronts(notesFront);
		expect(pageFor([], 'notes')).toBe('missing');
		expect(pageFor([added('videopreviews', 'added', [])], 'notes')).toBe('missing');
	});

	it('is missing for an added addon the web app has no screens for', () => {
		withFronts(notesFront);
		expect(pageFor([added('sample', 'added')], 'sample')).toBe('missing');
	});

	it('says unavailable for an addon in error, and opens the others', () => {
		withFronts(notesFront);
		expect(pageFor([added('notes', 'error')], 'notes')).toBe('unavailable');
		expect(pageFor([added('notes', 'added')], 'notes')).toBe(notesFront);
		expect(pageFor([added('notes', 'waiting_tools')], 'notes')).toBe(notesFront);
	});
});
