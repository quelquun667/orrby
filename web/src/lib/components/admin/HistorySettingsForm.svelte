<script lang="ts">
	import { untrack } from 'svelte';
	import { goto } from '$app/navigation';
	import { resolve } from '$app/paths';
	import { api, ApiError, type AddonId, type HistorySettings } from '#lib/api/index.ts';
	import { textOf } from '#lib/addons/text.ts';
	import type { SettingsChange, SettingsRefusal } from '#lib/addons/model.ts';
	import { session } from '#lib/auth/session.svelte.ts';
	import Field from '#lib/components/auth/Field.svelte';
	import { Button } from '#lib/components/ui/button/index.ts';
	import { Skeleton } from '#lib/components/ui/skeleton/index.ts';
	import Switch from '#lib/components/ui/switch/switch.svelte';
	import ChangedNote from '#lib/components/admin/ChangedNote.svelte';
	import {
		bodyOf,
		changed,
		draftOf,
		readSettings,
		validate,
		type SettingsDraft,
		type SettingsErrors
	} from '#lib/history/settings.ts';
	import { CHANGED_BORDER, plainField, type ChangedField } from '#lib/forms/changed-fields.ts';
	import * as m from '#lib/paraglide/messages.js';

	/*
	 * 1.13.0: one card, "Settings", with its anchor (`#reglages`).
	 *
	 * The settings of the version history, shown under its card on
	 * Administration > Components while it is added: how long old versions
	 * are kept, and the cap of the spaces without a quota. It loads them
	 * itself (GET /admin/addons/history/settings) but does not save them:
	 * what differs from what is stored goes up to the page (`onchange`), where
	 * it is a pending change like an add or a remove, sent by the page's
	 * "Save" bar. The page tells back what the server refused (`refusal`),
	 * shown under the field it names, and asks for a new read (`generation`)
	 * once the settings are saved or the changes dropped. The bounds are
	 * checked by the page's "Save", before any call.
	 */
	let {
		addonId,
		onchange = () => {},
		refusal = null,
		generation = 0,
		disabled = false
	}: {
		addonId: AddonId;
		/** The draft differs from what is stored (a change), or is equal to it (null). */
		onchange?: (change: SettingsChange | null) => void;
		/** What the server refused on the last save of this form. */
		refusal?: SettingsRefusal | null;
		/** Goes up when the page saved or dropped the changes: the settings are read again. */
		generation?: number;
		/** A save is running: the fields cannot change any more. */
		disabled?: boolean;
	} = $props();

	let status = $state<'loading' | 'ready' | 'error'>('loading');
	let saved = $state.raw<HistorySettings | null>(null);
	let draft = $state<SettingsDraft>({ retentionDays: '', capDefault: true, capGb: '' });
	let errors = $state<SettingsErrors & Record<string, string>>({});
	let note = $state<string | null>(null);

	async function expired() {
		session.expire();
		await goto(resolve('/login'));
	}

	/** Reads the stored settings; once the form shows them, a new read replaces them without the skeleton. */
	async function load() {
		if (saved === null) status = 'loading';
		try {
			const result = await api.addonSettings(addonId);
			// A new read drops what was refused; the first one keeps what the page already said.
			if (saved !== null) {
				errors = {};
				note = null;
			}
			saved = readSettings(result.settings);
			draft = draftOf(saved);
			status = 'ready';
		} catch (error) {
			if (error instanceof ApiError && error.status === 401) await expired();
			else if (saved === null) status = 'error';
		}
	}
	$effect(() => {
		void generation;
		untrack(() => void load());
	});

	/** The fields that differ from what is stored, with what they held before. */
	const changes = $derived.by((): Record<string, ChangedField> => {
		if (saved === null) return {};
		const was = draftOf(saved);
		const found: Record<string, ChangedField> = {};
		if (draft.retentionDays.trim() !== was.retentionDays)
			found.retentionDays = plainField(
				m.addon_history_settings_retention_label(),
				was.retentionDays
			);
		if (
			draft.capDefault !== was.capDefault ||
			(!draft.capDefault && draft.capGb.trim().replace(',', '.') !== was.capGb)
		)
			found.unquotedMaxBytes = plainField(
				m.addon_history_settings_cap_title(),
				was.capDefault ? m.addon_history_settings_cap_default() : was.capGb
			);
		return found;
	});
	const changedFields = $derived(Object.values(changes));
	const marked = (key: string) => (changes[key] ? CHANGED_BORDER : undefined);

	/** What the page keeps while the draft differs from what is stored. */
	$effect(() => {
		if (saved === null) return;
		const current = changed(draft, saved)
			? (() => {
					const found = validate(draft);
					return {
						body: Object.keys(found).length > 0 ? null : { ...bodyOf(draft) },
						errors: { ...found },
						changed: changedFields.map((f) => ({ ...f }))
					};
				})()
			: null;
		untrack(() => onchange(current));
	});

	/** What the page says the server refused. */
	$effect(() => {
		if (!refusal) return;
		errors = { ...refusal.fields };
		note = refusal.note ?? null;
	});

	/** The text of a refusal named by the server: an i18n key, or the generic one. */
	const problem = (key: string | undefined) =>
		key === undefined ? null : textOf(key, m.err_invalid());

	function edit(field: 'retentionDays' | 'unquotedMaxBytes') {
		delete errors[field];
		note = null;
	}
