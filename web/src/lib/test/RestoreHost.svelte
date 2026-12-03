<script lang="ts">
	import RestoreDialog from '#lib/history/RestoreDialog.svelte';
	import type { RestoreApi, RestoreOutcome } from '#lib/history/restore.ts';

	// A RestoreDialog with its own opener button, for the dialog tests.
	let { api, ondone = () => {} }: { api: RestoreApi; ondone?: (r: RestoreOutcome) => void } =
		$props();
	let open = $state(false);
</script>

<button id="opener" type="button" onclick={() => (open = true)}>Open</button>
<RestoreDialog
	bind:open
	{api}
	target={{ nodeId: 'n1' }}
	at={1_700_000_000}
	name="Projets"
	nowS={1_700_100_000}
	{ondone}
/>
