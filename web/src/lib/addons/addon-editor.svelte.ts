import { toast } from 'svelte-sonner';
import { api, type AdminAddon } from '#lib/api/index.ts';
import type { AddonId } from '#lib/api/types.ts';
import { session } from '#lib/auth/session.svelte.ts';
import { pending } from '#lib/forms/pending.svelte.ts';
import * as m from '#lib/paraglide/messages.js';
import type { AddonsList } from './admin-list.svelte.ts';
import {
	accessFailure,
	accessRequest,
	accessToSend,
	buildRequest,
	cancelChoice,
	cardStatus,
	countChanges,
	dropAccess,
	dropSettings,
	droppedErases,
	emptyPending,
	invalidSettings,
	isAdded,
	noAccess,
	noSettings,
	saveFailure,
	setAccess,
	setRemove,
	setSettings,
	settingsFailure,
	settingsToSend,
	settle,
	toggleAdd,
	type AccessDraft,
	type PendingAccess,
	type PendingAddons,
	type PendingSettings,
	type SaveFailure,
	type SettingsChange,
	type SettingsRefusal
} from './model.ts';
import { textOf } from './text.ts';

/** What an editor may mark: an add, a removal of an added component, an erase of a removed one's data. */
export type EditorAction = 'add' | 'remove' | 'erase';

/**
 * The components an editor holds changes for, and what it may do to them:
 * the catalogue takes every id and only adds, the page of a component takes
 * its own id only. A change outside the scope is ignored, never sent.
 */
export interface EditorScope {
	ids: (id: AddonId) => boolean;
	actions: readonly EditorAction[];
}

/** The action a removal dialog's answer stands for: removing an added component, or erasing a removed one's data. */
function removalAction(addon: AdminAddon): EditorAction {
	return isAdded(addon) ? 'remove' : 'erase';
}

/** Only the entries of a record whose key the scope takes. */
function within<T>(record: Readonly<Record<AddonId, T>>, ids: (id: AddonId) => boolean) {
	return Object.fromEntries(Object.entries(record).filter(([id]) => ids(id))) as Readonly<
		Record<AddonId, T>
	>;
}

/*
 * The pending changes of a page of Administration > Components, and their
 * save. "Add" and "Remove" only mark a change; the settings of a component
 * (its form) and "Who can use it" (#78) are pending changes too. Save sends,
 * in this order: the lists of who can use a component FIRST
 * (PUT /admin/addons/{id}/access: a component added with a list is never
 * open to everyone, even for an instant), then the adds and the removals in
 * one call (POST /admin/addons/apply), then the settings
 * (PUT /admin/addons/{id}/settings). A draft not valid stops everything
 * before any call, a list refused stops before anything is added, and a
 * failed apply sends no settings. Removing a component drops its pending
 * settings and list. Only what the scope takes is held and sent.
 */
export class AddonEditor {
	choices = $state.raw<PendingAddons>(emptyPending);
	failure = $state<SaveFailure | null>(null);
	/** The settings forms' drafts that differ from what is stored. */
	settings = $state.raw<PendingSettings>(noSettings);
	/** What the server refused per component, shown by its form. */
	refusals = $state.raw<Record<string, SettingsRefusal>>({});
	/** Goes up for a component when its form has to read its settings again (saved, or dropped). */
	generations = $state.raw<Record<string, number>>({});
	/** The "Who can use it" drafts that differ from what is stored. */
	access = $state.raw<PendingAccess>(noAccess);
	/**
	 * The last list edited per component, kept even when it equals what is
	 * stored (switching to "Everyone" drops the draft, not the entries chosen),
	 * and when its component is marked for removal (Undo gives the draft back).
	 */
	kept = $state.raw<PendingAccess>(noAccess);
	/** Why the server refused a list, per component, as a sentence for its card. */
	accessRefusals = $state.raw<Record<string, string>>({});
	/** The component whose removal (or erase) dialog is open. */
	removing = $state<AdminAddon | null>(null);

	/** The changes not saved yet: choices, settings and lists. */
	readonly total = $derived(
		countChanges(this.choices) +
			settingsToSend(this.settings).length +
			accessToSend(this.access).length
	);

	readonly #list: AddonsList;
	readonly #scope: EditorScope;

	constructor(list: AddonsList, scope: EditorScope) {
		this.#list = list;
		this.#scope = scope;
	}

