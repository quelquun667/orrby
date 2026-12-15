<script lang="ts">
	import { onDestroy } from 'svelte';
	import { api, ApiError, type EntraGroupHit } from '#lib/api/index.ts';
	import { Button } from '#lib/components/ui/button/index.ts';
	import { withGroup, type GroupRef } from '#lib/directory/entra.ts';
	import * as m from '#lib/paraglide/messages.js';

	/*
	 * A list of Entra ID groups chosen by name (1.11.0): a search box
	 * (GET /addons/entra/groups?q=), the hits with "Add", and the chosen ones
	 * with their name, their id and "Remove". The settings keep the ids only:
	 * a name is known after a search or a read, and is the id alone before.
	 * `single` is the administrators group: one at most, a new one replaces it.
	 */
	let {
		id,
		label,
		selected,
		single = false,
		empty,
		error = null,
		disabled = false,
		onchange
	}: {
		id: string;
		label: string;
		selected: GroupRef[];
		single?: boolean;
		empty: string;
		error?: string | null;
		disabled?: boolean;
		onchange: (next: GroupRef[]) => void;
	} = $props();

	const WAIT_MS = 300;
	let query = $state('');
	let hits = $state.raw<EntraGroupHit[] | null>(null);
	let problem = $state<string | null>(null);
	let searching = $state(false);
	let timer: ReturnType<typeof setTimeout> | undefined;
	let latest = 0;

	function typed() {
		clearTimeout(timer);
		problem = null;
		if (query.trim() === '') {
			hits = null;
			return;
		}
		timer = setTimeout(() => void search(), WAIT_MS);
	}

	async function search() {
		const text = query.trim();
		if (text === '') return;
		const mine = ++latest;
		searching = true;
		try {
			const answer = await api.directory.searchEntraGroups(text);
			// A newer search answered first: this one is stale.
			if (mine !== latest) return;
			hits = answer.groups;
			problem = null;
		} catch (e) {
			if (mine !== latest) return;
			hits = null;
			problem =
				e instanceof ApiError && e.code === 'addon_entra_not_configured'
					? m.addon_entra_search_not_configured()
					: e instanceof ApiError && e.status === 429
						? m.addon_entra_search_busy()
						: m.addon_entra_search_error();
		} finally {
			if (mine === latest) searching = false;
		}
	}

	onDestroy(() => clearTimeout(timer));

	function add(hit: EntraGroupHit) {
		onchange(single ? [{ id: hit.id, name: hit.name }] : withGroup(selected, hit));
		query = '';
		hits = null;
	}

	function remove(group: GroupRef) {
		onchange(selected.filter((g) => g.id !== group.id));
	}

	const nameOf = (g: GroupRef) => g.name || g.id;
	const kindOf = (hit: EntraGroupHit) =>
		hit.kind === 'microsoft365'
			? m.addon_entra_group_microsoft365()
			: hit.kind === 'security'
				? m.addon_entra_group_security()
				: '';
</script>

<div class="flex flex-col gap-2" data-group-picker={id}>
	<label for="{id}-search" class="text-base font-semibold">{label}</label>
	{#if selected.length === 0}
		<p class="text-sm text-muted-foreground" data-group-none>{empty}</p>
	{:else}
		<ul class="flex flex-col gap-1" data-group-list>
			{#each selected as group (group.id)}
				<li
					class="flex flex-wrap items-center justify-between gap-2 rounded-md border border-border px-3 py-1.5"
					data-group={group.id}
				>
					<span class="min-w-0">
						<span class="font-semibold">{nameOf(group)}</span>
						{#if group.name}
							<span class="ml-2 font-mono text-xs break-all text-muted-foreground">
								{group.id}
							</span>
						{/if}
					</span>
					<Button
						type="button"
						variant="ghost"
						size="sm"
						{disabled}
						aria-label={m.addons_action_remove_named({ name: nameOf(group) })}
						onclick={() => remove(group)}
					>
						{m.addons_action_remove()}
					</Button>
				</li>
			{/each}
		</ul>
	{/if}
	<input
		id="{id}-search"
		type="search"
		class="w-full max-w-md rounded-md border border-input bg-background px-3 py-2 outline-none focus-visible:ring-2 focus-visible:ring-ring disabled:opacity-60"
		placeholder={m.addon_entra_search_placeholder()}
		autocomplete="off"
		spellcheck="false"
		{disabled}
		aria-invalid={error ? 'true' : undefined}
		bind:value={query}
		oninput={typed}
		onkeydown={(event) => {
			if (event.key !== 'Enter') return;
			event.preventDefault();
			clearTimeout(timer);
			void search();
		}}
	/>
	<div aria-live="polite">
		{#if problem}
			<p role="alert" class="text-sm text-destructive" data-search-problem>{problem}</p>
		{:else if hits !== null && hits.length === 0 && !searching}
			<p class="text-sm text-muted-foreground" data-search-empty>
				{m.addon_entra_search_empty()}
			</p>
		{:else if hits !== null}
			<ul class="flex flex-col gap-1" data-hits>
				{#each hits as hit (hit.id)}
					<li class="flex flex-wrap items-center justify-between gap-2 text-sm">
						<span>
							<span class="font-semibold">{hit.name}</span>
							{#if kindOf(hit)}
								<span class="ml-2 text-xs text-muted-foreground">
									{kindOf(hit)}
								</span>
							{/if}
						</span>
						<Button
							type="button"
							variant="secondary"
							size="sm"
							{disabled}
							aria-label="{m.action_add()} {hit.name}"
							onclick={() => add(hit)}
						>
							{m.action_add()}
						</Button>
					</li>
				{/each}
			</ul>
		{/if}
	</div>
	{#if error}
		<p role="alert" class="text-sm text-destructive">{error}</p>
	{/if}
</div>
