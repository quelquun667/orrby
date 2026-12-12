<script lang="ts">
	import ShareAccessDialog from './ShareAccessDialog.svelte';
	import type { ShareOps } from './model.ts';

	/* The sharing dialog with the button that opens it, as the screens have it. */
	let {
		ops,
		isAdmin = false,
		onsaved
	}: { ops: ShareOps; isAdmin?: boolean; onsaved?: () => void } = $props();

	let open = $state(false);
</script>

<button id="opener" type="button" onclick={() => (open = true)}>Open</button>
<ShareAccessDialog bind:open name="Travail" {ops} {isAdmin} {onsaved} />
