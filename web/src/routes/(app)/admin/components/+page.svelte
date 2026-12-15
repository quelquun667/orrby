<script lang="ts">
	import CircleAlertIcon from '@lucide/svelte/icons/circle-alert';
	import { tick } from 'svelte';
	import { toast } from 'svelte-sonner';
	import { goto } from '$app/navigation';
	import { resolve } from '$app/paths';
	import { api, ApiError, type AdminAddon, type AdminAddonsResponse } from '#lib/api/index.ts';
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
		entraGate,
		emptyPending,
		invalidSettings,
		noAccess,
		noSettings,
		saveFailure,
		setAccess,
		setRemove,
		setSettings,
		settingsFailure,
		settingsToSend,
		settle,
		shouldPollTools,
		split,
		TOOLS_POLL_MS,
		showsAccess,
		toggleAdd,
		type AccessDraft,
		type PendingAccess,
		type PendingAddons,
		type PendingSettings,
		type SaveFailure,
		type SettingsChange,
		type SettingsRefusal
	} from '#lib/addons/model.ts';
	import { settingsFormFor } from '#lib/addons/registry.ts';
	import { textOf } from '#lib/addons/text.ts';
	import { session } from '#lib/auth/session.svelte.ts';
	import AddonAccessBlock from '#lib/components/admin/AddonAccessBlock.svelte';
	import AddonCard from '#lib/components/admin/AddonCard.svelte';
	import AddonRemoveDialog from '#lib/components/admin/AddonRemoveDialog.svelte';
	import ToolsUnneeded from '#lib/components/admin/ToolsUnneeded.svelte';
	import { Button } from '#lib/components/ui/button/index.ts';
	import { Skeleton } from '#lib/components/ui/skeleton/index.ts';
	import { pending } from '#lib/forms/pending.svelte.ts';
	import SaveBar from '#lib/forms/SaveBar.svelte';
	import * as m from '#lib/paraglide/messages.js';

	/*
	 * Administration > Components: the components compiled into Orrby, those
	 * that are added and those that are available. "Add" and "Remove" only
	 * mark a change; the "Save" bar applies all of them in one call
	 * (POST /admin/addons/apply), and leaving with changes opens the leave
	 * dialog, as on the other settings pages. The settings of a component
	 * (its form under the card) are pending changes too: "Save" sends them
	 * (PUT /admin/addons/{id}/settings) after the adds and the removals. "Who can
	 * use it" (#78) is a pending change too, and its lists are sent FIRST
	 * (PUT /admin/addons/{id}/access), before the adds: a component added with a
	 * list is never open to everyone, even for an instant. Only a
	 * running component has a form, so there is nothing to order between a
	 * component added and its settings in the same save; removing a component
	 * drops its pending settings. Removing asks what becomes of
	 * the data (keep, or erase after typing the identifier). A component
	 * removed with its data kept can have it erased later, through the same
	 * dialog (#173).
	 */
	let status = $state<'loading' | 'ready' | 'error'>('loading');
	let list = $state<AdminAddonsResponse | null>(null);
	let choices = $state.raw<PendingAddons>(emptyPending);
	let failure = $state<SaveFailure | null>(null);
	/** The settings forms' drafts that differ from what is stored. */
	let settings = $state.raw<PendingSettings>(noSettings);
	/** What the server refused per component, shown by its form. */
	let refusals = $state.raw<Record<string, SettingsRefusal>>({});
	/** Goes up for a component when its form has to read its settings again (saved, or dropped). */
	let generations = $state.raw<Record<string, number>>({});

	/** The "Who can use it" drafts that differ from what is stored. */
	let access = $state.raw<PendingAccess>(noAccess);
	/**
	 * The last list edited per component, kept even when it equals what is
	 * stored (switching to "Everyone" drops the draft, not the entries chosen),
	 * and when its component is marked for removal (Undo gives the draft back).
	 */
	let kept = $state.raw<PendingAccess>(noAccess);
	/** Why the server refused a list, per component, as a sentence for its card. */
	let accessRefusals = $state.raw<Record<string, string>>({});

	let removing = $state<AdminAddon | null>(null);
	let removeOpen = $state(false);

	const addons = $derived(list?.addons ?? []);
	const lists = $derived(split(addons));
	const total = $derived(
		countChanges(choices) + settingsToSend(settings).length + accessToSend(access).length
	);

	/** The session is gone: set once, so the calls still in flight say it only once. */
	let gone = false;
	async function expired() {
		if (gone) return;
		gone = true;
		const lost = total > 0;
		pending.abandon();
		session.expire();
		if (lost) toast.error(m.admin_session_expired());
		await goto(resolve('/login'));
	}

	/**
	 * The server answers with the last known state of the Tools service and
	 * says when it is still checking it (#344): the page reads the list again
	 * after a short delay, a bounded number of times, then keeps the last state.
	 */
	let polls = 0;
	/** The reads are used up and the check still did not answer: the cards say to reload. */
	let stalled = $state(false);
	/** What the page announces to a screen reader about the check, "" before any. */
	let toolsAnnouncement = $state('');
	let wasChecking = false;

	function resetPolls() {
		polls = 0;
		stalled = false;
	}

	$effect(() => {
		if (!list) return;
		if (list.toolsChecking) {
			wasChecking = true;
			toolsAnnouncement = m.addons_tools_status_checking();
		} else if (wasChecking) {
			wasChecking = false;
			toolsAnnouncement = list.toolsAvailable
				? m.addons_tools_status_ready()
				: m.addons_tools_status_down();
		}
	});

	$effect(() => {
		if (!shouldPollTools(list, polls)) {
			stalled = list?.toolsChecking === true;
			return;
		}
		const timer = setTimeout(() => void poll(), TOOLS_POLL_MS);
		return () => clearTimeout(timer);
	});

	async function poll() {
		polls++;
		const seen = list;
		try {
			const next = await api.adminAddons();
			// A save or a reread answered meanwhile: its list is newer.
			if (list === seen) list = next;
		} catch (error) {
			if (error instanceof ApiError && error.status === 401) await expired();
			// Any other failure keeps the last state, and says to reload.
			else if (list === seen) stalled = true;
		}
	}

	async function load() {
		status = 'loading';
		resetPolls();
		try {
			list = await api.adminAddons();
			status = 'ready';
		} catch (error) {
			if (error instanceof ApiError && error.status === 401) await expired();
			else status = 'error';
		}
	}
	$effect(() => {
		void load();
	});

	/**
	 * Reads the list again after a refused or half done save; what is already
	 * done is not pending any more, nor an erase whose card was added again.
	 * Returns the erases dropped, for the message (null when the read failed).
	 */
	async function reread(): Promise<ReturnType<typeof droppedErases> | null> {
		resetPolls();
		try {
			list = await api.adminAddons();
			const dropped = droppedErases(choices, list.addons);
			choices = settle(choices, list.addons);
			return dropped;
		} catch (error) {
			if (error instanceof ApiError && error.status === 401) await expired();
			return null;
		}
	}

	/** The translated names of the components, for a message. */
	const namesOf = (addons: AdminAddon[]) => addons.map((a) => textOf(a.nameKey, a.id));

	/** Applies the adds and the removals; true when it went through. */
	async function applyChoices(): Promise<boolean> {
		resetPolls();
		try {
			list = await api.applyAddons(buildRequest(choices));
			choices = emptyPending;
			kept = noAccess;
			void session.refreshAddons();
			return true;
		} catch (error) {
			const why = saveFailure(error);
			if (why.kind === 'session') {
				await expired();
				return false;
			}
			failure = why;
			// A refused save changed nothing and a busy one lost nothing: the choices stay.
			// After a half done one, the list tells what is done; the rest stays pending.
			// A confirmation given up sent nothing again: the choices stay as they are.
			if (why.kind !== 'busy' && why.kind !== 'network' && why.kind !== 'cancelled') {
				const dropped = await reread();
				if (why.kind === 'changed' && dropped) {
					failure = { kind: 'changed', names: namesOf(dropped.addedAgain) };
				}
				// Erased already (elsewhere, or by a save whose answer was lost): named.
				if (why.kind === 'no_data' && dropped) {
					failure = { kind: 'no_data', names: namesOf(dropped.erased) };
				}
			}
			if (why.kind === 'server' || why.kind === 'not_found') void session.refreshAddons();
			return false;
		}
	}

	function refuse(id: string, refusal: SettingsRefusal) {
		refusals = { ...refusals, [id]: refusal };
	}

	/**
	 * Sends the pending lists of who can use a component, one after the other,
	 * before anything is added. The first one refused stops everything: its
	 * card says why, nothing else was sent, what went through is not pending
	 * any more. True when all went through.
	 */
	async function saveAccess(): Promise<boolean> {
		let savedAny = false;
		try {
			return await sendAccess(() => (savedAny = true));
		} finally {
			// A rule saved may leave this administrator out: the menu reads again, even if another list failed (W-2).
			if (savedAny && !gone) void session.refreshAddons();
		}
	}

	async function sendAccess(saved: () => void): Promise<boolean> {
		for (const id of accessToSend(access)) {
			try {
				const stored = await api.saveAddonAccess(id, accessRequest(access[id]));
				saved();
				access = dropAccess(access, id);
				kept = dropAccess(kept, id);
				// The card shows what the server stored: the names and the count.
				if (list) {
					list = {
						...list,
						addons: list.addons.map((a) =>
							a.id === id ? { ...a, access: stored.access } : a
						)
					};
				}
			} catch (error) {
				const why = accessFailure(error);
				if (why.kind === 'session') {
					await expired();
					return false;
				}
				if (why.kind === 'cancelled') {
					failure = { kind: 'cancelled' };
					return false;
				}
				failure = { kind: 'access' };
				accessRefusals = {
					...accessRefusals,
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
	async function saveSettings(): Promise<boolean> {
		let all = true;
		for (const id of settingsToSend(settings)) {
			const change = settings[id];
			if (!change.body) continue;
			try {
				await api.saveAddonSettings(id, change.body);
				await change.after?.();
				settings = dropSettings(settings, id);
				generations = { ...generations, [id]: (generations[id] ?? 0) + 1 };
			} catch (error) {
				const why = settingsFailure(error);
				if (why.kind === 'session') {
					await expired();
					return false;
				}
				all = false;
				failure = { kind: 'settings' };
				if (why.kind === 'fields') refuse(id, { fields: why.fields });
				else if (why.kind === 'gone') refuse(id, { note: m.addons_settings_gone() });
				else if (why.kind === 'network') refuse(id, { note: m.err_network() });
				else if (why.kind === 'cancelled') {
					// The next component would ask again: stop here, all stay pending.
					refuse(id, { note: m.confirm_cancelled_note() });
					return false;
				} else refuse(id, { note: m.addon_history_settings_save_error() });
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
	async function save() {
		if (!list || total === 0) return;
		failure = null;
		refusals = {};
		accessRefusals = {};
		const invalid = invalidSettings(settings);
		if (invalid.length > 0) {
			for (const id of invalid) refuse(id, { fields: settings[id].errors });
			failure = { kind: 'settings' };
			return;
		}
		const choicesCount = countChanges(choices);
		const listsCount = accessToSend(access).length;
		if (listsCount > 0 && !(await saveAccess())) return;
		if (choicesCount > 0 && !(await applyChoices())) return;
		if (!(await saveSettings())) return;
		toast.success(
			choicesCount > 0 || listsCount > 0 ? m.addons_saved() : m.addon_history_settings_saved()
		);
	}

	function discard() {
		choices = emptyPending;
		// The forms read their settings again: their drafts are dropped.
		for (const id of settingsToSend(settings)) {
			generations = { ...generations, [id]: (generations[id] ?? 0) + 1 };
		}
		settings = noSettings;
		refusals = {};
		access = noAccess;
		kept = noAccess;
		accessRefusals = {};
		failure = null;
	}

	/** An access block tells the page its draft: the page keeps it only while it differs from what is stored. */
	function setList(addon: AdminAddon, draft: AccessDraft) {
		// What was edited stays in memory, even when the page drops it for equalling what is stored.
		kept = { ...kept, [addon.id]: draft };
		const next = setAccess(access, addon, draft);
		if (next === access) return;
		const added = !(addon.id in access);
		access = next;
		// Changing the list again clears what was refused.
		if (addon.id in accessRefusals) {
			accessRefusals = Object.fromEntries(
				Object.entries(accessRefusals).filter(([key]) => key !== addon.id)
			);
		}
		if (added) pending.nudge();
	}

	/** A settings form tells what it holds: a pending change of the page, or nothing. */
	function configure(id: string, change: SettingsChange | null) {
		const next = setSettings(settings, id, change);
		if (next === settings) return;
		const added = !(id in settings);
		settings = next;
		// Typing again clears what was refused.
		if (id in refusals) {
			refusals = Object.fromEntries(Object.entries(refusals).filter(([key]) => key !== id));
		}
		if (added) pending.nudge();
	}

	/**
	 * Undo: an add that is cancelled takes its list draft with it (the block is
	 * gone, and a "nobody" rule must not be sent for a component never added);
	 * a removal that is cancelled gives the list draft back.
	 */
	function undo(addon: AdminAddon) {
		const was = cardStatus(addon, choices, settings, access);
		choices = cancelChoice(choices, addon.id);
		if (was === 'will_add') {
			access = dropAccess(access, addon.id);
			kept = dropAccess(kept, addon.id);
		} else if (addon.id in kept) {
			access = setAccess(access, addon, kept[addon.id]);
		}
		pending.nudge();
	}

	function add(addon: AdminAddon) {
		choices = toggleAdd(choices, addon);
		pending.nudge();
	}

	/** The button that opened the dialog. */
	let opener: HTMLElement | null = null;

	function askRemove(addon: AdminAddon) {
		opener = document.activeElement instanceof HTMLElement ? document.activeElement : null;
		removing = addon;
		removeOpen = true;
	}

	/**
	 * The dialog gives the focus back to the button that opened it. "Erase the
	 * data" of a removed card is gone once the erase is chosen: the focus then
	 * goes to the card's first button, which reads Undo.
	 */
	async function focusBack(event: Event) {
		const from = opener;
		const id = removing?.id;
		if (!from || !id || from.dataset.action !== 'erase') return;
		event.preventDefault();
		await tick();
		const card = document.querySelector<HTMLElement>(`[data-addon="${CSS.escape(id)}"]`);
		(from.isConnected ? from : card?.querySelector<HTMLElement>('button'))?.focus();
	}

	function confirmRemove(data: 'keep' | 'erase', typed: string) {
		if (!removing) return;
		const next = setRemove(choices, removing, data, typed);
		// Its form goes away with the choice: its settings are not kept.
		if (next !== choices) {
			settings = dropSettings(settings, removing.id);
			access = dropAccess(access, removing.id);
		}
		choices = next;
		pending.nudge();
	}

	$effect(() =>
		pending.register({
			get count() {
				return total;
			},
			save,
			discard
		})
	);
</script>

<section class="max-w-3xl" aria-labelledby="addons-title">
	<h2 id="addons-title" class="text-xl font-bold">{m.addons_title()}</h2>
	<p class="mt-1 text-muted-foreground">{m.addons_intro()}</p>
	<!-- Always there, so a screen reader announces what changes in it: the check of the Tools service, then its result (#344). -->
	<p class="sr-only" role="status" data-tools-status>{toolsAnnouncement}</p>

	{#if failure?.kind === 'cancelled'}
		<!-- Closing the confirmation is a choice, not a failure: a plain note, as the settings of this page and the other pages say it. -->
		<p
			role="status"
			data-failure="cancelled"
			class="mt-4 rounded-lg border border-border bg-secondary p-3 text-sm"
		>
			{m.confirm_cancelled_note()}
		</p>
	{:else if failure}
		<div
			role="alert"
			data-failure={failure.kind}
			class="mt-4 flex flex-col gap-1 rounded-lg border border-destructive/40 bg-destructive-soft p-3"
		>
			<p class="flex items-center gap-2 font-semibold text-destructive">
				<CircleAlertIcon class="size-4 shrink-0" aria-hidden="true" />
				{failure.kind === 'busy'
					? m.addons_save_busy_title()
					: m.addons_save_failed_title()}
			</p>
			{#if failure.kind === 'busy'}
				<p>{m.addons_save_busy()}</p>
			{:else if failure.kind === 'server'}
				<!-- The server's text is English only: a translated sentence comes first, then it as it is. -->
				<p>{m.addons_save_server()}</p>
				<p class="break-words whitespace-pre-line">{failure.message}</p>
				<p class="text-sm text-muted-foreground">{m.addons_save_failed_hint()}</p>
			{:else if failure.kind === 'mismatch'}
				<p>{m.addons_save_mismatch()}</p>
			{:else if failure.kind === 'not_found'}
				<p>{m.addons_save_not_found()}</p>
			{:else if failure.kind === 'no_data'}
				<p>
					{failure.names.length > 0
						? m.addons_save_no_data({ names: failure.names.join(', ') })
						: m.addons_save_no_data_other()}
				</p>
			{:else if failure.kind === 'changed'}
				<p>
					{failure.names.length > 0
						? m.addons_save_changed({ names: failure.names.join(', ') })
						: m.addons_save_changed_other()}
				</p>
			{:else if failure.kind === 'unknown_tables'}
				<p>{m.addons_save_unknown_tables()}</p>
			{:else if failure.kind === 'settings'}
				<p>{m.addons_save_settings()}</p>
			{:else if failure.kind === 'access'}
				<p>{m.addons_save_access()}</p>
			{:else if failure.kind === 'one_directory'}
				<p data-one-directory>{m.addon_one_directory()}</p>
			{:else if failure.kind === 'bad_request'}
				<p>{m.addons_save_bad_request()}</p>
			{:else if failure.kind === 'network'}
				<p>{m.err_network()}</p>
			{:else if failure.kind === 'other'}
				<p>{m.err_generic()}</p>
			{/if}
		</div>
	{/if}

	{#if status === 'loading'}
		<div class="mt-4 flex flex-col gap-3" aria-busy="true">
			<Skeleton class="h-28 w-full" />
			<Skeleton class="h-28 w-full" />
		</div>
	{:else if status === 'error' || !list}
		<div
			class="mt-4 flex flex-wrap items-center gap-3 rounded-lg border border-border-strong p-3"
		>
			<p role="alert" class="flex-1">{m.addons_load_error()}</p>
			<Button variant="secondary" size="sm" onclick={load}>{m.action_retry()}</Button>
		</div>
	{:else}
		{#if list.toolsUnneeded}
			<ToolsUnneeded />
		{/if}
		{#each [{ id: 'added', title: m.addons_added_title(), empty: m.addons_added_empty(), items: lists.added }, { id: 'available', title: m.addons_available_title(), empty: m.addons_available_empty(), items: lists.available }] as group (group.id)}
			<section class="mt-6" aria-labelledby="addons-{group.id}">
				<h3 id="addons-{group.id}" class="mb-2 text-lg font-bold">
					{group.title}
					<span class="font-normal text-muted-foreground tabular-nums">
						· {group.items.length}
					</span>
				</h3>
				{#if group.items.length === 0}
					<p
						class="rounded-lg border border-dashed border-border p-4 text-muted-foreground"
					>
						{group.empty}
					</p>
				{:else}
					<ul class="grid gap-3">
						{#each group.items as addon (addon.id)}
							<AddonCard
								{addon}
								status={cardStatus(addon, choices, settings, access)}
								busy={pending.saving}
								toolsChecking={list?.toolsChecking ?? false}
								toolsStalled={stalled}
								onadd={() => add(addon)}
								onremove={() => askRemove(addon)}
								onerase={() => askRemove(addon)}
								onundo={() => undo(addon)}
							>
								{@const shown = cardStatus(addon, choices, settings, access)}
								{@const loader =
									addon.state === 'added' ? settingsFormFor(addon.id) : undefined}
								<!-- Who can use it: for a component that serves people, added or being added. -->
								{#if showsAccess(addon, shown)}
									<AddonAccessBlock
										{addon}
										draft={access[addon.id] ?? null}
										kept={kept[addon.id] ?? null}
										onreload={() => void reread()}
										refusal={accessRefusals[addon.id] ?? null}
										disabled={pending.saving}
										onchange={(draft) => setList(addon, draft)}
									/>
								{/if}
								<!-- Its settings, loaded when the card shows them (never for Notes and video previews). -->
								{#if loader && (shown === 'running' || shown === 'will_configure')}
									<!-- `loader` does not depend on the choices: a new promise would mount the form again and lose its draft. -->
									{#await loader() then loaded}
										<loaded.default
											addonId={addon.id}
											onchange={(change) => configure(addon.id, change)}
											refusal={refusals[addon.id] ?? null}
											generation={generations[addon.id] ?? 0}
											disabled={pending.saving}
											directoryGate={entraGate(list.addons, choices)}
										/>
									{/await}
								{/if}
							</AddonCard>
						{/each}
					</ul>
				{/if}
			</section>
		{/each}
	{/if}
</section>

<AddonRemoveDialog
	bind:open={removeOpen}
	addon={removing}
	onconfirm={confirmRemove}
	oncloseautofocus={focusBack}
/>
<SaveBar />
