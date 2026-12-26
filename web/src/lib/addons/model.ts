import { ApiError } from '#lib/api/client.ts';
import type {
	AddonAccess,
	AddonAccessGroup,
	AddonAccessPerson,
	AddonAccessRequest,
	AddonChange,
	AddonId,
	FieldErrors,
	AddonState,
	AdminAddon,
	AdminAddonsResponse,
	ApplyAddonsRequest
} from '#lib/api/types.ts';

/*
 * The Administration > Components page as pure functions: what is pending
 * (nothing is sent before "Save"), what each card shows, the request, and how
 * a failed save reads. No call to the API here.
 */

/** The command that starts the Tools service (ffmpeg), shown with a copy button. */
export const TOOLS_COMMAND = 'docker compose --profile outils up -d';

/**
 * The commands that stop and remove the Tools container, and only it, then
 * delete its image (Orrby never does either; owner's decision, 2026-12-03).
 * Both run in the folder of the Compose file, like the one that starts it.
 */
export const TOOLS_STOP_COMMAND = 'docker compose --profile outils rm -sf orrby-tools';
export const TOOLS_IMAGE_COMMAND =
	'docker image rm $(docker compose --profile outils config --images | grep orrby-tools)';

/**
 * What an admin chose for one component on this page, not saved yet. An
 * erase keeps the state its card had when it was chosen (`from`, `addedAt`):
 * the server refuses it if the component was added or removed since, or
 * added and removed again (409 addon_changed).
 */
export type Choice =
	| { action: 'add' }
	| { action: 'remove'; data: 'keep' }
	| {
			action: 'remove';
			data: 'erase';
			confirmName: string;
			from: 'added' | 'removed';
			addedAt: string | null;
	  };

export type PendingAddons = Readonly<Record<AddonId, Choice>>;

export const emptyPending: PendingAddons = {};

/** The fields of GET /admin/addons the page reads: all of them are in the shared shape file. */
export const FIELDS_READ = [
	'addons',
	'addons[].access',
	'addons[].access.everyone',
	'addons[].access.groups',
	'addons[].access.people',
	'addons[].access.users',
	'addons[].addedAt',
	'addons[].audience',
	'addons[].descriptionKey',
	'addons[].id',
	'addons[].idleCost',
	'addons[].idleCost.memoryBytes',
	'addons[].idleCost.tasks',
	'addons[].lastError',
	'addons[].nameKey',
	'addons[].needsTools',
	'addons[].requiredBy',
	'addons[].state',
	'addons[].version',
	'toolsAnswered',
	'toolsAvailable',
	'toolsChecking',
	'toolsUnneeded'
] as const;

/** The fields of GET /admin/addons/{id}/impact the removal dialog reads. */
export const IMPACT_FIELDS_READ = [
	'counts',
	'counts[].count',
	'counts[].labelKey',
	'id',
	'warnings'
];

/** The states the card knows how to show (`null` is "never added or erased"). */
export const STATES_HANDLED: readonly (AddonState | null)[] = [
	null,
	'added',
	'error',
	'waiting_tools',
	'removed'
];

/**
 * The memory a card may state: the measured figure, or null when the
 * component declares none. 0 means "not measured", never "nothing": a card
 * that said "about 0 B" would be a false figure.
 */
export function idleMemory(cost: Pick<AdminAddon['idleCost'], 'memoryBytes'>): number | null {
	return cost.memoryBytes > 0 ? cost.memoryBytes : null;
}

/** The ids of the added components that need this one (`requiredBy`), [] when none. */
export function requiredByOf(addon: Pick<AdminAddon, 'requiredBy'>): AddonId[] {
	return addon.requiredBy ?? [];
}

/** Added: running, in error, or waiting for Tools. Anything else is listed under "Available". */
export function isAdded(addon: Pick<AdminAddon, 'state'>): boolean {
	return addon.state === 'added' || addon.state === 'error' || addon.state === 'waiting_tools';
}

/**
 * Entra ID is added and not being removed, or being added: once the page is
 * saved (the adds before the settings), the server takes SSO settings
 * without an access group nor domains (owner's decision, 2026-12-15).
 */
