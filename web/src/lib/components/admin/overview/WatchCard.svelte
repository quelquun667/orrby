<script lang="ts">
	import BanIcon from '@lucide/svelte/icons/ban';
	import CircleAlertIcon from '@lucide/svelte/icons/circle-alert';
	import CircleCheckIcon from '@lucide/svelte/icons/circle-check';
	import TriangleAlertIcon from '@lucide/svelte/icons/triangle-alert';
	import { resolve } from '$app/paths';
	import { entryPercent, entryRoute, hasRefusals } from '#lib/admin/overview.ts';
	import type { AdminOverview, OverviewEntry } from '#lib/api/types.ts';
	import { formatBytes } from '#lib/i18n/format.ts';
	import { getLocale } from '#lib/i18n/locale.ts';
	import * as m from '#lib/paraglide/messages.js';
	import { checkupText, sortBySeverity } from '#lib/storage/checkup.ts';
	import { cn } from '#lib/utils.ts';

	/*
	 * What to watch (Administration > Overview, #278): the quotas past their
	 * alert threshold, the alerts of the storage checkup, and the uploads
	 * refused these 30 days once the server counts them. Each tile links to
	 * the tab that sets the thing.
	 */
	let { overview }: { overview: AdminOverview } = $props();

	const bytes = (n: number) => formatBytes(n, getLocale());
	const findings = $derived(sortBySeverity(overview.findings));
	const empty = $derived(
		overview.watch.length === 0 && findings.length === 0 && !hasRefusals(overview)
	);

	function title(e: OverviewEntry): string {
		const params = { name: e.name, percent: entryPercent(e) ?? 0 };
		return e.state === 'alert'
			? m.admin_overview_watch_alert(params)
			: e.state === 'full'
				? m.admin_overview_watch_full(params)
				: m.admin_overview_watch_over(params);
	}

	const link =
		'inline-flex items-center text-sm font-semibold text-primary-ink hover:underline focus-visible:underline focus-visible:outline-none';
</script>

<section
	class="rounded-xl border border-border bg-card p-5"
	aria-labelledby="overview-watch-title"
	data-card="watch"
>
	<h3 id="overview-watch-title" class="text-base font-semibold">
		{m.admin_overview_watch_title()}
	</h3>

	{#if empty}
		<div class="mt-3 flex gap-3 rounded-lg bg-success-soft p-3" data-testid="watch-empty">
			<CircleCheckIcon class="mt-0.5 size-5 shrink-0 text-success" aria-hidden="true" />
			<div>
				<p class="font-semibold">{m.admin_overview_watch_empty()}</p>
				<p class="text-sm text-muted-foreground">{m.admin_overview_watch_empty_text()}</p>
			</div>
		</div>
	{:else}
		<ul class="mt-3 flex flex-col gap-3">
			{#each overview.watch as e (e.kind + e.id)}
				{const alert = $derived(e.state === 'alert')}
				<li
					class={cn(
						'flex gap-3 rounded-lg p-3',
						alert ? 'bg-warning-soft' : 'bg-destructive-soft'
					)}
					data-watch={e.kind}
					data-state={e.state}
				>
					<TriangleAlertIcon
						class={cn(
							'mt-0.5 size-5 shrink-0',
							alert ? 'text-warning' : 'text-destructive'
						)}
						aria-hidden="true"
					/>
					<div class="min-w-0">
						<p class="font-semibold break-words">{title(e)}</p>
						<p class="text-sm tabular-nums">
							{m.admin_overview_watch_used({
								used: bytes(e.usedBytes),
								limit: bytes(e.limitBytes ?? 0)
							})}
						</p>
						<p class="mt-1 flex flex-wrap gap-x-4 gap-y-1">
							<a href={resolve(entryRoute(e))} class={link}>
								{m.admin_overview_watch_open()}
							</a>
							<a href={resolve('/(app)/admin/quotas')} class={link}>
								{m.admin_overview_watch_quotas()}
							</a>
						</p>
					</div>
				</li>
			{/each}
			{#each findings as finding (finding.id)}
				{const words = $derived(checkupText(finding))}
				{const problem = $derived(finding.status === 'problem')}
				<li
					class={cn(
						'flex gap-3 rounded-lg p-3',
						problem ? 'bg-destructive-soft' : 'bg-warning-soft'
					)}
					data-finding={finding.id}
					data-status={finding.status}
				>
					{#if problem}
						<CircleAlertIcon
							class="mt-0.5 size-5 shrink-0 text-destructive"
							aria-hidden="true"
						/>
					{:else}
						<TriangleAlertIcon
							class="mt-0.5 size-5 shrink-0 text-warning"
							aria-hidden="true"
						/>
					{/if}
					<div class="min-w-0">
						<p class="font-semibold break-words">{words.title}</p>
						<p class="text-sm break-words">{words.text}</p>
						{#if words.todo}<p class="text-sm break-words">{words.todo}</p>{/if}
						<p class="mt-1">
							<a href={resolve('/(app)/admin/storage')} class={link}>
								{m.admin_overview_findings_open()}
							</a>
						</p>
					</div>
				</li>
			{/each}
			{#if hasRefusals(overview)}
				<li class="flex gap-3 rounded-lg bg-accent p-3" data-testid="watch-refused">
					<BanIcon
						class="mt-0.5 size-5 shrink-0 text-muted-foreground"
						aria-hidden="true"
					/>
					<div class="min-w-0">
						<p class="font-semibold">
							{m.admin_overview_refused_title({
								count: overview.refused30d.quota + overview.refused30d.fileType
							})}
						</p>
						<p class="text-sm">
							{m.admin_overview_refused_text({
								quota: overview.refused30d.quota,
								fileType: overview.refused30d.fileType
							})}
						</p>
						<p class="mt-1">
							<a href={resolve('/(app)/admin/quotas')} class={link}>
								{m.admin_overview_refused_open()}
							</a>
						</p>
					</div>
				</li>
			{/if}
		</ul>
	{/if}
</section>
