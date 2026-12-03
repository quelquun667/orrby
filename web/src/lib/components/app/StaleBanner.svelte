<script lang="ts">
	import RefreshCwIcon from '@lucide/svelte/icons/refresh-cw';
	import { Button } from '#lib/components/ui/button/index.ts';
	import { stale_reload, stale_text } from '#lib/paraglide/messages.js';
	import { staleVersion } from '#lib/shell/stale.svelte.ts';

	/*
	 * A thin band under the top bar when this tab is older than the server
	 * (Orrby was updated while it was open). The person reloads when ready:
	 * never by itself, an upload may be running.
	 */
</script>

<div role="status" aria-live="polite">
	{#if staleVersion.stale}
		<p
			class="ui-enter flex flex-wrap items-center justify-center gap-x-3 gap-y-1 border-b bg-warning-soft px-4 py-1.5 text-center text-sm font-medium"
		>
			<span>{stale_text()}</span>
			<Button size="sm" variant="secondary" onclick={() => location.reload()}>
				<RefreshCwIcon aria-hidden="true" />
				{stale_reload()}
			</Button>
		</p>
	{/if}
</div>