export function entraGate(
	addons: readonly Pick<AdminAddon, 'id' | 'state'>[],
	pending: PendingAddons
): boolean {
	const choice = pending['entra'];
	if (choice) return choice.action === 'add';
	return addons.some((addon) => addon.id === 'entra' && isAdded(addon));
}

/** The two directories: the server runs one at a time (`checkOneDirectory`). */
const DIRECTORIES = { ldap: 'entra', entra: 'ldap' } as const;

/**
 * The directory that keeps "Add" of the other one greyed: the directory
 * (AD/LDAP) while Entra ID is added or being added, and the other way round;
 * null for any other component, or when the other one is neither. The
 * server's refusal (409 `addon_one_directory`) stays read: a list read
 * before another administrator's add can still reach it.
 */
export function directoryBlocked(
	addon: Pick<AdminAddon, 'id'>,
	addons: readonly Pick<AdminAddon, 'id' | 'state'>[],
	pending: PendingAddons
): 'ldap' | 'entra' | null {
	if (addon.id !== 'ldap' && addon.id !== 'entra') return null;
	const other = DIRECTORIES[addon.id];
	if (pending[other]?.action === 'add') return other;
	return addons.some((a) => a.id === other && isAdded(a)) ? other : null;
}

/**
 * Who can use a component, for "18 people can use it": `everyone` and the
 * enabled accounts let in (`access.people`); null for a component that
 * serves the server (it has no "Who can use it").
 */
export function countFor(
	addon: Pick<AdminAddon, 'audience' | 'access'>
): { everyone: boolean; people: number } | null {
	if (addon.audience !== 'people' || !addon.access) return null;
	return { everyone: addon.access.everyone, people: addon.access.people };
}

/** An erase is confirmed by typing the component's id, compared exactly (not its translated name). */
export function confirmMatches(id: AddonId, typed: string): boolean {
	return typed === id;
}

/** "Add" on an available card, or "Undo" when it is already pending. */
export function toggleAdd(pending: PendingAddons, addon: AdminAddon): PendingAddons {
	if (isAdded(addon)) return pending;
	if (pending[addon.id]) return without(pending, addon.id);
	return { ...pending, [addon.id]: { action: 'add' } };
}

/**
 * Removed with its data kept: its card offers "Erase the data" (#173), with
 * the same dialog as a removal, erase only. A component never added, or
 * erased, has nothing to erase.
 */
export function canErase(addon: Pick<AdminAddon, 'state'>): boolean {
	return addon.state === 'removed';
}

/**
 * The removal dialog's answer. An erase without the exact id is refused
 * (nothing changes). A removed component can only be erased: keeping its
 * data is what it already does.
 */
export function setRemove(
	pending: PendingAddons,
	addon: AdminAddon,
	data: 'keep' | 'erase',
	typed = ''
): PendingAddons {
	if (!isAdded(addon) && !(data === 'erase' && canErase(addon))) return pending;
	if (data === 'erase') {
		if (!confirmMatches(addon.id, typed)) return pending;
		return {
			...pending,
			[addon.id]: {
				action: 'remove',
				data,
				confirmName: typed,
				from: fromOf(addon),
				addedAt: addon.addedAt
			}
		};
	}
	return { ...pending, [addon.id]: { action: 'remove', data } };
}

export function cancelChoice(pending: PendingAddons, id: AddonId): PendingAddons {
	return without(pending, id);
}

function without(pending: PendingAddons, id: AddonId): PendingAddons {
	const next = { ...pending };
	delete next[id];
	return next;
}

export function countChanges(pending: PendingAddons): number {
	return Object.keys(pending).length;
}

/*
 * The settings of a component (Administration > Components) are pending
 * changes of the page too: its form tells the page what it holds, and
 * "Save" sends it (PUT /admin/addons/{id}/settings) after the adds and the
 * removals. Only a running component has a form, so a setting can never be
 * pending for a component that this very save adds (that case cannot be
 * made, nothing to order), and choosing to remove a component drops its
 * pending settings.
 */

/**
 * What a settings form holds that differs from what is saved: the whole
 * object to send, or null when the draft is not valid (`errors` then names
 * the fields, as a 422 would).
 */
