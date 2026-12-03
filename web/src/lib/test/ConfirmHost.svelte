<script lang="ts">
	import ConfirmDialog from '#lib/components/app/ConfirmDialog.svelte';

	// A ConfirmDialog with its own opener button, for the dialog tests.
	let open = $state(false);
</script>

<button id="opener" type="button" onclick={() => (open = true)}>Open</button>
<ConfirmDialog
	bind:open
	title="Empty the trash?"
	description="This cannot be undone."
	confirmLabel="Empty"
	onconfirm={() => {}}
/>
