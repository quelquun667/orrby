import type { Component } from 'svelte';
import type { AddedAddon, AddonId } from '#lib/api/types.ts';
import { FRONTENDS } from './frontends.ts';
import type { SettingsChange, SettingsRefusal } from './model.ts';

/*
 * The addon registry of the web app: what each added addon brings to the
 * shell. The server tells which addons are added and what menu entries they
 * have (`GET /auth/me`, kept in `session.addons`); this file knows what the
 * web app can do for each of them (`frontends.ts`) and answers, as pure
 * functions of the added list:
 *
 *   - `menuEntries`: the sidebar entries;
 *   - `linkActions`: the "+ Link" actions of a file (#124);
 *   - `linkingAddons`: the addons whose linked objects the details panel shows (#124);
 *   - `searchGroupLabel`: the heading of an addon's group in the Ctrl+K palette (#122);
 *   - `commands`: the palette commands (#122);
 *   - `pageFor`: what `/a/<id>` shows;
 *   - `settingsFormFor`: the form of an addon's settings, on the Components page;
 *   - `shellParts`: what an addon puts in the shell itself, its top bar button and its host.
 *
 * Only an addon whose state is `added` (running) brings menus, actions and
 * commands; one in `error` has a page that says it is unavailable, and one
 * that is not added has none at all (the 404 page).
 */

/** The file or folder a "+ Link" action acts on. */
export interface LinkTarget {
	nodeId: string;
	/** Its name, for an action that names what it makes after it. */
	name?: string;
}

export interface LinkAction {
	/** Unique within the addon. */
	id: string;
	label: () => string;
	run: (target: LinkTarget) => void | Promise<void>;
}

export interface AddonCommand {
	/** Unique within the addon. */
	id: string;
	label: () => string;
	/** Extra words the palette matches. */
	keywords?: readonly string[];
	run: () => void | Promise<void>;
}

/** The root component of an addon's screens; it gets what follows `/a/<id>/` in `rest`. */
export type AddonScreen = Component<{ rest: string }>;

/**
 * The form of an addon's settings (Administration > Components). It loads
 * them but does not save them: what differs from what is stored goes up to
 * the page (`onchange`) as a pending change, sent by the page's "Save".
 */
export type AddonSettingsForm = Component<{
	addonId: AddonId;
	/** The draft differs from what is stored (a change), or is equal to it (null). */
	onchange?: (change: SettingsChange | null) => void;
	/** What the server refused on the last save of this form. */
	refusal?: SettingsRefusal | null;
	/** Goes up when the page saved or dropped the changes: the settings are read again. */
	generation?: number;
	/** A save is running: the fields cannot change any more. */
	disabled?: boolean;
	/** Entra ID is added or being added: the SSO may go without an access group nor domains. */
	directoryGate?: boolean;
}>;

/** What the web app brings for one addon. */
export interface AddonFrontend {
	id: AddonId;
	/**
	 * Loads the screens: an `import()`, so nothing is fetched before the page
	 * opens. An addon whose screens live elsewhere (the version history, in the
	 * explorer) has none: its `/a/<id>` page is the 404 page.
	 */
	screen?: () => Promise<{ default: AddonScreen }>;
	/**
	 * Loads the form of its settings, shown under its card on the Components
	 * page while it is added: an `import()`, so nothing is fetched before then.
	 */
	settings?: () => Promise<{ default: AddonSettingsForm }>;
	/** The label of each menu entry by its `labelKey`, as static message functions. */
	menuLabels: Readonly<Record<string, () => string>>;
	linkActions?: readonly LinkAction[];
	/**
	 * Set by an addon that links its objects to files (the server asks it in
	 * `GET /nodes/{id}/links`): the name of its group in the details panel.
	 * Without it the panel never asks for links.
	 */
	linkGroupLabel?: () => string;
	searchGroupLabel?: () => string;
	commands?: readonly AddonCommand[];
	/**
	 * A button in the top bar (on the explorer and the home page, and on the phone's bar):
	 * an `import()`, fetched once the page is drawn and only while the addon
	 * is added. The component gets `phone` (the phone's bar, larger buttons).
	 */
	topBar?: () => Promise<{ default: Component<{ phone: boolean }> }>;
	/**
	 * A part that lives on every page while the addon is added, with nothing
	 * of its own on screen unless something happens (Devices: its connection and
	 * the notification of a received file). An `import()` too; it is unmounted,
	 * and so closes what it opened, when the addon is removed.
	 */
	host?: () => Promise<{ default: Component }>;
	/**
	 * A count on the addon's sidebar entries (badges.svelte.ts): `load` asks the
	 * server, `label` says it for screen readers ("3 overdue"). Keep `load` a
	 * plain `fetch`: it is part of the opening.
	 */
	badge?: { load: () => Promise<number>; label: (count: number) => string };
}

/** A front end that has screens: what `pageFor` opens. */
export type PageFrontend = AddonFrontend & { screen: NonNullable<AddonFrontend['screen']> };

export interface MenuItem {
	addon: AddonId;
	id: string;
	label: string;
	/** Always `/a/<addon id>` or below it. */
	path: string;
	icon: string;
}

