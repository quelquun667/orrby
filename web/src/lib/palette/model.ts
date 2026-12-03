import type { Component } from 'svelte';
import type { AddedAddon, AddonId, PlacedNode, SearchResponse, Space } from '#lib/api/types.ts';
import { addonIcon } from '#lib/addons/icons.ts';
import { addonPath, searchGroupLabel } from '#lib/addons/registry.ts';
import { fold, kindOf, type FileKind } from '#lib/files/model.ts';

/*
 * What the Ctrl+K palette shows, as pure functions so it is tested without a
 * browser: when a query is long enough to search, the groups of rows (Folders,
 * Files, one per component, Commands) built from an answer of `GET /search`
 * and the commands, and the keyboard cursor over them.
 */

/** The server refuses a query under this many characters (`search_query_too_short`). */
export const MIN_QUERY_CHARS = 2;
/** How long the palette waits after a keystroke before it asks. */
export const SEARCH_DEBOUNCE_MS = 120;
/** How many files and folders one search asks for. */
export const SEARCH_LIMIT = 15;

/** The characters the server counts: surrogate pairs count once, blanks around do not. */
export function queryLength(query: string): number {
	return [...query.trim()].length;
}

/** True when the query is long enough to be searched on the server. */
export function isSearchable(query: string): boolean {
	return queryLength(query) >= MIN_QUERY_CHARS;
}

/** A command of the palette, whoever brings it (the shell or a component). */
export interface PaletteCommand {
	/** Unique across the palette ("go-home", "notes:new-note"). */
	id: string;
	label: string;
	/** Extra words that find it, in any language. */
	keywords: readonly string[];
	icon: Component<{ class?: string; 'aria-hidden'?: 'true' }>;
	run: () => void | Promise<void>;
}

/** What Enter does on a row. */
export type RowAction =
	| { type: 'folder'; node: Pick<PlacedNode, 'id'> }
	| {
			type: 'file';
			node: Pick<PlacedNode, 'id' | 'parentId' | 'spaceId'> & { spaceKind: Space['kind'] };
	  }
	| { type: 'addon'; path: string }
	| { type: 'command'; command: PaletteCommand };

export interface PaletteRow {
	/** Unique across the palette: it makes the id of the option. */
	key: string;
	label: string;
	/** The line under the label: where a file is, a note's notebook; null for a command. */
	detail: string | null;
	/** The chip of a file or folder; the other rows take `icon`. */
	fileKind: FileKind | null;
	icon: PaletteCommand['icon'] | null;
	action: RowAction;
}

export interface PaletteGroup {
	id: string;
	label: string;
	rows: PaletteRow[];
}

export interface GroupLabels {
	folders: string;
	files: string;
	commands: string;
	/** The name of "My files" for the personal space. */
	myFiles: string;
}

/** The commands that answer the query: its words are in the label or in a keyword. */
export function matchCommands(
	commands: readonly PaletteCommand[],
	query: string
): PaletteCommand[] {
	const needle = fold(query.trim());
	if (needle === '') return [...commands];
	return commands.filter(
		(command) =>
			fold(command.label).includes(needle) ||
			command.keywords.some((word) => fold(word).includes(needle))
	);
}

/** "My files / Documents / 2026": where a result is. */
export function placeOf(node: PlacedNode, myFiles: string): string {
	const space = node.spaceKind === 'personal' ? myFiles : node.spaceName;
	return [space, ...node.path.map((item) => item.name)].join(' / ');
}

/**
 * A file or folder the app already knows (the ones on screen, the folders
 * above them): the palette finds it on the first keystroke, without the server.
 */
export interface LocalPlace {
	id: string;
	name: string;
	isDir: boolean;
	kind: FileKind;
	parentId: string | null;
	spaceId: number;
	spaceKind: Space['kind'];
	/** Where it is, as the search shows it ("My files / Documents"). */
	detail: string;
}

/** How many known places of each kind the palette lists before the server's answer. */
export const LOCAL_LIMIT = 6;

/** The known places whose name has the query in it, folders then files, at most `LOCAL_LIMIT` each. */
export function matchLocal(places: readonly LocalPlace[], query: string): LocalPlace[] {
	const needle = fold(query.trim());
	if (needle === '') return [];
	const found = places.filter((place) => fold(place.name).includes(needle));
	return [
		...found.filter((place) => place.isDir).slice(0, LOCAL_LIMIT),
		...found.filter((place) => !place.isDir).slice(0, LOCAL_LIMIT)
	];
}

