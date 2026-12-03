<script lang="ts">
	import CheckIcon from '@lucide/svelte/icons/check';
	import WifiOffIcon from '@lucide/svelte/icons/wifi-off';
	import { offline_back, offline_banner } from '#lib/paraglide/messages.js';
	import { connection } from '#lib/shell/online.svelte.ts';

	/*
	 * A thin band under the top bar while the network is gone: the uploads
	 * wait and go on by themselves. For a few seconds after the network is
	 * back it says so. The region is always there, so a screen reader
	 * announces the change of text.
	 */
</script>

<div role="status" aria-live="polite">
	{#if !connection.online}
		<p
			class="ui-enter flex items-center justify-center gap-2 border-b bg-warning-soft px-4 py-1.5 text-center text-sm font-medium"
		>
			<WifiOffIcon class="size-4 shrink-0 text-warning" aria-hidden="true" />
			{offline_banner()}
		</p>
	{:else if connection.justBack}
		<p
			class="ui-enter flex items-center justify-center gap-2 border-b bg-success-soft px-4 py-1.5 text-center text-sm font-medium"
		>
			<CheckIcon class="size-4 shrink-0 text-success" aria-hidden="true" />
			{offline_back()}
		</p>
	{/if}
</div>