export interface SettingsChange {
	body: Record<string, unknown> | null;
	errors: FieldErrors;
	/** Runs once the settings are saved (the directory's password has its own route). */
	after?: () => Promise<void>;
	/**
	 * 1.13.0: the fields changed, by their label, with what was stored before
	 * ("Modified: 60 before"). `before` is null for a secret (the client
	 * secret, the directory's password): never its value, "Modified" alone.
	 */
	changed?: { label: string; before: string | null }[];
}

export type PendingSettings = Readonly<Record<AddonId, SettingsChange>>;

export const noSettings: PendingSettings = {};

/** What the page tells a settings form after a refusal: the fields refused, or a sentence. */
export interface SettingsRefusal {
	fields?: FieldErrors;
	note?: string;
}

/** A form reports its draft: the change replaces the old one, null (draft equal to what is saved) drops it. Same object when nothing changes. */
export function setSettings(
	pending: PendingSettings,
	id: AddonId,
	change: SettingsChange | null
): PendingSettings {
	if (change === null) return dropSettings(pending, id);
	return { ...pending, [id]: change };
}

export function dropSettings(pending: PendingSettings, id: AddonId): PendingSettings {
	if (!(id in pending)) return pending;
	const next = { ...pending };
	delete next[id];
	return next;
}

/** The ids with a settings change, in the order they are sent. */
export function settingsToSend(pending: PendingSettings): AddonId[] {
	return Object.keys(pending).sort();
}

/** The ids whose pending settings cannot be sent: the draft is not valid. */
export function invalidSettings(pending: PendingSettings): AddonId[] {
	return settingsToSend(pending).filter((id) => pending[id].body === null);
}

/** Why one component's settings were not saved, for its form. */
export type SettingsFailure =
	| { kind: 'session' }
	| { kind: 'fields'; fields: FieldErrors }
	| { kind: 'gone' }
	| { kind: 'network' }
	/** #329: the confirmation window was closed. */
	| { kind: 'cancelled' }
	| { kind: 'other' };

export function settingsFailure(error: unknown): SettingsFailure {
	if (!(error instanceof ApiError)) return { kind: 'other' };
	if (error.status === 401) return { kind: 'session' };
	if (error.code === 'cancelled') return { kind: 'cancelled' };
	if (error.code === 'validation' && error.fields)
		return { kind: 'fields', fields: error.fields };
	if (
		error.code === 'addon_not_found' ||
		error.code === 'addon_not_added' ||
		error.code === 'addon_not_configurable'
	) {
		return { kind: 'gone' };
	}
	if (error.code === 'network') return { kind: 'network' };
	return { kind: 'other' };
}

/** A card's state as an erase's `from` names it: added (in error or waiting for Tools too), or not. */
export function fromOf(addon: Pick<AdminAddon, 'state'>): 'added' | 'removed' {
	return isAdded(addon) ? 'added' : 'removed';
}

/**
 * Forgets the choices the server's list already satisfies (added when it is
 * added, removed when it is not, erased when nothing is left: state null),
 * those whose addon is gone, and an erase chosen on a removed card that is
 * added again, or on a card added again since (another `addedAt`: added,
 * filled and removed again), by another administrator or the orrby command:
 * erasing now would delete what was added since. After a save that stopped half way,
 * what is left is exactly what still has to be done: an erase whose
 * component ended up removed with its data still there stays pending, its
 * `from` now `removed` (the removal ran, nothing was added).
 */
export function settle(pending: PendingAddons, addons: readonly AdminAddon[]): PendingAddons {
	const next: Record<AddonId, Choice> = {};
	for (const [id, choice] of Object.entries(pending)) {
		const addon = addons.find((a) => a.id === id);
		if (!addon || done(choice, addon)) continue;
		if (choice.action === 'remove' && choice.data === 'erase') {
			if (choice.from === 'removed' && isAdded(addon)) continue;
			if (choice.addedAt !== addon.addedAt) continue;
			next[id] = { ...choice, from: fromOf(addon) };
			continue;
		}
		next[id] = choice;
	}
	return next;
}

