<script lang="ts">
	import { resolve } from '$app/paths';
	import { entryPercent } from '#lib/admin/overview.ts';
	import type { AdminOverview, OverviewEntry } from '#lib/api/types.ts';
	import { formatBytes } from '#lib/i18n/format.ts';
	import { getLocale } from '#lib/i18n/locale.ts';
	import * as m from '#lib/paraglide/messages.js';

	/*
	 * The team spaces (Administration > Overview, #278): the ten largest,
	 * each with its quota's fill, and the total they hold, trash included like
	 * the lines (not the split's team figure, which leaves the trash out: #298).
	 */
	let { overview }: { overview: AdminOverview } = $props();

	const bytes = (n: number) => formatBytes(n, getLocale());

	function barColor(e: OverviewEntry): string {
		if (e.state === 'full' || e.state === 'over') return 'bg-destructive';
		return e.state === 'alert' ? 'bg-warning' : 'bg-primary';
	}
</script>

<section
	class="rounded-xl border border-border bg-card p-5"
	aria-labelledby="overview-spaces-title"
	data-card="spaces"
>
	<div class="flex flex-wrap items-baseline justify-between gap-x-4">
		<h3 id="overview-spaces-title" class="text-base font-semibold">
			{m.admin_overview_spaces_title()}
		</h3>
		<span class="text-sm text-muted-foreground tabular-nums">
			{m.admin_overview_spaces_total({ size: bytes(overview.teamSpacesBytes) })}
		</span>
	</div>
	{#if overview.teamSpaces.length === 0}
		<p class="mt-3 text-muted-foreground" data-testid="spaces-empty">
			{m.admin_overview_spaces_empty()}
		</p>
	{:else}
		<ul class="mt-2 divide-y divide-border">
			{#each overview.teamSpaces as e (e.id)}
				{const percent = $derived(entryPercent(e))}
				<li class="py-2.5" data-space={e.id} data-state={e.state}>
					<div class="flex flex-wrap items-baseline justify-between gap-x-3">
						<a
							href={resolve('/(app)/admin/spaces')}
							class="font-medium hover:underline focus-visible:underline focus-visible:outline-none"
						>
							{e.name}
						</a>
						<span class="text-sm text-muted-foreground tabular-nums">
							{#if percent !== null && e.limitBytes !== null}
								{m.admin_overview_spaces_of({
									used: bytes(e.usedBytes),
									limit: bytes(e.limitBytes),
									percent
								})}
							{:else}
								{m.admin_overview_spaces_no_quota({ used: bytes(e.usedBytes) })}
							{/if}
						</span>
					</div>
					<div
						class="mt-1.5 h-1.5 overflow-hidden rounded-full bg-muted"
						aria-hidden="true"
					>
						{#if percent !== null}
							<div
								class="h-full rounded-full {barColor(e)}"
								style:width="{Math.min(100, Math.max(percent, 1))}%"
							></div>
						{/if}
					</div>
				</li>
			{/each}
		</ul>
	{/if}
	<a
		href={resolve('/(app)/admin/spaces')}
		class="mt-2 inline-block text-sm font-semibold text-primary-ink hover:underline focus-visible:underline focus-visible:outline-none"
	>
		{m.admin_overview_spaces_all()}
	</a>
</section>