	#takes(id: AddonId): boolean {
		return this.#scope.ids(id);
	}

	#may(action: EditorAction): boolean {
		return this.#scope.actions.includes(action);
	}

	/**
	 * Reads the list again after a refused or half done save; what is already
	 * done is not pending any more, nor an erase whose card was added again.
	 * Returns the erases dropped, for the message (null when the read failed).
	 */
	async reread(): Promise<ReturnType<typeof droppedErases> | null> {
		const list = await this.#list.reread();
		if (!list) return null;
		const dropped = droppedErases(this.choices, list.addons);
		this.choices = settle(this.choices, list.addons);
		return dropped;
	}

	/** Applies the adds and the removals; true when it went through. */
	async #applyChoices(): Promise<boolean> {
		this.#list.resetPolls();
		try {
			this.#list.list = await api.applyAddons(
				buildRequest(within(this.choices, (id) => this.#takes(id)))
			);
			this.choices = emptyPending;
			this.kept = noAccess;
			void session.refreshAddons();
			return true;
		} catch (error) {
			const why = saveFailure(error);
			if (why.kind === 'session') {
				await this.#list.expired();
				return false;
			}
			this.failure = why;
			// A refused save changed nothing and a busy one lost nothing: the choices stay.
			// After a half done one, the list tells what is done; the rest stays pending.
			// A confirmation given up sent nothing again: the choices stay as they are.
			if (why.kind !== 'busy' && why.kind !== 'network' && why.kind !== 'cancelled') {
				const dropped = await this.reread();
				if (why.kind === 'changed' && dropped) {
					this.failure = { kind: 'changed', names: namesOf(dropped.addedAgain) };
				}
				// Erased already (elsewhere, or by a save whose answer was lost): named.
				if (why.kind === 'no_data' && dropped) {
					this.failure = { kind: 'no_data', names: namesOf(dropped.erased) };
				}
			}
			if (why.kind === 'server' || why.kind === 'not_found') void session.refreshAddons();
			return false;
		}
	}

	#refuse(id: string, refusal: SettingsRefusal) {
		this.refusals = { ...this.refusals, [id]: refusal };
	}

	/**
	 * Sends the pending lists of who can use a component, one after the other,
	 * before anything is added. The first one refused stops everything: its
	 * card says why, nothing else was sent, what went through is not pending
	 * any more. True when all went through.
	 */
	async #saveAccess(): Promise<boolean> {
		let savedAny = false;
		try {
			return await this.#sendAccess(() => (savedAny = true));
		} finally {
			// A rule saved may leave this administrator out: the menu reads again, even if another list failed (W-2).
			if (savedAny && !this.#list.gone) void session.refreshAddons();
		}
	}

	async #sendAccess(saved: () => void): Promise<boolean> {
		for (const id of accessToSend(this.access).filter((id) => this.#takes(id))) {
			try {
				const stored = await api.saveAddonAccess(id, accessRequest(this.access[id]));
				saved();
				this.access = dropAccess(this.access, id);
				this.kept = dropAccess(this.kept, id);
				// The card shows what the server stored: the names and the count.
				const list = this.#list.list;
				if (list) {
					this.#list.list = {
						...list,
						addons: list.addons.map((a) =>
							a.id === id ? { ...a, access: stored.access } : a
						)
					};
				}
			} catch (error) {
				const why = accessFailure(error);
				if (why.kind === 'session') {
					await this.#list.expired();
					return false;
				}
				if (why.kind === 'cancelled') {
					this.failure = { kind: 'cancelled' };
					return false;
				}
				this.failure = { kind: 'access' };
				this.accessRefusals = {
					...this.accessRefusals,
					[id]:
						why.kind === 'unknown'
							? m.addons_access_err_unknown()
							: why.kind === 'too_many'
								? m.addons_access_err_too_many()
								: why.kind === 'gone'
									? m.addons_access_err_gone()
									: why.kind === 'not_found'
										? m.addons_access_err_not_found()
										: why.kind === 'network'
											? m.err_network()
											: m.addons_access_err_generic()
				};
				return false;
			}
		}
		return true;
	}

	/**
	 * Sends the pending settings, one component after the other. What is
	 * refused stays pending, its form shows why; true when all went through.
	 */
	async #saveSettings(): Promise<boolean> {
		let all = true;
		for (const id of settingsToSend(this.settings).filter((id) => this.#takes(id))) {
			const change = this.settings[id];
			if (!change.body) continue;
			try {
				await api.saveAddonSettings(id, change.body);
				await change.after?.();
				this.settings = dropSettings(this.settings, id);
				this.generations = { ...this.generations, [id]: (this.generations[id] ?? 0) + 1 };
			} catch (error) {
				const why = settingsFailure(error);
				if (why.kind === 'session') {
					await this.#list.expired();
					return false;
				}
				all = false;
				this.failure = { kind: 'settings' };
				if (why.kind === 'fields') this.#refuse(id, { fields: why.fields });
				else if (why.kind === 'gone') this.#refuse(id, { note: m.addons_settings_gone() });
				else if (why.kind === 'network') this.#refuse(id, { note: m.err_network() });
				else if (why.kind === 'cancelled') {
					// The next component would ask again: stop here, all stay pending.
					this.#refuse(id, { note: m.confirm_cancelled_note() });
					return false;
				} else this.#refuse(id, { note: m.addon_history_settings_save_error() });
			}
		}
		return all;
	}

	/**
	 * Sends the lists of who can use a component first, then applies the adds
	 * and removals, then the settings: a draft not valid stops everything
	 * before any call (its form shows the fields), a list refused stops
	 * before anything is added, and a failed apply sends no settings, the page
	 * said what failed.
	 */
	async save(): Promise<boolean> {
		if (!this.#list.list || this.total === 0) return true;
		this.failure = null;
		this.refusals = {};
		this.accessRefusals = {};
		const invalid = invalidSettings(this.settings);
		if (invalid.length > 0) {
			for (const id of invalid) this.#refuse(id, { fields: this.settings[id].errors });
			this.failure = { kind: 'settings' };
			return false;
		}
		const choicesCount = countChanges(this.choices);
		const listsCount = accessToSend(this.access).length;
		if (listsCount > 0 && !(await this.#saveAccess())) return false;
		if (choicesCount > 0 && !(await this.#applyChoices())) return false;
		if (!(await this.#saveSettings())) return false;
		toast.success(
			choicesCount > 0 || listsCount > 0 ? m.addons_saved() : m.addon_history_settings_saved()
		);
		return true;
	}

	discard() {
		this.choices = emptyPending;
		// The forms read their settings again: their drafts are dropped.
		for (const id of settingsToSend(this.settings)) {
			this.generations = { ...this.generations, [id]: (this.generations[id] ?? 0) + 1 };
		}
		this.settings = noSettings;
		this.refusals = {};
		this.access = noAccess;
		this.kept = noAccess;
		this.accessRefusals = {};
		this.failure = null;
	}

	/** An access block tells the page its draft: the page keeps it only while it differs from what is stored. */
	setList(addon: AdminAddon, draft: AccessDraft) {
		if (!this.#takes(addon.id)) return;
		// What was edited stays in memory, even when the page drops it for equalling what is stored.
		this.kept = { ...this.kept, [addon.id]: draft };
		const next = setAccess(this.access, addon, draft);
		if (next === this.access) return;
		const added = !(addon.id in this.access);
		this.access = next;
		// Changing the list again clears what was refused.
		if (addon.id in this.accessRefusals) {
			this.accessRefusals = Object.fromEntries(
				Object.entries(this.accessRefusals).filter(([key]) => key !== addon.id)
			);
		}
		if (added) pending.nudge();
	}

	/** A settings form tells what it holds: a pending change of the page, or nothing. */
	configure(id: AddonId, change: SettingsChange | null) {
		if (!this.#takes(id)) return;
		const next = setSettings(this.settings, id, change);
		if (next === this.settings) return;
		const added = !(id in this.settings);
		this.settings = next;
		// Typing again clears what was refused.
		if (id in this.refusals) {
			this.refusals = Object.fromEntries(
				Object.entries(this.refusals).filter(([key]) => key !== id)
			);
		}
		if (added) pending.nudge();
	}

	/**
	 * Undo: an add that is cancelled takes its list draft with it (the block is
	 * gone, and a "nobody" rule must not be sent for a component never added);
	 * a removal that is cancelled gives the list draft back.
	 */
	undo(addon: AdminAddon) {
		if (!this.#takes(addon.id)) return;
		const was = cardStatus(addon, this.choices, this.settings, this.access);
		this.choices = cancelChoice(this.choices, addon.id);
		if (was === 'will_add') {
			this.access = dropAccess(this.access, addon.id);
			this.kept = dropAccess(this.kept, addon.id);
		} else if (addon.id in this.kept) {
			this.access = setAccess(this.access, addon, this.kept[addon.id]);
		}
		pending.nudge();
	}

	/** "Add", or "Undo" of a pending add (the same button). */
	add(addon: AdminAddon) {
		if (!this.#takes(addon.id) || !this.#may('add')) return;
		this.choices = toggleAdd(this.choices, addon);
		pending.nudge();
	}

	/** Marks a component for the removal (or erase) dialog; false when the scope does not take it. */
	askRemove(addon: AdminAddon): boolean {
		if (!this.#takes(addon.id) || !this.#may(removalAction(addon))) return false;
		this.removing = addon;
		return true;
	}

	/** The removal dialog's answer, for the component in `removing`. */
	confirmRemove(data: 'keep' | 'erase', typed: string) {
		const removing = this.removing;
		if (!removing || !this.#takes(removing.id) || !this.#may(removalAction(removing))) return;
		const next = setRemove(this.choices, removing, data, typed);
		// Its form goes away with the choice: its settings are not kept.
		if (next !== this.choices) {
			this.settings = dropSettings(this.settings, removing.id);
			this.access = dropAccess(this.access, removing.id);
		}
		this.choices = next;
		pending.nudge();
	}
}

/** The translated names of the components, for a message. */
function namesOf(addons: AdminAddon[]) {
	return addons.map((a) => textOf(a.nameKey, a.id));
}
