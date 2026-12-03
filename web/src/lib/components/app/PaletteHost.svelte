<script lang="ts">
	import type { Component } from 'svelte';
	import { toast } from 'svelte-sonner';
	import { err_generic } from '#lib/paraglide/messages.js';
	import { whenIdle } from '#lib/shell/idle.ts';
	import { shell } from '#lib/shell/shell.svelte.ts';
	import { staleVersion } from '#lib/shell/stale.svelte.ts';

	/*
	 * Mounts the Ctrl+K palette the first time it is opened: its code (search,
	 * groups, commands) is a chunk of its own that is not in the JavaScript of
	 * the opening, only fetched when the browser is idle. Once loaded it stays mounted and reads `shell.paletteOpen`.
	 * A fetch that fails (the network dropped, or the page is out of date) closes
	 * the palette and says so; the next Ctrl+K tries again.
	 */
	let Loaded = $state<Component | null>(null);
	let loading = false;

	// Its code is fetched (not mounted) once the browser is idle after the first
	// paint, so the first Ctrl+K finds it in the cache. A miss here is silent:
	// the opening below fetches again and reports.
	$effect(() => whenIdle(() => void import('./CommandPalette.svelte').catch(() => {}), 400));

	$effect(() => {
		if (!shell.paletteOpen || Loaded || loading) return;
		loading = true;
		void import('./CommandPalette.svelte').then(
			(module) => {
				loading = false;
				staleVersion.recovered();
				Loaded = module.default;
			},
			() => {
				loading = false;
				staleVersion.report();
				shell.paletteOpen = false;
				toast.error(err_generic());
			}
		);
	});
</script>

{#if Loaded}
	<Loaded />
{/if}