/** The erases that `settle` drops: done (nothing left), or their card added again since. */
export function droppedErases(
	pending: PendingAddons,
	addons: readonly AdminAddon[]
): { erased: AdminAddon[]; addedAgain: AdminAddon[] } {
	const kept = settle(pending, addons);
	const out = { erased: [] as AdminAddon[], addedAgain: [] as AdminAddon[] };
	for (const [id, choice] of Object.entries(pending)) {
		const addon = addons.find((a) => a.id === id);
		if (!addon || kept[id] || choice.action !== 'remove' || choice.data !== 'erase') continue;
		(addon.state === null ? out.erased : out.addedAgain).push(addon);
	}
	return out;
}

function done(choice: Choice, addon: AdminAddon): boolean {
	if (choice.action === 'add') return isAdded(addon);
	if (choice.data === 'erase') return addon.state === null;
	return !isAdded(addon);
}

/**
 * The body of POST /admin/addons/apply: every pending change, in one call.
 * The adds come first, then the removals, each in order of id: the server
 * applies them in this order.
 */
export function buildRequest(pending: PendingAddons): ApplyAddonsRequest {
	const ids = Object.keys(pending).sort();
	const changes: AddonChange[] = [];
	for (const wanted of ['add', 'remove'] as const) {
		for (const id of ids) {
			const choice = pending[id];
			if (choice.action !== wanted) continue;
			if (choice.action === 'add') changes.push({ id, action: 'add' });
			else if (choice.data === 'erase') {
				changes.push({
					id,
					action: 'remove',
					data: 'erase',
					confirmName: choice.confirmName,
					from: choice.from,
					...(choice.addedAt === null ? {} : { addedAt: choice.addedAt })
				});
			} else changes.push({ id, action: 'remove', data: 'keep' });
		}
	}
	return { changes };
}

/** How long the page waits before it reads the list again while the Tools service is being checked. */
export const TOOLS_POLL_MS = 2000;
/** How many times it does, in a row: after that it keeps the last state and says to reload (a check can last 15 s). */
export const TOOLS_POLL_MAX = 10;

/**
 * Whether the page reads the list again: the server answered without waiting
 * for the check of the Tools service (`toolsChecking`), and fewer than
 * `max` reads in a row have been made for it (#344).
 */
export function shouldPollTools(
	list: Pick<AdminAddonsResponse, 'toolsChecking'> | null,
	polled: number,
	max: number = TOOLS_POLL_MAX
): boolean {
	return list !== null && list.toolsChecking && polled < max;
}

/** What a card shows next to its name. */
export type CardStatus =
	| 'running'
	| 'error'
	| 'waiting_tools'
	| 'removed'
	| 'available'
	| 'will_add'
	| 'will_remove'
	| 'will_erase'
	/** Running, with settings changed and not saved yet. */
	| 'will_configure';

export function cardStatus(
	addon: AdminAddon,
	pending: PendingAddons,
	settings: PendingSettings = noSettings,
	access: PendingAccess = noAccess
): CardStatus {
	const choice = pending[addon.id];
	if (choice?.action === 'add') return 'will_add';
	if (choice?.action === 'remove') return choice.data === 'erase' ? 'will_erase' : 'will_remove';
	if (addon.state === 'added') {
		return addon.id in settings || addon.id in access ? 'will_configure' : 'running';
	}
	if (addon.state === 'error') return 'error';
	if (addon.state === 'waiting_tools') return 'waiting_tools';
	if (addon.state === 'removed') return 'removed';
	return 'available';
}

/**
 * Which list a card sits in. A removal pending keeps the card under "Added"
 * until it is saved; an add pending keeps it under "Available".
 */
export function split(addons: readonly AdminAddon[]): {
	added: AdminAddon[];
	available: AdminAddon[];
} {
	return {
		added: addons.filter((a) => isAdded(a)),
		available: addons.filter((a) => !isAdded(a))
	};
}

