<script lang="ts">
	import CircleAlertIcon from '@lucide/svelte/icons/circle-alert';
	import CircleCheckIcon from '@lucide/svelte/icons/circle-check';
	import CircleHelpIcon from '@lucide/svelte/icons/circle-help';
	import TriangleAlertIcon from '@lucide/svelte/icons/triangle-alert';
	import type { Component } from 'svelte';
	import type { CheckFinding, CheckStatus } from '#lib/api/types.ts';
	import * as m from '#lib/paraglide/messages.js';
	import { checkupText, sortBySeverity, statusLabel } from '#lib/storage/checkup.ts';
	import { cn } from '#lib/utils.ts';

	/*
	 * One line per finding: an icon, the status in words (never the colour
	 * alone), what is checked, what was found and what to do. Sorted from the
	 * most serious to the least, unless the order means something (the steps of
	 * a connection test).
	 */
	let {
		findings,
		sort = true,
		label,
		class: className
	}: {
		findings: readonly CheckFinding[];
		/** False keeps the server's order. */
		sort?: boolean;
		/** The accessible name of the list. */
		label: string;
		class?: string;
	} = $props();

	const rows = $derived(sort ? sortBySeverity(findings) : [...findings]);

	const LOOK: Record<CheckStatus, { icon: Component; icon_class: string; badge: string }> = {
		ok: {
			icon: CircleCheckIcon,
			icon_class: 'text-success',
			badge: 'bg-success-soft text-success'
		},
		warning: {
			icon: TriangleAlertIcon,
			icon_class: 'text-warning',
			badge: 'bg-warning-soft text-warning'
		},
		problem: {
			icon: CircleAlertIcon,
			icon_class: 'text-destructive',
			badge: 'bg-destructive-soft text-destructive'
		},
		unchecked: {
			icon: CircleHelpIcon,
			icon_class: 'text-muted-foreground',
			badge: 'bg-accent text-muted-foreground'
		}
	};
</script>

<ul
	aria-label={label}
	class={cn(
		'divide-y divide-border overflow-hidden rounded-lg border border-border-strong',
		className
	)}
>
	{#each rows as finding (finding.id)}
		{const look = $derived(LOOK[finding.status])}
		{const words = $derived(checkupText(finding))}
		<li class="flex gap-3 p-3" data-status={finding.status} data-check={finding.id}>
			<look.icon class={cn('mt-0.5 size-5 shrink-0', look.icon_class)} aria-hidden="true" />
			<div class="min-w-0 flex-1">
				<p class="flex flex-wrap items-center gap-x-2 gap-y-1">
					<span class="font-semibold">{words.title}</span>
					<span
						class={cn(
							'rounded inline-flex h-5 items-center px-1.5 text-xs font-semibold whitespace-nowrap',
							look.badge
						)}
					>
						{statusLabel(finding.status)}
					</span>
				</p>
				<p class="mt-0.5 break-words">{words.text}</p>
				{#if words.reminder}
					<p class="mt-1 text-sm break-words text-muted-foreground">{words.reminder}</p>
				{/if}
				{#if words.todo}
					<p class="mt-1 text-sm break-words text-muted-foreground">
						<span class="font-semibold text-foreground">{m.checkup_todo_label()}</span>
						{words.todo}
					</p>
				{/if}
			</div>
		</li>
	{/each}
</ul>
