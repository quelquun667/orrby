<script lang="ts">
	import { shellParts } from '#lib/addons/registry.ts';
	import { session } from '#lib/auth/session.svelte.ts';
	import Deferred from './Deferred.svelte';

	/*
	 * What the added addons put in the shell (`topBar` and `host` of
	 * addons/frontends.ts): the buttons of the top bar, or the parts that live
	 * on every page. Each is fetched once the page is drawn (see Deferred) and
	 * only while its addon runs: remove the addon and its part is unmounted.
	 * `phone` is the phone's bar, with its larger buttons.
	 */
	let { slot, phone = false }: { slot: 'topBar' | 'host'; phone?: boolean } = $props();

	const parts = $derived(
		slot === 'topBar'
			? shellParts(session.addons, 'topBar')
			: shellParts(session.addons, 'host')
	);
</script>

{#each parts as part (part.id)}
	<Deferred load={part.load} props={{ phone }} />
{/each}