/** Why a save did not go through, for the message under the page title. */
export type SaveFailure =
	| { kind: 'session' }
	| { kind: 'busy' }
	| { kind: 'mismatch' }
	| { kind: 'not_found' }
	/**
	 * 409 addon_no_data: an erase of a component erased already (another
	 * admin, the command, or an earlier save whose answer was lost); `names`
	 * are those whose erase the list read again found done.
	 */
	| { kind: 'no_data'; names: string[] }
	/**
	 * 409 addon_changed: a component added or removed since its erase was
	 * chosen; `names` are those whose erase the list read again cancelled.
	 */
	| { kind: 'changed'; names: string[] }
	/** 409 addon_unknown_tables: tables named like a component to erase that it does not own. */
	| { kind: 'unknown_tables' }
	| { kind: 'bad_request' }
	/** 409 addon_one_directory (1.11.0): the AD/LDAP directory and Entra ID are never added together. */
	| { kind: 'one_directory' }
	/** Settings not saved: a draft not valid (nothing was sent) or refused by the server; the fields say which. */
	| { kind: 'settings' }
	/** A "Who can use it" list was not saved: nothing else was sent; its card says why. */
	| { kind: 'access' }
	/** 500: the server says which step failed and what was done; shown as is. */
	| { kind: 'server'; message: string }
	| { kind: 'network' }
	/**
	 * An erase asks a recent confirmation (403 `confirm_required`, owner's
	 * decision, 2026-12-03) and its window was closed: nothing was sent
	 * again, nothing changed, the choices stay.
	 */
	| { kind: 'cancelled' }
	| { kind: 'other' };

export function saveFailure(error: unknown): SaveFailure {
	if (!(error instanceof ApiError)) return { kind: 'other' };
	if (error.status === 401) return { kind: 'session' };
	if (error.code === 'cancelled') return { kind: 'cancelled' };
	if (error.code === 'addon_busy') return { kind: 'busy' };
	if (error.code === 'addon_one_directory') return { kind: 'one_directory' };
	if (error.code === 'addon_confirm_mismatch') return { kind: 'mismatch' };
	if (error.code === 'addon_not_found') return { kind: 'not_found' };
	if (error.code === 'addon_no_data') return { kind: 'no_data', names: [] };
	if (error.code === 'addon_changed') return { kind: 'changed', names: [] };
	if (error.code === 'addon_unknown_tables') return { kind: 'unknown_tables' };
	if (error.code === 'bad_request') return { kind: 'bad_request' };
	if (error.code === 'network') return { kind: 'network' };
	if (error.status >= 500 && error.message.trim() !== '') {
		return { kind: 'server', message: error.message };
	}
	return { kind: 'other' };
}

/*
 * Who can use a component (#78, 1.7.0): a draft per component that serves
 * people, kept by the page like the settings. "Save" sends it
 * (PUT /admin/addons/{id}/access) BEFORE the adds and the removals, so a
 * component added with a list is never open to everyone, even for an
 * instant (contract, difference 6). A draft equal to what is stored is not
 * pending: nothing is sent for a card nobody touched.
 */

/** The accounts and groups of one rule together (the server refuses more). */
export const MAX_ACCESS_ENTRIES = 200;

/** A rule being edited: the lists keep their names, and survive a switch to "Everyone" (they are not sent then). */
export interface AccessDraft {
	everyone: boolean;
	users: AddonAccessPerson[];
	groups: AddonAccessGroup[];
}

export type PendingAccess = Readonly<Record<AddonId, AccessDraft>>;

export const noAccess: PendingAccess = {};

/**
 * A card shows the block when it serves people and is added, or is being
 * added. It decides by `audience`, never by `access`: a component of the
 * people whose list could not be read (`access` null, after a save) still has
 * its block, which says so (D-1).
 */
export function showsAccess(addon: AdminAddon, status: CardStatus): boolean {
	if (addon.audience !== 'people') return false;
	return (
		status === 'will_add' ||
		(isAdded(addon) && status !== 'will_remove' && status !== 'will_erase')
	);
}

/** What is stored, as a draft. */
export function accessDraftOf(access: AddonAccess): AccessDraft {
	return { everyone: access.everyone, users: access.users, groups: access.groups };
}

