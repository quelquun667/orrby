<script lang="ts">
	// The dialog with the button that opens it: focus must come back to it.
	import PickFileDialog from './PickFileDialog.svelte';

	let { onpick }: { onpick: (node: { id: string; name: string }) => void } = $props();
	let open = $state(false);
</script>

<button id="opener" type="button" onclick={() => (open = true)}>Open</button>
<PickFileDialog bind:open {onpick} />
