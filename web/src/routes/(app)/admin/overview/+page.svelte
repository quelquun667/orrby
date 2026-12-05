<script lang="ts">
	import CircleAlertIcon from '@lucide/svelte/icons/circle-alert';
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
	import { formatExactDate } from '#lib/i18n/format.ts';
	import { getLocale } from '#lib/i18n/locale.ts';
	import * as m from '#lib/paraglide/messages.js';
	import { offsiteErrorText } from '#lib/serverbackup/offsite.ts';
	import { backupErrorText } from '#lib/serverbackup/rules.ts';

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
		{#if overview.backup_alert}
			<div
				role="alert"
				class="mb-4 flex flex-wrap items-start gap-3 rounded-lg border border-destructive/40 bg-destructive-soft px-4 py-3 text-sm"
				data-backup-alert
			>
				<CircleAlertIcon
					class="mt-0.5 size-4 shrink-0 text-destructive"
					aria-hidden="true"
				/>
				<p class="min-w-0 flex-1">
					<span class="font-semibold">
						{overview.backup_alert.kind === 'offsite'
							? m.admin_overview_offsite_alert({
									date: formatExactDate(
										new Date(overview.backup_alert.at),
										getLocale()
									)
								})
							: m.admin_overview_backup_alert({
									date: formatExactDate(
										new Date(overview.backup_alert.at),
										getLocale()
									)
								})}
					</span>
					{overview.backup_alert.kind === 'offsite'
						? offsiteErrorText(overview.backup_alert.error.code)
						: backupErrorText(overview.backup_alert.error.code)}
				</p>
				<a
					href={resolve('/(app)/admin/backup')}
					class="font-semibold text-primary-ink hover:underline focus-visible:underline focus-visible:outline-none"
				>
					{m.admin_overview_backup_link()}
				</a>
			</div>
		{/if}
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
