<script lang="ts" module>
	/** How long the block waits after the last change before it asks how many people the draft lets in. */
	export const PREVIEW_DELAY_MS = 300;
</script>

<script lang="ts">
	import CircleAlertIcon from '@lucide/svelte/icons/circle-alert';
	import XIcon from '@lucide/svelte/icons/x';
	import { api } from '#lib/api/index.ts';
	import type { AddonAccessPreview, AdminAddon, Principal } from '#lib/api/types.ts';
	import {
		accessDraftOf,
		accessEntries,
		accessRequest,
		addEntry,
		MAX_ACCESS_ENTRIES,
		removeEntry,
		type AccessDraft
	} from '#lib/addons/model.ts';
	import PrincipalSearch from '#lib/components/admin/PrincipalSearch.svelte';
	import * as m from '#lib/paraglide/messages.js';

	/*
	 * "Who can use it" on the card of a component that serves people (#78):
	 * everyone, or chosen groups and people. It edits a draft the page holds
	 * (nothing is sent before "Save"), and asks the server how many people
	 * the draft lets in (GET /admin/addons/{id}/access/preview) a moment
	 * after the last change. It also warns when the administrator who saves
	 * would leave themselves out.
	 */
	let {
		addon,
		draft,
		onchange,
		refusal = null,
		disabled = false
	}: {
		addon: AdminAddon;
		/** What the page holds for this card: null when it equals what is stored. */
		draft: AccessDraft | null;
		/** The list the person wants now; the page drops it when it equals what is stored. */
		onchange: (draft: AccessDraft) => void;
		/** Why the server refused the list, as a sentence. */
		refusal?: string | null;
		/** A save is running. */
		disabled?: boolean;
	} = $props();

	// The block is only rendered with an `access` (showsAccess).
	const saved = $derived(accessDraftOf(addon.access!));
	const current = $derived(draft ?? saved);
	const entries = $derived(accessEntries(current));
	const full = $derived(entries >= MAX_ACCESS_ENTRIES);
	const radios = $derived(`access-mode-${addon.id}`);

	let search = $state<{ focus: () => void } | null>(null);
	let preview = $state.raw<AddonAccessPreview | null>(null);

	// How many people the draft lets in, a moment after the last change. A
	// slower answer for an older draft never replaces a newer one.
	$effect(() => {
		const wanted = draft;
		if (wanted === null || wanted.everyone) {
			preview = null;
			return;
		}
		const body = accessRequest(wanted);
		if (body.users.length + body.groups.length === 0) {
			// Nothing listed lets nobody in, the administrator included: no call needed.
			preview = { people: 0, includesYou: false };
			return;
		}
		let stale = false;
		const timer = setTimeout(() => {
			api.previewAddonAccess(addon.id, body).then(
				(answer) => {
					if (!stale) preview = answer;
				},
				() => {
					// The count is a help, not a condition: a failure leaves it out.
					if (!stale) preview = null;
				}
			);
		}, PREVIEW_DELAY_MS);
		return () => {
			stale = true;
			clearTimeout(timer);
		};
	});

	/** The number of people the rule lets in, when it is known: the draft's preview, or what is stored. */
	const people = $derived(
		current.everyone ? null : draft === null ? addon.access!.people : (preview?.people ?? null)
	);
	const outside = $derived(draft !== null && !current.everyone && preview?.includesYou === false);

	const chosen = (p: Principal) =>
		p.kind === 'user'
			? current.users.some((u) => u.id === p.id)
			: current.groups.some((g) => g.id === p.id);

	function pick(p: Principal) {
		onchange(
			addEntry(
				current,
				p.kind === 'user'
					? { kind: 'user', person: { id: p.id, name: p.name, disabled: false } }
					: { kind: 'group', group: { id: p.id, name: p.name, source: 'local' } }
			)
		);
	}

	function remove(kind: 'user' | 'group', id: number) {
		onchange(removeEntry(current, kind, id));
		// The button is gone: the focus goes to the field, not to the page.
		search?.focus();
	}
</script>

<fieldset
	class="grid gap-3 rounded-md border border-border p-3"
	data-access={addon.id}
	aria-describedby="access-help-{addon.id}"
	{disabled}
