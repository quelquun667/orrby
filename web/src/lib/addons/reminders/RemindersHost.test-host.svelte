<script lang="ts">
	import type { RemindersFiles } from './files-port.ts';
	import RemindersScreen from './RemindersScreen.svelte';
	import type { RemindersApi } from './types';

	/* The Reminders screens as the route mounts them: a click on a row changes `rest`. */
	let {
		api,
		files,
		now,
		initial = ''
	}: { api: RemindersApi; files: RemindersFiles; now: () => Date; initial?: string } = $props();

	let rest = $derived(initial);
</script>

<RemindersScreen {rest} {api} {files} {now} navigate={(to) => (rest = to)} />
