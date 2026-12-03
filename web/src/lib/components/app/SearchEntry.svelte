<script lang="ts">
	import SearchIcon from '@lucide/svelte/icons/search';
	import { search_label, search_placeholder_home } from '#lib/paraglide/messages.js';
	import { shell } from '#lib/shell/shell.svelte.ts';
	import { cn } from '#lib/utils.ts';

	/*
	 * The search field of the home page: a button that looks like the field of
	 * the explorer. There is nothing to filter on this page, so a click opens the
	 * palette, as Ctrl+K does (the layout listens for it).
	 * `hint` is the shortcut written in the field (none on a phone).
	 */
	let { hint, class: className }: { hint?: string; class?: string } = $props();
</script>

<button
	type="button"
	aria-label={search_label()}
	class={cn(
		'relative flex h-10 w-full min-w-0 cursor-pointer items-center rounded-md bg-secondary ps-10 pe-3 text-start text-base text-muted-foreground transition-colors duration-(--duration-fast) hover:bg-accent focus-visible:ring-3 focus-visible:ring-ring/30 focus-visible:outline-none',
		className
	)}
	onclick={() => shell.openPalette()}
>
	<SearchIcon
		class="pointer-events-none absolute start-3 top-1/2 size-[18px] -translate-y-1/2"
		aria-hidden="true"
	/>
	<span class="min-w-0 flex-1 truncate">{search_placeholder_home()}</span>
	{#if hint}
		<kbd
			class="ms-2 rounded-sm border bg-card px-1.5 py-0.5 font-sans text-xs text-muted-foreground"
			aria-hidden="true"
		>
			{hint}
		</kbd>
	{/if}
</button>
