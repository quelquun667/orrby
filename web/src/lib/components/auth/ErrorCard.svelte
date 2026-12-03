<script lang="ts">
	import { resolve } from '$app/paths';
	import { errorKind } from '#lib/error-kind.ts';
	import AuthCard from '#lib/components/auth/AuthCard.svelte';
	import { Button } from '#lib/components/ui/button/index.ts';
	import * as m from '#lib/paraglide/messages.js';

	/*
	 * A card that says what went wrong, by HTTP status (0 for a network
	 * failure), with a way to try again and a way home.
	 */
	let { status }: { status: number } = $props();

	const kind = $derived(errorKind(status));
	const title = $derived(
		kind === 'not_found'
			? m.error_page_not_found_title()
			: kind === 'down'
				? m.error_page_down_title()
				: m.error_page_generic_title()
	);
	const text = $derived(
		kind === 'not_found'
			? m.error_page_not_found_text()
			: kind === 'down'
				? m.error_page_down_text()
				: m.error_page_generic_text()
	);
</script>

<svelte:head>
	<title>{title}</title>
</svelte:head>

<AuthCard>
	<h1 class="text-xl font-bold">{title}</h1>
	<p class="mt-1 text-muted-foreground">{text}</p>
	<div class="mt-6 flex flex-col gap-3 sm:flex-row">
		{#if kind !== 'not_found'}
			<Button onclick={() => location.reload()} class="sm:flex-1">{m.action_retry()}</Button>
		{/if}
		<Button
			href={resolve('/(app)')}
			variant={kind === 'not_found' ? 'primary' : 'secondary'}
			class="sm:flex-1"
		>
			{m.error_page_home()}
		</Button>
	</div>
</AuthCard>
