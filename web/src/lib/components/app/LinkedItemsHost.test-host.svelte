<script lang="ts">
	import type { FileEntry } from '#lib/files/model.ts';
	import DetailsBody from './DetailsBody.svelte';

	/* Test host: the details panel on one file, then `swap()` puts another in the same panel. */
	let { first, second }: { first: FileEntry; second: FileEntry } = $props();
	let swapped = $state(false);
	const current = $derived(swapped ? second : first);

	export function swap() {
		swapped = true;
	}
</script>

<DetailsBody entry={current} headingId="h" />
