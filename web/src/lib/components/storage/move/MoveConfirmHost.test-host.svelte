<script lang="ts">
	import type { StorageMoveCheck } from '#lib/api/types.ts';
	import MoveConfirmDialog from './MoveConfirmDialog.svelte';

	/* A page with the button that opens the confirmation, to try the focus. */
	let {
		check,
		onconfirm
	}: { check: StorageMoveCheck | null; onconfirm: (ticked: boolean) => void } = $props();
	let open = $state(false);
</script>

<button data-testid="opener" onclick={() => (open = true)}>Open</button>
<MoveConfirmDialog bind:open {check} target="S3 (orrby-files)" {onconfirm} />
