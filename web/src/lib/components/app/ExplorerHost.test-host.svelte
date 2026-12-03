<script lang="ts">
	import type { ExplorerPlace } from '#lib/files/nav.ts';
	import ExplorerPage from './ExplorerPage.svelte';

	/* The app layout in small: one explorer page, handed a place that changes (#199). */
	let { initial }: { initial: ExplorerPlace } = $props();
	// svelte-ignore state_referenced_locally
	let place = $state<ExplorerPlace>(initial);

	export function go(next: ExplorerPlace) {
		place = next;
	}
</script>

<ExplorerPage {...place} />
