<script lang="ts">
	import type { Snippet } from 'svelte';
	import { cn } from '#lib/utils.ts';

	/*
	 * The page of the screens outside the app shell (setup, login): a card
	 * centred on the background, with the Orrby mark on top.
	 */
	let { children, wide = false }: { children: Snippet; wide?: boolean } = $props();
</script>

<div class="grid min-h-dvh place-items-center bg-background px-4 py-8 sm:py-12">
	<main
		class={cn(
			'w-full min-w-0 rounded-lg border border-border bg-card p-5 shadow-raised sm:p-8',
			wide ? 'max-w-[40rem]' : 'max-w-[26rem]'
		)}
	>
		<div class="mb-6 flex items-center gap-2.5">
			<svg class="size-[26px] shrink-0 text-primary" viewBox="0 0 24 24" aria-hidden="true">
				<circle cx="12" cy="12" r="9" fill="none" stroke="currentColor" stroke-width="2" />
				<circle cx="12" cy="12" r="4" fill="currentColor" />
			</svg>
			<span class="text-xl font-bold tracking-tight">Orrby</span>
		</div>
		{@render children()}
	</main>
</div>
