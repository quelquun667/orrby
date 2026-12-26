<script lang="ts">
	import AddonPage from '#lib/components/admin/AddonPage.svelte';
	import LeaveGuard from '#lib/forms/LeaveGuard.svelte';

	// The page of a component as the app shows it: with the leave guard the shell mounts above it.
	let { id }: { id: string } = $props();
</script>

{#key id}
	<AddonPage {id} />
{/key}
<LeaveGuard />
