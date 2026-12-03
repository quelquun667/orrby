<script module lang="ts">
	/** The folder each time machine was opened on, in order. */
	export const mounts: (string | null)[] = [];
</script>

<script lang="ts">
	import type { Snippet } from 'svelte';
	import { explorer } from '#lib/files/explorer.svelte.ts';

	/* Stands for the time machine's view: records the folder it starts on, as the real one does. */
	let { live }: { live: Snippet } = $props();
	mounts.push(explorer.folder?.id ?? null);
</script>

{@render live()}