/** The body of PUT /admin/addons/{id}/access: "Everyone" sends no entry (the server refuses both). */
export function accessRequest(draft: AccessDraft): AddonAccessRequest {
	return draft.everyone
		? { everyone: true, users: [], groups: [] }
		: {
				everyone: false,
				users: draft.users.map((u) => u.id),
				groups: draft.groups.map((g) => g.id)
			};
}

/** How many accounts and groups the draft lists (what the limit counts). */
export function accessEntries(draft: AccessDraft): number {
	return draft.users.length + draft.groups.length;
}

function sameIds(a: readonly { id: number }[], b: readonly { id: number }[]): boolean {
	return a.length === b.length && a.every((x) => b.some((y) => y.id === x.id));
}

/** Both draft the same rule: the same mode, and, when chosen, the same accounts and groups. */
export function sameAccess(a: AccessDraft, b: AccessDraft): boolean {
	if (a.everyone !== b.everyone) return false;
	return a.everyone || (sameIds(a.users, b.users) && sameIds(a.groups, b.groups));
}

/** The block tells the page its draft: the new one replaces the old, null or one equal to what is stored drops it. Same object when nothing changes. */
export function setAccess(
	pending: PendingAccess,
	addon: Pick<AdminAddon, 'id' | 'access'>,
	draft: AccessDraft | null
): PendingAccess {
	if (
		draft === null ||
		(addon.access !== null && sameAccess(draft, accessDraftOf(addon.access)))
	) {
		return dropAccess(pending, addon.id);
	}
	return { ...pending, [addon.id]: draft };
}

export function dropAccess(pending: PendingAccess, id: AddonId): PendingAccess {
	if (!(id in pending)) return pending;
	const next = { ...pending };
	delete next[id];
	return next;
}

/** The ids with a pending list, in the order they are sent. */
export function accessToSend(pending: PendingAccess): AddonId[] {
	return Object.keys(pending).sort();
}

/** The draft with a group or an account added; the same draft when it is there already or the limit is reached. */
export function addEntry(
	draft: AccessDraft,
	entry: { kind: 'user'; person: AddonAccessPerson } | { kind: 'group'; group: AddonAccessGroup }
): AccessDraft {
	if (accessEntries(draft) >= MAX_ACCESS_ENTRIES) return draft;
	if (entry.kind === 'user') {
		if (draft.users.some((u) => u.id === entry.person.id)) return draft;
		return { ...draft, everyone: false, users: [...draft.users, entry.person] };
	}
	if (draft.groups.some((g) => g.id === entry.group.id)) return draft;
	return { ...draft, everyone: false, groups: [...draft.groups, entry.group] };
}

export function removeEntry(draft: AccessDraft, kind: 'user' | 'group', id: number): AccessDraft {
	return kind === 'user'
		? { ...draft, users: draft.users.filter((u) => u.id !== id) }
		: { ...draft, groups: draft.groups.filter((g) => g.id !== id) };
}

/** Why a list was not saved, for its card. */
export type AccessFailure =
	| { kind: 'session' }
	/** 400 `addon_for_server`: this component serves the server, it has no list. */
	| { kind: 'gone' }
	/** 404 `addon_not_found`: this Orrby does not know the component (any more). */
	| { kind: 'not_found' }
	/** 422 `validation`: an account or a group that does not exist any more. */
	| { kind: 'unknown' }
	/** 422 `validation`: more than 200 entries. */
	| { kind: 'too_many' }
	| { kind: 'network' }
	/** The confirmation window was closed (#329). */
	| { kind: 'cancelled' }
	| { kind: 'other' };

export function accessFailure(error: unknown): AccessFailure {
	if (!(error instanceof ApiError)) return { kind: 'other' };
	if (error.status === 401) return { kind: 'session' };
	if (error.code === 'cancelled') return { kind: 'cancelled' };
	if (error.code === 'addon_not_found') return { kind: 'not_found' };
	if (error.code === 'addon_for_server') return { kind: 'gone' };
	if (error.code === 'validation') {
		if (error.fields?.entries === 'too_many') return { kind: 'too_many' };
		if (error.fields?.users === 'unknown' || error.fields?.groups === 'unknown') {
			return { kind: 'unknown' };
		}
	}
	if (error.code === 'network') return { kind: 'network' };
	return { kind: 'other' };
}
