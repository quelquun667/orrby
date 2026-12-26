<script lang="ts">
	import TriangleAlertIcon from '@lucide/svelte/icons/triangle-alert';
	import { resolve } from '$app/paths';
	import { entryPercent, entryRoute } from '#lib/admin/overview.ts';
	import type { AdminOverview, OverviewEntry } from '#lib/api/types.ts';
	import { formatBytes } from '#lib/i18n/format.ts';
	import { getLocale } from '#lib/i18n/locale.ts';
	import * as m from '#lib/paraglide/messages.js';
	import { cn } from '#lib/utils.ts';

	/*
	 * Who takes the most room (Administration > Overview, #278): the ten
	 * largest people, or groups (the sum of their members' personal spaces).
	 * A bar is a quota's fill; without a quota it is the share of the largest
	 * line, in grey. Each name opens the tab that sets it.
	 */
	let { overview }: { overview: AdminOverview } = $props();

	let view = $state<'people' | 'groups'>('people');

	const bytes = (n: number) => formatBytes(n, getLocale());
	const rows = $derived(view === 'people' ? overview.topUsers : overview.topGroups);
	const largest = $derived(Math.max(1, ...rows.map((e) => e.usedBytes)));
	const total = $derived(
		view === 'people'
			? m.admin_overview_top_people_total({ size: bytes(overview.split.personalBytes) })
			: m.admin_overview_top_groups_total()
	);

	function width(e: OverviewEntry): number {
		const percent = entryPercent(e);
		return Math.min(100, Math.max(percent ?? (e.usedBytes * 100) / largest, 1));
	}

	function barColor(e: OverviewEntry): string {
		if (e.state === 'full' || e.state === 'over') return 'bg-destructive';
		if (e.state === 'alert') return 'bg-warning';
		return e.limitBytes === null ? 'bg-muted-foreground/60' : 'bg-primary';
	}

	const TABS = [
		{ id: 'people', label: m.admin_overview_top_people },
		{ id: 'groups', label: m.admin_overview_top_groups }
	] as const;
</script>

<section
	class="rounded-xl border border-border bg-card p-5"
	aria-labelledby="overview-top-title"
	data-card="top"
>
	<div class="flex flex-wrap items-center justify-between gap-x-4 gap-y-2">
		<h3 id="overview-top-title" class="text-base font-semibold">
			{m.admin_overview_top_title()}
		</h3>
		<div
			class="inline-flex rounded-lg bg-muted p-0.5"
			role="group"
			aria-label={m.admin_overview_top_title()}
		>
			{#each TABS as tab (tab.id)}
				<button
					type="button"
					aria-pressed={view === tab.id}
					class="h-8 rounded-md px-3 text-sm font-semibold text-muted-foreground focus-visible:ring-2 focus-visible:ring-ring focus-visible:outline-none aria-pressed:bg-card aria-pressed:text-foreground aria-pressed:shadow-xs"
					onclick={() => (view = tab.id)}
				>
					{tab.label()}
				</button>
			{/each}
		</div>
	</div>
	<p class="mt-1 text-sm text-muted-foreground">{total}</p>

	{#if rows.length === 0}
		<p class="mt-4 text-muted-foreground" data-testid="top-empty">
			{view === 'people'
				? m.admin_overview_top_people_empty()
				: m.admin_overview_top_groups_empty()}
		</p>
	{:else}
		<ol class="mt-3 divide-y divide-border" aria-label={m.admin_overview_top_title()}>
			{#each rows as e (e.id)}
				{const percent = $derived(entryPercent(e))}
				<li
					class="grid grid-cols-[minmax(0,1fr)_auto] items-center gap-x-3 gap-y-1.5 py-2.5 md:grid-cols-[9rem_minmax(0,1fr)_5.5rem_11rem]"
					data-entry={e.kind}
					data-state={e.state}
				>
					<a
						href={resolve(entryRoute(e))}
						class="order-1 truncate font-medium hover:underline focus-visible:underline focus-visible:outline-none"
					>
						{e.name}
					</a>
					<div
						class="order-3 col-span-2 h-2 overflow-hidden rounded-full bg-muted md:order-2 md:col-span-1"
						aria-hidden="true"
					>
						<div
							class="h-full rounded-full {barColor(e)}"
							style:width="{width(e)}%"
						></div>
					</div>
					<span class="order-2 text-right font-semibold tabular-nums md:order-3">
						{bytes(e.usedBytes)}
					</span>
					<span class="order-4 col-span-2 text-sm md:order-4 md:col-span-1">
						{#if e.state !== 'ok' && percent !== null}
							<span
								class={cn(
									'inline-flex items-center gap-1 rounded-full px-2 py-0.5 text-xs font-semibold',
									e.state === 'alert'
										? 'bg-warning-soft text-warning'
										: 'bg-destructive-soft text-destructive'
								)}
							>
								<TriangleAlertIcon class="size-3" aria-hidden="true" />
								{#if e.state === 'alert'}
									{m.admin_overview_top_state_alert({ percent })}
								{:else if e.state === 'full'}
									{m.admin_overview_top_state_full()}
								{:else}
									{m.admin_overview_top_state_over({ percent })}
								{/if}
							</span>
						{:else if percent !== null}
							<span class="text-muted-foreground">
								{m.admin_overview_top_quota_percent({ percent })}
							</span>
						{:else if e.kind === 'user'}
							<span class="text-muted-foreground">
								{m.admin_overview_top_no_quota()}
							</span>
						{/if}
					</span>
				</li>
			{/each}
		</ol>
		<a
			href={resolve(view === 'people' ? '/(app)/admin/users' : '/(app)/admin/groups')}
			class="mt-2 inline-block text-sm font-semibold text-primary-ink hover:underline focus-visible:underline focus-visible:outline-none"
		>
			{view === 'people' ? m.admin_overview_top_all() : m.admin_overview_top_all_groups()}
		</a>
	{/if}
</section>