function localRow(place: LocalPlace): PaletteRow {
	return {
		key: `${place.isDir ? 'folder' : 'file'}:${place.id}`,
		label: place.name,
		detail: place.detail,
		fileKind: place.kind,
		icon: null,
		action: place.isDir ? { type: 'folder', node: place } : { type: 'file', node: place }
	};
}

function nodeRow(node: PlacedNode, labels: GroupLabels): PaletteRow {
	return {
		key: `${node.isDir ? 'folder' : 'file'}:${node.id}`,
		label: node.name,
		detail: placeOf(node, labels.myFiles),
		fileKind: node.isDir ? 'folder' : kindOf(node.name, node.mime),
		icon: null,
		action: { type: node.isDir ? 'folder' : 'file', node }
	};
}

/**
 * The groups to show: the ones of the server's answer (when there is one), in
 * the order Folders, Files, one per component, then the commands that match.
 * An empty group is left out. A component group needs a heading from the web
 * app; one it has none for stays hidden (its results would have no name).
 */
export function buildGroups(input: {
	response: SearchResponse | null;
	query: string;
	commands: readonly PaletteCommand[];
	added: readonly AddedAddon[];
	labels: GroupLabels;
	/** What the app already knows, listed before (and without) the server's answer. */
	local?: readonly LocalPlace[];
}): PaletteGroup[] {
	const { response, query, commands, added, labels, local = [] } = input;
	const groups: PaletteGroup[] = [];
	// The known places come first and keep their place when the server's answer
	// arrives: its rows are only added after them, so the list never reorders
	// under the cursor.
	const known = matchLocal(local, query);
	for (const dirs of [true, false]) {
		const rows = known.filter((place) => place.isDir === dirs).map(localRow);
		const seen = new Set(rows.map((row) => row.key));
		const fromServer = (dirs ? response?.folders : response?.files) ?? [];
		for (const node of fromServer) {
			const row = nodeRow(node, labels);
			if (!seen.has(row.key)) rows.push(row);
		}
		if (rows.length > 0) {
			groups.push({
				id: dirs ? 'folders' : 'files',
				label: dirs ? labels.folders : labels.files,
				rows
			});
		}
	}
	if (response) {
		for (const group of response.addons) {
			const label = searchGroupLabel(added, group.addon);
			if (label === null || group.items.length === 0) continue;
			const icon = addonIcon(
				added.find((addon) => addon.id === group.addon)?.menu[0]?.icon ?? ''
			);
			groups.push({
				id: `addon:${group.addon}`,
				label,
				rows: group.items.map((item) => ({
					key: `addon:${group.addon}:${item.id}`,
					label: item.title,
					detail: item.detail,
					fileKind: null,
					icon,
					action: { type: 'addon', path: addonPath(group.addon, item.path) }
				}))
			});
		}
	}
	const matching = matchCommands(commands, query);
	if (matching.length > 0) {
		groups.push({
			id: 'commands',
			label: labels.commands,
			rows: matching.map((command) => ({
				key: `command:${command.id}`,
				label: command.label,
				detail: null,
				fileKind: null,
				icon: command.icon,
				action: { type: 'command', command }
			}))
		});
	}
	return groups;
}

/** The rows of every group, in the order the keyboard walks them. */
export function flatRows(groups: readonly PaletteGroup[]): PaletteRow[] {
	return groups.flatMap((group) => group.rows);
}

/**
 * The row an arrow key lands on: `delta` steps from `index`, wrapping at the
 * ends (the palette is a list of a few rows: the last one is one key away
 * from the first). -1 when there is nothing to land on.
 */
export function moveActive(index: number, count: number, delta: 1 | -1): number {
	if (count === 0) return -1;
	if (index < 0) return delta === 1 ? 0 : count - 1;
	return (index + delta + count) % count;
}

/** The components whose search ran past the server's time limit, by the name the palette gives them. */
export function unavailableNames(
	response: SearchResponse | null,
	added: readonly AddedAddon[]
): string[] {
	if (!response) return [];
	return response.unavailable.map((id: AddonId) => searchGroupLabel(added, id) ?? id);
}
