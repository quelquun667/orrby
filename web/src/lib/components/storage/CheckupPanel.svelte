<script lang="ts">
	import RefreshCwIcon from '@lucide/svelte/icons/refresh-cw';
	import type { CheckFinding } from '#lib/api/types.ts';
	import { Button } from '#lib/components/ui/button/index.ts';
	import { Skeleton } from '#lib/components/ui/skeleton/index.ts';
	import { formatExactDate } from '#lib/i18n/format.ts';
	import { getLocale } from '#lib/i18n/locale.ts';
	import * as m from '#lib/paraglide/messages.js';
	import { summaryText } from '#lib/storage/checkup.ts';
	import CheckupList from './CheckupList.svelte';

	/*
	 * The checkup with its heading, its one-line summary and "Run the checkup
	 * again". The same panel serves the last step of the wizard and
	 * Administration > Storage; the page owns the call.
	 */
	let {
		headingId,
		title,
		intro,
		status,
		findings,
		checkedAt,
		onrun,
		headingLevel = 3
	}: {
		headingId: string;
		title: string;
		intro: string;
		status: 'idle' | 'loading' | 'ready' | 'error';
		findings: readonly CheckFinding[];
		checkedAt?: string;
		onrun: () => void;
		headingLevel?: 2 | 3;
	} = $props();

	const locale = getLocale();
</script>

<section aria-labelledby={headingId} aria-busy={status === 'loading'}>
	<div class="flex flex-wrap items-start justify-between gap-x-4 gap-y-2">
		<div class="min-w-0 flex-1 basis-60">
			<svelte:element this={`h${headingLevel}`} id={headingId} class="text-lg font-semibold">
				{title}
			</svelte:element>
			<p class="text-sm text-muted-foreground">{intro}</p>
		</div>
		<Button variant="secondary" size="sm" loading={status === 'loading'} onclick={onrun}>
			<RefreshCwIcon class="size-4" aria-hidden="true" />
			{m.checkup_rerun()}
		</Button>
	</div>

	<div class="mt-3" aria-live="polite">
		{#if status === 'loading' && findings.length === 0}
			<p class="sr-only">{m.checkup_running()}</p>
			<div class="flex flex-col gap-2">
				<Skeleton class="h-14 w-full" />
				<Skeleton class="h-14 w-full" />
				<Skeleton class="h-14 w-full" />
			</div>
		{:else if status === 'error' && findings.length === 0}
			<p
				role="alert"
				class="flex flex-wrap items-center gap-3 rounded-lg border border-border-strong p-3"
			>
				<span class="flex-1">{m.checkup_error()}</span>
			</p>
		{:else if findings.length > 0}
			<p class="mb-2 font-semibold">
				{summaryText(findings)}
				{#if checkedAt}
					<span class="font-normal text-muted-foreground">
						· {m.checkup_checked_at({
							date: formatExactDate(new Date(checkedAt), locale)
						})}
					</span>
				{/if}
			</p>
			{#if status === 'error'}
				<p role="alert" class="mb-2 text-sm text-destructive">{m.checkup_error()}</p>
			{/if}
			<CheckupList
				{findings}
				label={title}
				class={status === 'loading' ? 'opacity-60' : ''}
			/>
		{/if}
	</div>
</section>
