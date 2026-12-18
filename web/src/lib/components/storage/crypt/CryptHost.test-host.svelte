<script lang="ts">
	import type { FilesEncryption } from '#lib/api/types.ts';
	import CryptDisableDialog from './CryptDisableDialog.svelte';
	import CryptEnableDialog from './CryptEnableDialog.svelte';

	/* A page with the button that opens one of the two windows, to try the focus. */
	let {
		kind,
		encryption,
		oldKept = false,
		onconfirm,
		onstarted
	}: {
		kind: 'enable' | 'disable';
		encryption: FilesEncryption;
		oldKept?: boolean;
		onconfirm: () => void;
		onstarted: (encryption: FilesEncryption) => void;
	} = $props();
	let open = $state(false);
</script>

<button data-testid="opener" onclick={() => (open = true)}>Open</button>
{#if kind === 'enable'}
	<CryptEnableDialog bind:open {encryption} {onstarted} />
{:else}
	<CryptDisableDialog bind:open {oldKept} {onconfirm} />
{/if}
