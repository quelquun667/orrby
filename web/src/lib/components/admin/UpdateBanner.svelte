<script lang="ts">
	import SparklesIcon from '@lucide/svelte/icons/sparkles';
	import { resolve } from '$app/paths';
	import { page } from '$app/state';
	import { session } from '#lib/auth/session.svelte.ts';
	import * as m from '#lib/paraglide/messages.js';

	/*
	 * The top of every Administration page when a newer release is out
	 * (GET /auth/me `update`, administrators only). The link leads to
	 * About, which gives the steps; on About itself it is left out.
	 */
	const update = $derived(session.user?.isAdmin ? session.update : null);
	const onAbout = $derived(page.url.pathname === '/admin/about');
</script>

{#if update}
	<div
		data-update-banner
		role="status"
		class="mx-4 mt-3 flex flex-wrap items-center gap-x-3 gap-y-1 rounded-lg border border-primary/30 bg-primary-soft px-4 py-2.5 text-primary-ink md:mx-6"
	>
		<SparklesIcon class="size-4 shrink-0" aria-hidden="true" />
		<p class="min-w-0 flex-1 font-medium">
			{m.admin_update_banner({ latest: update.latest, current: update.current })}
		</p>
		{#if !onAbout}
			<a
				href={resolve('/(app)/admin/about')}
				class="rounded-sm font-semibold underline underline-offset-2 hover:no-underline focus-visible:ring-[3px] focus-visible:ring-ring/40 focus-visible:outline-none"
			>
				{m.admin_update_banner_link()}
			</a>
		{/if}
	</div>
{/if}
