<script lang="ts">
	import CircleAlertIcon from '@lucide/svelte/icons/circle-alert';
	import type { StorageMove } from '#lib/api/types.ts';
	import ConfirmDialog from '#lib/components/app/ConfirmDialog.svelte';
	import { Button } from '#lib/components/ui/button/index.ts';
	import { Progress } from '#lib/components/ui/progress/index.ts';
	import { getLocale } from '#lib/i18n/locale.ts';
	import * as m from '#lib/paraglide/messages.js';
	import {
		controlsOf,
		percentDone,
		progressText,
		reasonText,
		stateText
	} from '#lib/storage/move.ts';

	/*
	 * The copy in progress: a bar in bytes, the files and the data copied,
	 * the time left when the server knows it, the state in words, and the
	 * buttons that make sense in this state. Cancelling asks first (the
	 * copies already made are erased from the new storage). Leaving the page
	 * never stops the copy, so nothing here guards the exit.
	 */
	let {
		move,
		busy = false,
		onpause,
		onresume,
		oncancel
	}: {
		move: StorageMove;
		busy?: boolean;
		onpause: () => void | Promise<void>;
		onresume: () => void | Promise<void>;
		oncancel: () => void | Promise<void>;
	} = $props();

	const locale = getLocale();
	const controls = $derived(controlsOf(move));
	const percent = $derived(percentDone(move));
	const why = $derived(move.state === 'paused' ? reasonText(move) : '');
	let cancelOpen = $state(false);
</script>

<section
	aria-labelledby="move-progress-title"
	class="flex flex-col gap-3"
	data-testid="move-progress"
>
	<div>
		<h3 id="move-progress-title" class="text-lg font-semibold">{m.move_title()}</h3>
		<p class="font-semibold" role="status" data-testid="move-state">{stateText(move.state)}</p>
	</div>
	<div class="flex flex-col gap-3 rounded-lg border border-border p-4">
		<Progress value={percent} aria-label={m.move_progress_label()} />
		<p class="text-sm text-muted-foreground" data-testid="move-progress-text">
			{percent} % · {progressText(move, locale)}
		</p>
		{#if why && move.reason === 'admin'}
			<!-- A pause the administrator asked for is no problem: said plainly, not as an alert. -->
			<p class="text-sm text-muted-foreground" data-testid="move-paused-by-admin">{why}</p>
		{:else if why}
			<p role="alert" class="flex items-start gap-1.5 text-sm text-destructive">
				<CircleAlertIcon class="mt-0.5 size-4 shrink-0" aria-hidden="true" />
				<span>{why}</span>
			</p>
		{/if}
		<div class="flex flex-wrap gap-2">
			{#if controls.pause}
				<Button variant="secondary" disabled={busy} onclick={() => onpause()}>
					{m.move_pause()}
				</Button>
			{/if}
			{#if controls.resume}
				<Button disabled={busy} onclick={() => onresume()}>{m.move_resume()}</Button>
			{/if}
			{#if controls.cancel}
				<Button variant="ghost" disabled={busy} onclick={() => (cancelOpen = true)}>
					{m.move_cancel()}
				</Button>
			{/if}
		</div>
	</div>
</section>

<ConfirmDialog
	bind:open={cancelOpen}
	title={m.move_cancel_title()}
	description={m.move_cancel_text()}
	confirmLabel={m.move_cancel_confirm()}
	cancelLabel={m.move_cancel_keep()}
	onconfirm={oncancel}
/>
