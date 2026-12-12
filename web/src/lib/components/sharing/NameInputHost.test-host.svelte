<script lang="ts">
	import NameInputDialog from './NameInputDialog.svelte';

	/* The name dialog with the button that opens it, as the column has it. */
	let {
		onsubmit,
		initial = ''
	}: { onsubmit: (name: string) => Promise<void>; initial?: string } = $props();

	let open = $state(false);
</script>

<button id="opener" type="button" onclick={() => (open = true)}>Open</button>
<NameInputDialog bind:open title="New calendar" label="Name" {initial} {onsubmit} />