</script>

<section
	id="reglages"
	class="flex scroll-mt-4 flex-col gap-4 rounded-lg border border-border bg-card p-4 md:p-6"
	aria-labelledby="history-settings-title"
	data-settings="history"
>
	<h3 id="history-settings-title" class="text-lg font-semibold">
		{m.addon_page_section_settings()}
	</h3>

	{#if status === 'loading'}
		<Skeleton class="h-24 w-full" aria-busy="true" />
	{:else if status === 'error'}
		<div class="flex flex-wrap items-center gap-3">
			<p role="alert" class="flex-1">{m.addon_history_settings_load_error()}</p>
			<Button variant="secondary" size="sm" onclick={load}>{m.action_retry()}</Button>
		</div>
	{:else}
		<!-- No button of its own: the page's "Save" bar sends it with the rest. -->
		<form class="flex flex-col gap-4" novalidate onsubmit={(event) => event.preventDefault()}>
			<fieldset {disabled} class="contents">
				<Field
					id="history-retention"
					label={m.addon_history_settings_retention_label()}
					hint={m.addon_history_settings_retention_hint()}
					bind:value={draft.retentionDays}
					error={problem(errors.retentionDays)}
					inputmode="numeric"
					autocomplete="off"
					class="max-w-48"
					inputClass={marked('retentionDays')}
					oninput={() => edit('retentionDays')}
				/>
				<ChangedNote field={changes.retentionDays} name="retentionDays" />

				<div class="flex flex-col gap-2">
					<p id="history-cap-title" class="text-base font-semibold">
						{m.addon_history_settings_cap_title()}
					</p>
					<p class="text-sm text-muted-foreground">
						{m.addon_history_settings_cap_hint()}
					</p>
					<div class="flex items-center gap-3">
						<Switch
							bind:checked={draft.capDefault}
							aria-labelledby="history-cap-default"
							onCheckedChange={() => edit('unquotedMaxBytes')}
						/>
						<span id="history-cap-default">
							{m.addon_history_settings_cap_default()}
						</span>
					</div>
					{#if !draft.capDefault}
						<Field
							id="history-cap"
							label={m.addon_history_settings_cap_label()}
							bind:value={draft.capGb}
							error={problem(errors.unquotedMaxBytes)}
							inputmode="decimal"
							autocomplete="off"
							class="max-w-48"
							inputClass={marked('unquotedMaxBytes')}
							oninput={() => edit('unquotedMaxBytes')}
						/>
					{:else if errors.unquotedMaxBytes}
						<p role="alert" class="text-sm text-destructive">
							{problem(errors.unquotedMaxBytes)}
						</p>
					{/if}
					<ChangedNote field={changes.unquotedMaxBytes} name="unquotedMaxBytes" />
				</div>
			</fieldset>
			{#if note}
				<p role="alert" class="text-sm text-destructive">{note}</p>
			{/if}
		</form>
	{/if}
</section>
