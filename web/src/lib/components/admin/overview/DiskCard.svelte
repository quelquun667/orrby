<script lang="ts">
	import TrendingUpIcon from '@lucide/svelte/icons/trending-up';
	import { splitShares } from '#lib/admin/overview.ts';
	import type { AdminOverview } from '#lib/api/types.ts';
	import { formatBytes, formatPercent } from '#lib/i18n/format.ts';
	import { getLocale } from '#lib/i18n/locale.ts';
	import * as m from '#lib/paraglide/messages.js';

	/*
	 * The disk of the server (Administration > Overview, #278): what Orrby's
	 * files take, the disk they lie on, and where the room goes. The disk is
	 * only measured with the local storage; without it the card says so and
	 * keeps the split.
	 */
	let { overview }: { overview: AdminOverview } = $props();

	const bytes = (n: number) => formatBytes(n, getLocale());
	const shares = $derived(splitShares(overview));
	const measured = $derived(overview.disk.totalBytes > 0);
	const parts = $derived([
		{
			id: 'personal',
			label: m.admin_overview_split_personal(),
			size: overview.split.personalBytes,
			share: shares.personal,
			bar: 'bg-primary-ink',
			dot: 'bg-primary-ink'
		},
		{
			id: 'team',
			label: m.admin_overview_split_team(),
			size: overview.split.teamBytes,
			share: shares.team,
			bar: 'bg-primary',
			dot: 'bg-primary'
		},
		{
			id: 'other',
			label: m.admin_overview_split_other(),
			size: overview.split.versionsAndTrashBytes,
			share: shares.other,
			bar: 'bg-muted-foreground',
			dot: 'bg-muted-foreground'
		}
	]);
	const percentText = (n: number) => formatPercent(n, getLocale());
</script>

<section
	class="rounded-xl border border-border bg-card p-5"
	aria-labelledby="overview-disk-title"
	data-card="disk"
>
	<div class="flex flex-wrap items-start justify-between gap-2">
		<h3 id="overview-disk-title" class="text-base font-semibold">
			{m.admin_overview_disk_title()}
		</h3>
		{#if overview.disk.growth30dBytes !== null}
			<span
				class="inline-flex items-center gap-1.5 rounded-full bg-accent px-2.5 py-1 text-xs font-semibold text-accent-foreground"
				data-testid="growth"
			>
				<TrendingUpIcon class="size-3.5" aria-hidden="true" />
				{m.admin_overview_disk_growth({ size: bytes(overview.disk.growth30dBytes) })}
			</span>
		{/if}
	</div>

	<p class="mt-3 flex flex-wrap items-baseline gap-x-2 gap-y-1">
		<span class="text-4xl font-bold tracking-tight tabular-nums" data-testid="disk-used">
			{bytes(overview.disk.usedBytes)}
		</span>
		{#if measured}
			<span class="text-muted-foreground">
				{m.admin_overview_disk_of({
					total: bytes(overview.disk.totalBytes),
					free: bytes(overview.disk.freeBytes)
				})}
			</span>
		{/if}
	</p>
	{#if !measured}
		<p class="mt-1 text-sm text-muted-foreground" data-testid="disk-unknown">
			{m.admin_overview_disk_unknown()}
		</p>
	{:else if shares.ofDisk !== null}
		<div
			class="mt-3 h-2 overflow-hidden rounded-full bg-muted"
			role="img"
			aria-label={m.admin_overview_disk_bar({ percent: Math.round(shares.ofDisk) })}
		>
			<div
				class="h-full rounded-full bg-primary"
				style:width="{Math.max(shares.ofDisk, 1)}%"
			></div>
		</div>
	{/if}

	<div
		class="mt-3 flex h-3 gap-0.5 overflow-hidden rounded-full bg-muted"
		role="img"
		aria-label={m.admin_overview_split_label()}
	>
		{#each parts as part (part.id)}
			{#if part.share > 0}
				<div class="h-full min-w-0.5 {part.bar}" style:width="{part.share}%"></div>
			{/if}
		{/each}
	</div>
	<ul class="mt-4 grid gap-3 sm:grid-cols-3">
		{#each parts as part (part.id)}
			<li data-part={part.id}>
				<p class="flex items-center gap-2 font-medium">
					<span class="size-2.5 shrink-0 rounded-sm {part.dot}" aria-hidden="true"></span>
					{part.label}
				</p>
				<p class="pl-[1.125rem] text-sm text-muted-foreground tabular-nums">
					{m.admin_overview_split_value({
						size: bytes(part.size),
						percent: percentText(part.share)
					})}
				</p>
			</li>
		{/each}
	</ul>
</section>
