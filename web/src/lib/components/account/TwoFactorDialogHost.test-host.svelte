<script lang="ts">
	// The dialog with the button that opens it: focus must come back to it.
	import TwoFactorDialog, { type TwoFactorMode } from './TwoFactorDialog.svelte';

	let { mode, ondone }: { mode: TwoFactorMode; ondone?: () => void } = $props();
	let open = $state(false);
</script>

<button id="opener" type="button" onclick={() => (open = true)}>Open</button>
<TwoFactorDialog bind:open {mode} {ondone} />
