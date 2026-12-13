<script lang="ts">
	import CircleAlertIcon from '@lucide/svelte/icons/circle-alert';
	import type { AdminStorage, StorageMoveCheck } from '#lib/api/types.ts';
	import CheckupList from '#lib/components/storage/CheckupList.svelte';
	import { Button } from '#lib/components/ui/button/index.ts';
	import { formatBytes } from '#lib/i18n/format.ts';
	import { getLocale } from '#lib/i18n/locale.ts';
	import * as m from '#lib/paraglide/messages.js';
	import { durationText, refusalText } from '#lib/storage/move.ts';

	/*
	 * What the test of a target found: the checks of the S3 service, one
	 * sentence for the refusal when there is one (the button then stays
	 * off), the size of the move and the time it takes at this speed, or
	 * the free and the needed room of a local disk.
	 */
	let {
		check,
		current,
		onstart,
		startButton = $bindable(null)
	}: {
		check: StorageMoveCheck;
		current: Pick<AdminStorage, 'state'>;
		onstart: () => void;
		startButton?: HTMLButtonElement | null;
	} = $props();

	const locale = getLocale();
	const estimate = $derived(check.estimate);
	const sentence = $derived.by(() => {
		const base = {
			objects: new Intl.NumberFormat(locale).format(estimate.objects),
			size: formatBytes(estimate.bytes, locale)
		};
		if (estimate.freeBytes !== undefined && estimate.needBytes !== undefined) {
			return m.move_estimate_local({
				...base,
				free: formatBytes(estimate.freeBytes, locale),
				need: formatBytes(estimate.needBytes, locale)
			});
		}
		if (estimate.seconds !== undefined) {
			return m.move_estimate({ ...base, duration: durationText(estimate.seconds, locale) });
		}
		return m.move_estimate_plain(base);
	});
</script>

<div class="flex flex-col gap-3" data-testid="move-estimate">
	{#if check.findings.length > 0}
		<CheckupList findings={check.findings} sort={false} label={m.move_check_result()} />
	{/if}
	{#if check.refusal}
		<p role="alert" class="flex items-start gap-1.5 text-destructive">
			<CircleAlertIcon class="mt-0.5 size-4 shrink-0" aria-hidden="true" />
			<span>{refusalText(check.refusal, current)}</span>
		</p>
	{/if}
	{#if check.tooLarge}
		<p class="text-sm text-destructive">
			{m.move_estimate_too_large({
				name: check.tooLarge.name,
				size: formatBytes(check.tooLarge.size, locale)
			})}
		</p>
	{/if}
	<p data-testid="move-estimate-text">{sentence}</p>
	{#if check.orphans}
		<p class="text-sm text-muted-foreground">
			{m.move_estimate_orphans({ count: check.orphans })}
		</p>
	{/if}
	<div>
		<Button bind:ref={startButton} disabled={check.refusal !== ''} onclick={onstart}>
			{m.move_start()}
		</Button>
	</div>
</div>
