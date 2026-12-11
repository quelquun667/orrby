<script lang="ts">
	import './layout.css';
	// A file of its own, not a data URL inside the opening JS (1.2 KiB gzip of
	// the budget, scripts/js-budget.mjs): the browser fetches the icon apart.
	import favicon from '#lib/assets/favicon.svg?no-inline';
	import ErrorCard from '#lib/components/auth/ErrorCard.svelte';
	import { onNavigate } from '$app/navigation';
	import { pageTransition } from '#lib/motion.ts';
	import { applyDocumentLanguage } from '#lib/i18n/locale.ts';
	import { theme } from '#lib/theme/theme.svelte.ts';
	import Deferred from '#lib/components/app/Deferred.svelte';
	import * as Tooltip from '#lib/components/ui/tooltip/index.ts';
	import type { LayoutProps } from './$types';

	let { children, data }: LayoutProps = $props();

	applyDocumentLanguage();
	$effect(() => theme.start());

	// A short cross-fade from a page to another, where the browser can (see lib/motion.ts).
	onNavigate((navigation) => pageTransition(navigation));
</script>

<svelte:head>
	<link rel="icon" href={favicon} />
</svelte:head>

<Tooltip.Provider delayDuration={400}>
	{#if data.loadFailure}
		<ErrorCard status={data.loadFailure.status} />
	{:else}
		{@render children()}
	{/if}
</Tooltip.Provider>
<!-- Not needed for the first screen: fetched once it is drawn (see Deferred). -->
<Deferred load={() => import('#lib/components/app/AppToaster.svelte')} />
