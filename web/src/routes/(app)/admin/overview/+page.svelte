<script lang="ts">
	import { goto } from '$app/navigation';
	import { resolve } from '$app/paths';
	import { api, ApiError, type AdminOverview } from '#lib/api/index.ts';
	import { session } from '#lib/auth/session.svelte.ts';
	import DiskCard from '#lib/components/admin/overview/DiskCard.svelte';
	import SpacesCard from '#lib/components/admin/overview/SpacesCard.svelte';
	import TopCard from '#lib/components/admin/overview/TopCard.svelte';
	import WatchCard from '#lib/components/admin/overview/WatchCard.svelte';
	import { Button } from '#lib/components/ui/button/index.ts';
	import { Skeleton } from '#lib/components/ui/skeleton/index.ts';
	import * as m from '#lib/paraglide/messages.js';

	/*
	 * Administration > Overview (#278): the disk, who takes the most room,
	 * what to watch and the team spaces, read from GET /admin/overview. Read
	 * only: nothing here is saved, each card links to the tab that sets it.
	 * The page is its own route, so its code loads only when it opens.
	 */
	let status = $state<'loading' | 'ready' | 'error'>('loading');
	let overview = $state<AdminOverview | null>(null);

	async function load() {
		status = 'loading';
		try {
			overview = await api.teams.overview.get();
			status = 'ready';
		} catch (error) {
			if (error instanceof ApiError && error.status === 401) {
				session.expire();
				await goto(resolve('/login'));
			} else status = 'error';
		}
	}
	$effect(() => {
		void load();
	});
</script>

<section aria-labelledby="overview-title">
	<h2 id="overview-title" class="sr-only">{m.admin_overview_title()}</h2>
	{#if status === 'loading'}
		<div class="grid gap-4 lg:grid-cols-[minmax(0,3fr)_minmax(0,2fr)]" aria-busy="true">
			<div class="flex flex-col gap-4">
				<Skeleton class="h-48 w-full" />
				<Skeleton class="h-80 w-full" />
			</div>
			<div class="flex flex-col gap-4">
				<Skeleton class="h-40 w-full" />
				<Skeleton class="h-56 w-full" />
			</div>
		</div>
	{:else if status === 'error' || !overview}
		<div class="flex flex-wrap items-center gap-3 rounded-lg border border-border-strong p-3">
			<p role="alert" class="flex-1">{m.admin_overview_error()}</p>
			<Button variant="secondary" size="sm" onclick={load}>{m.action_retry()}</Button>
		</div>
	{:else}
		<div class="grid items-start gap-4 lg:grid-cols-[minmax(0,3fr)_minmax(0,2fr)]">
			<div class="flex min-w-0 flex-col gap-4">
				<DiskCard {overview} />
				<TopCard {overview} />
			</div>
			<div class="flex min-w-0 flex-col gap-4">
				<WatchCard {overview} />
				<SpacesCard {overview} />
			</div>
		</div>
	{/if}
</section>
