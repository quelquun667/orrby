<script lang="ts">
	// The button that opens a dialog in a test: focus must come back to it.
	let { onopen }: { onopen: () => void } = $props();
</script>

<button id="opener" type="button" onclick={onopen}>Open</button>
