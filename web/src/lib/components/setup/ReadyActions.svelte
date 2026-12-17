<script lang="ts">
	import type { Component } from 'svelte';
	import Deferred from '#lib/components/app/Deferred.svelte';
	import { Button } from '#lib/components/ui/button/index.ts';
	import * as m from '#lib/paraglide/messages.js';

	/*
	 * What the "ready" screen of the installation offers: "Open Orrby", or, when
	 * the encryption of the files was chosen, the recovery key first (1.12.0),
	 * loaded only then. When that code cannot be fetched (the network dropped
	 * right after the installation) "Open Orrby" shows as a fallback: nothing is
	 * encrypted yet and the Storage page offers to finish, so nothing is lost.
	 */
	let {
		encrypt,
		onopen,
		load = () => import('#lib/components/setup/EncryptDone.svelte')
	}: {
		encrypt: boolean;
		onopen: () => void;
		// eslint-disable-next-line @typescript-eslint/no-explicit-any
		load?: () => Promise<{ default: Component<any> }>;
	} = $props();

	// Shown only once a fetch failed: not for the moment the code is on its way.
	let failed = $state(false);
</script>

{#if encrypt}
	<Deferred now {load} props={{ onopen }} onfail={() => (failed = true)}>
		{#snippet fallback()}
			{#if failed}
				<Button class="mt-3" onclick={onopen} data-testid="setup-open-fallback">
					{m.setup_ready_open()}
				</Button>
			{/if}
		{/snippet}
	</Deferred>
{:else}
	<Button class="mt-3" onclick={onopen}>
		{m.setup_ready_open()}
	</Button>
{/if}