let frontends: readonly AddonFrontend[] = FRONTENDS;

/** Tests only: replaces the list of front ends; returns a function that puts the old one back. */
export function useFrontends(list: readonly AddonFrontend[]): () => void {
	const before = frontends;
	frontends = list;
	return () => {
		frontends = before;
	};
}

export function frontendFor(id: AddonId): AddonFrontend | undefined {
	return frontends.find((frontend) => frontend.id === id);
}

/** The running addons the web app has a front end for, in the order of `added`. */
function active(added: readonly AddedAddon[]): { addon: AddedAddon; frontend: AddonFrontend }[] {
	return added.flatMap((addon) => {
		const frontend = addon.state === 'added' ? frontendFor(addon.id) : undefined;
		return frontend ? [{ addon, frontend }] : [];
	});
}

/**
 * A path from the server that stays under the addon's own address: `/a/<id>`
 * or `/a/<id>/...`. Anything else is replaced by `/a/<id>`, so an entry can
 * never lead out of the addon's pages.
 */
export function addonPath(id: AddonId, path: string): string {
	const home = `/a/${id}`;
	if (path !== home && !path.startsWith(`${home}/`)) return home;
	// The browser reads `..`, `%2e%2e` and `\` before following the link:
	// `/a/notes/../../admin` starts like a page of Notes and opens /admin.
	const followed = new URL(path, 'http://orrby.invalid').pathname;
	return followed === home || followed.startsWith(`${home}/`) ? path : home;
}

export function menuEntries(added: readonly AddedAddon[]): MenuItem[] {
	return active(added).flatMap(({ addon, frontend }) =>
		addon.menu.map((entry) => ({
			addon: addon.id,
			id: entry.id,
			label: frontend.menuLabels[entry.labelKey]?.() ?? addon.id,
			path: addonPath(addon.id, entry.path),
			icon: entry.icon
		}))
	);
}

/** The menu entry whose page `pathname` is (the entry's own path or one under it), for a page title. */
export function menuEntryAt(added: readonly AddedAddon[], pathname: string): MenuItem | undefined {
	return menuEntries(added).find(
		(entry) => pathname === entry.path || pathname.startsWith(`${entry.path}/`)
	);
}

export function linkActions(
	added: readonly AddedAddon[]
): { addon: AddonId; action: LinkAction }[] {
	return active(added).flatMap(({ addon, frontend }) =>
		(frontend.linkActions ?? []).map((action) => ({ addon: addon.id, action }))
	);
}

/**
 * The running addons that link their objects to files, in the order of
 * `added`, with the name of their group in the details panel. Empty means the
 * panel has nothing to ask the server.
 */
export function linkingAddons(added: readonly AddedAddon[]): { addon: AddonId; label: string }[] {
	return active(added).flatMap(({ addon, frontend }) =>
		frontend.linkGroupLabel ? [{ addon: addon.id, label: frontend.linkGroupLabel() }] : []
	);
}

export function commands(
	added: readonly AddedAddon[]
): { addon: AddonId; command: AddonCommand }[] {
	return active(added).flatMap(({ addon, frontend }) =>
		(frontend.commands ?? []).map((command) => ({ addon: addon.id, command }))
	);
}

/** The heading of an addon's group of search results; null when it has none to show. */
export function searchGroupLabel(added: readonly AddedAddon[], id: AddonId): string | null {
	const found = active(added).find(({ addon }) => addon.id === id);
	return found?.frontend.searchGroupLabel?.() ?? null;
}

/**
 * What `/a/<id>` shows: `missing` (not added, or no screen in this web app:
 * the 404 page), `unavailable` (added but in error) or the front end to load.
 * An addon `waiting_tools` is added and its screens work, so it opens.
 */
export function pageFor(
	added: readonly AddedAddon[],
	id: AddonId
): 'missing' | 'unavailable' | PageFrontend {
	const addon = added.find((a) => a.id === id);
	const frontend = frontendFor(id);
	if (!addon || !frontend?.screen) return 'missing';
	return addon.state === 'error' ? 'unavailable' : (frontend as PageFrontend);
}

/** The loader of an addon's settings form, when the web app has one. */
export function settingsFormFor(id: AddonId): AddonFrontend['settings'] {
	return frontendFor(id)?.settings;
}

/** One part an addon puts in the shell: its id, and the `import()` that fetches it. */
export interface ShellPart<T> {
	id: AddonId;
	load: () => Promise<{ default: T }>;
}

/**
 * The top bar buttons (`topBar`) or the hosts (`host`) of the addons that run,
 * in the order of `added`. Nothing for an addon that is not added or in error.
 */
export function shellParts(
	added: readonly AddedAddon[],
	slot: 'topBar'
): ShellPart<Component<{ phone: boolean }>>[];
export function shellParts(added: readonly AddedAddon[], slot: 'host'): ShellPart<Component>[];
export function shellParts(
	added: readonly AddedAddon[],
	slot: 'topBar' | 'host'
): ShellPart<Component<never>>[] {
	return active(added).flatMap(({ frontend }) => {
		const load = frontend[slot] as ShellPart<Component<never>>['load'] | undefined;
		return load ? [{ id: frontend.id, load }] : [];
	});
}
