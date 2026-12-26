<script lang="ts">
	import SearchIcon from '@lucide/svelte/icons/search';
	import XIcon from '@lucide/svelte/icons/x';
	import { replaceState } from '$app/navigation';
	import { page } from '$app/state';
	import { categoryKey, CATEGORIES, type Category } from '#lib/addons/catalog.ts';
	import { textOf } from '#lib/addons/text.ts';
	import { Button } from '#lib/components/ui/button/index.ts';
	import { Input } from '#lib/components/ui/input/index.ts';
	import * as m from '#lib/paraglide/messages.js';
	import { cn } from '#lib/utils.ts';

	/*
	 * The search field and the category chips of the catalogue. The page holds
	 * the two values (`query`, `category`) and does the filtering; this part
	 * shows them, says how many components are left (a `role="status"` that is
	 * always there, filled 300 ms after the last change so a screen reader
	 * does not read every letter), says so when nothing matches, and keeps
	 * `?q=` and `?cat=` in the address (replaceState: no history entry) so a
	 * return finds the filter again.
	 */
	let {
		query = $bindable(''),
		category = $bindable<Category | 'all'>('all'),
		counts,
		total
	}: {
		query?: string;
		category?: Category | 'all';
		/** How many components each chip would show, for the current search. */
		counts: Record<Category | 'all', number>;
		/** How many components the filter leaves. */
		total: number;
	} = $props();

	let field = $state<HTMLInputElement | null>(null);
	// The announcement starts once the person filters, or arrives already filtered.
	let touched = query.trim() !== '' || category !== 'all';
	let announced = $state('');

	$effect(() => {
		const text = m.addons_catalog_results({ count: total });
		if (!touched) return;
		const timer = setTimeout(() => (announced = text), 300);
		return () => clearTimeout(timer);
	});

	/** The address says what is searched; nothing when the filter is the default one. */
	function writeAddress() {
		const url = new URL(page.url.href);
		const q = query.trim();
		if (q === '') url.searchParams.delete('q');
		else url.searchParams.set('q', query);
		if (category === 'all') url.searchParams.delete('cat');
		else url.searchParams.set('cat', category);
		// The address on screen, with the filter: nothing to resolve.
		// eslint-disable-next-line svelte/no-navigation-without-resolve
		replaceState(url, page.state);
	}

	function typed(value: string) {
		touched = true;
		query = value;
		writeAddress();
	}

	function pick(next: Category | 'all') {
		touched = true;
		category = next;
		writeAddress();
	}

	/** Empties the search and puts the focus back in the field. */
	function clear() {
		touched = true;
		query = '';
		writeAddress();
		field?.focus();
	}

	const label = (value: Category | 'all') => textOf(categoryKey(value as Category), value);
</script>

<div class="mt-4 flex flex-wrap items-center gap-3">
	<div class="relative min-w-60 flex-1 sm:max-w-sm">
		<SearchIcon
			class="pointer-events-none absolute start-3 top-1/2 size-4 -translate-y-1/2 text-muted-foreground"
			aria-hidden="true"
		/>
		<label class="sr-only" for="addons-search">{m.addons_catalog_search_label()}</label>
		<Input
			id="addons-search"
			type="search"
			bind:ref={field}
			value={query}
			oninput={(event) => typed(event.currentTarget.value)}
			placeholder={m.addons_catalog_search_placeholder()}
			autocomplete="off"
			class="ps-9 pe-9 [&::-webkit-search-cancel-button]:hidden"
		/>
		{#if query !== ''}
			<button
				type="button"
				aria-label={m.addons_catalog_search_clear()}
				data-search-clear
				class="absolute end-1 top-1/2 grid size-8 -translate-y-1/2 place-items-center rounded-md text-muted-foreground hover:bg-accent"
				onclick={clear}
			>
				<XIcon class="size-4" aria-hidden="true" />
			</button>
		{/if}
	</div>
	<div role="group" aria-label={m.addons_catalog_categories_label()} class="flex flex-wrap gap-2">
		{#each ['all', ...CATEGORIES] as const as value (value)}
			{const count = $derived(counts[value])}
			<button
				type="button"
				aria-pressed={category === value}
				aria-label={m.addons_catalog_chip({ name: label(value), count })}
				disabled={count === 0 && category !== value}
				data-category={value}
				class={cn(
					'inline-flex min-h-9 items-center gap-1.5 rounded-full border px-3 text-sm font-medium tabular-nums disabled:cursor-not-allowed disabled:opacity-50',
					category === value
						? 'border-primary bg-primary text-primary-foreground'
						: 'border-border-strong bg-card text-foreground hover:bg-accent'
				)}
				onclick={() => pick(value)}
			>
				{label(value)}
				<span class="font-normal opacity-80" aria-hidden="true">{count}</span>
			</button>
		{/each}
	</div>
</div>

<!-- Always there, so a screen reader announces the count when it changes. -->
<p class="sr-only" role="status" data-results-status>{announced}</p>

{#if total === 0 && (query.trim() !== '' || category !== 'all')}
	<div
		data-no-result
		class="mt-6 flex max-w-md flex-col items-center gap-2 rounded-lg border border-dashed border-border p-6 text-center"
	>
		<SearchIcon class="size-6 text-muted-foreground" aria-hidden="true" />
		<p class="font-semibold">{m.addons_catalog_no_result({ query: query.trim() })}</p>
		{#if query !== ''}
			<Button variant="secondary" onclick={clear}>{m.addons_catalog_search_clear()}</Button>
		{/if}
	</div>
{/if}
