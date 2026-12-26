<script lang="ts" module>
	/** How long the block waits after the last change before it asks how many people the draft lets in. */
	export const PREVIEW_DELAY_MS = 300;
</script>

<script lang="ts">
	import CircleAlertIcon from '@lucide/svelte/icons/circle-alert';
	import XIcon from '@lucide/svelte/icons/x';
	import { Button } from '#lib/components/ui/button/index.ts';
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
	 * would leave themselves out. When the server could not read the rule
	 * (`access` null, after a save) it says so, with a button to read it
	 * again, and offers no list to change (D-1).
	 */
	let {
		addon,
		draft,
		onchange,
		kept = null,
		onreload,
		refusal = null,
		disabled = false,
		bare = false
	}: {
		addon: AdminAddon;
		/** What the page holds for this card: null when it equals what is stored. */
		draft: AccessDraft | null;
		/** The list the person wants now; the page drops it when it equals what is stored. */
		onchange: (draft: AccessDraft) => void;
		/** The last list the person edited, kept by the page while the rule is "Everyone": going back to "Chosen" gives it back (W-4). */
		kept?: AccessDraft | null;
		/** Reads the list of components again (the rule could not be read). */
		onreload?: () => void;
		/** Why the server refused the list, as a sentence. */
		refusal?: string | null;
		/** A save is running. */
		disabled?: boolean;
		/**
		 * Inside a section whose title already names the list (the page of a
		 * component): no frame, and the legend's title for screen readers only.
		 * The "Modified" badge stays in view.
		 */
		bare?: boolean;
	} = $props();

	// A rule that could not be read is shown as such; the editing parts below need one.
	const saved = $derived(
		accessDraftOf(addon.access ?? { everyone: true, users: [], groups: [], people: 0 })
	);
	const current = $derived(draft ?? saved);
	const entries = $derived(accessEntries(current));
	const full = $derived(entries >= MAX_ACCESS_ENTRIES);
	const radios = $derived(`access-mode-${addon.id}`);

	let search = $state<{ focus: () => void } | null>(null);
	let preview = $state.raw<AddonAccessPreview | null>(null);
	/** The count could not be read: it is left out instead of waiting. */
	let previewFailed = $state(false);

	// How many people the draft lets in, a moment after the last change. A
	// slower answer for an older draft never replaces a newer one.
	$effect(() => {
		const wanted = draft;
		// Every change starts again: the count of the last draft is not shown for this one.
		preview = null;
		previewFailed = false;
		if (wanted === null || wanted.everyone) return;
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
					if (!stale) previewFailed = true;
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
		current.everyone
			? null
			: draft === null
				? (addon.access?.people ?? null)
				: (preview?.people ?? null)
	);
	/** The count of a draft is on its way. */
	const counting = $derived(
		draft !== null && !current.everyone && people === null && !previewFailed
	);
	// An empty list already says nobody can use it: "you are not in it" would repeat it.
	const outside = $derived(
		draft !== null &&
			!current.everyone &&
			preview !== null &&
			preview.people > 0 &&
			preview.includesYou === false
	);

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

{#if addon.access === null}
	<fieldset
		class={['grid gap-2', !bare && 'rounded-md border border-border p-3']}
		data-access={addon.id}
		data-unreadable
	>
		<legend class={bare ? 'sr-only' : 'px-1 font-semibold'}>{m.addons_access_title()}</legend>
		<p role="alert" class="flex items-start gap-2 text-sm">
			<CircleAlertIcon class="mt-0.5 size-4 shrink-0 text-warning" aria-hidden="true" />
			<span>{m.addons_access_unreadable()}</span>
		</p>
		{#if onreload}
			<div>
				<Button variant="secondary" size="sm" {disabled} onclick={onreload}>
					{m.action_retry()}
				</Button>
			</div>
		{/if}
	</fieldset>
{:else}
	<fieldset
		class={['grid gap-3', !bare && 'rounded-md border border-border p-3']}
		data-access={addon.id}
		aria-describedby="access-help-{addon.id}"
		{disabled}
	>
		<legend class={bare ? 'p-0' : 'px-1 font-semibold'}>
			<span class={bare ? 'sr-only' : undefined} data-access-title>
				{m.addons_access_title()}
			</span>
			{#if draft}
				<span
					class={['rounded bg-warning-soft px-1.5 text-xs font-normal', !bare && 'ms-1']}
					data-access-changed
				>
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
					onchange={() => onchange({ ...(kept ?? current), everyone: false })}
				/>
				<span>{m.addons_access_choice_chosen()}</span>
			</label>
		</div>

		{#if !current.everyone}
			{#if entries > 0}
				<ul class="flex flex-wrap gap-2" aria-label={m.addons_access_choice_chosen()}>
					{#each current.groups as group (group.id)}
						{const name = $derived(m.access_group({ name: group.name }))}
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
								<span
									class="rounded bg-secondary px-1.5 text-xs text-muted-foreground"
								>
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
				{:else if counting}
					<p class="text-sm font-semibold tabular-nums" data-counting>…</p>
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
			<p role="alert" class="text-sm font-semibold text-destructive" data-refusal>
				{refusal}
			</p>
		{/if}
	</fieldset>
{/if}