>
	<legend class="px-1 font-semibold">
		{m.addons_access_title()}
		{#if draft}
			<span class="rounded ms-1 bg-warning-soft px-1.5 text-xs font-normal">
				{m.admin_badge_changed()}
			</span>
		{/if}
	</legend>

	<div class="flex flex-col gap-1">
		<label class="flex min-h-9 cursor-pointer items-center gap-2 pointer-coarse:min-h-11">
			<input
				type="radio"
				class="size-4.5 cursor-pointer accent-primary"
				name={radios}
				checked={current.everyone}
				onchange={() => onchange({ ...current, everyone: true })}
			/>
			<span>{m.users_filter_all()}</span>
		</label>
		<label class="flex min-h-9 cursor-pointer items-center gap-2 pointer-coarse:min-h-11">
			<input
				type="radio"
				class="size-4.5 cursor-pointer accent-primary"
				name={radios}
				checked={!current.everyone}
				onchange={() => onchange({ ...current, everyone: false })}
			/>
			<span>{m.addons_access_choice_chosen()}</span>
		</label>
	</div>

	{#if !current.everyone}
		{#if entries > 0}
			<ul class="flex flex-wrap gap-2" aria-label={m.addons_access_choice_chosen()}>
				{#each current.groups as group (group.id)}
					{@const name = m.access_group({ name: group.name })}
					<li
						class="flex items-center gap-1 rounded-full border border-border bg-secondary py-0.5 ps-3 pe-1 text-sm"
						data-entry="group"
					>
						<span>{name}</span>
						{#if group.directoryMissingSince}
							<span class="rounded bg-warning-soft px-1.5 text-xs">
								{m.addons_access_missing()}
							</span>
						{/if}
						<button
							type="button"
							class="grid size-7 cursor-pointer place-items-center rounded-full hover:bg-accent pointer-coarse:size-11"
							aria-label={m.addons_access_remove_named({ name })}
							onclick={() => remove('group', group.id)}
						>
							<XIcon aria-hidden="true" />
						</button>
					</li>
				{/each}
				{#each current.users as user (user.id)}
					<li
						class="flex items-center gap-1 rounded-full border border-border bg-secondary py-0.5 ps-3 pe-1 text-sm"
						data-entry="user"
					>
						<span>{user.name}</span>
						{#if user.disabled}
							<span class="rounded bg-secondary px-1.5 text-xs text-muted-foreground">
								{m.admin_disabled()}
							</span>
						{/if}
						<button
							type="button"
							class="grid size-7 cursor-pointer place-items-center rounded-full hover:bg-accent pointer-coarse:size-11"
							aria-label={m.addons_access_remove_named({ name: user.name })}
							onclick={() => remove('user', user.id)}
						>
							<XIcon aria-hidden="true" />
						</button>
					</li>
				{/each}
			</ul>
		{/if}
		<PrincipalSearch
			bind:this={search}
			label={m.addons_access_add()}
			exclude={chosen}
			onpick={pick}
			disabled={disabled || full}
		/>
		{#if full}
			<p class="text-sm text-muted-foreground">{m.addons_access_limit()}</p>
		{/if}
	{/if}

	<div aria-live="polite" class="grid gap-2">
		{#if !current.everyone}
			{#if people === 0}
				<p
					class="flex items-start gap-2 rounded-md border border-warning/40 bg-warning-soft p-2 text-sm"
					data-warning="nobody"
				>
					<CircleAlertIcon
						class="mt-0.5 size-4 shrink-0 text-warning"
						aria-hidden="true"
					/>
					<span>{m.addons_access_nobody()}</span>
				</p>
			{:else if people !== null}
				<p class="text-sm font-semibold tabular-nums" data-people>
					{m.addons_access_count({ count: people })}
				</p>
			{/if}
			{#if outside}
				<p
					class="flex items-start gap-2 rounded-md border border-warning/40 bg-warning-soft p-2 text-sm"
					data-warning="outside"
				>
					<CircleAlertIcon
						class="mt-0.5 size-4 shrink-0 text-warning"
						aria-hidden="true"
					/>
					<span>{m.addons_access_not_you()}</span>
				</p>
			{/if}
		{/if}
	</div>

	<p id="access-help-{addon.id}" class="text-sm text-muted-foreground">
		{m.addons_access_help()}
	</p>

	{#if refusal}
		<p role="alert" class="text-sm font-semibold text-destructive" data-refusal>{refusal}</p>
	{/if}
</fieldset>
