<script lang="ts">
	import CircleAlertIcon from '@lucide/svelte/icons/circle-alert';
	import CircleCheckIcon from '@lucide/svelte/icons/circle-check';
	import type { StorageMove } from '#lib/api/types.ts';
	import ConfirmDialog from '#lib/components/app/ConfirmDialog.svelte';
	import { Button } from '#lib/components/ui/button/index.ts';
	import * as m from '#lib/paraglide/messages.js';
	import { getLocale } from '#lib/i18n/locale.ts';
	import { failedText, whereText } from '#lib/storage/move.ts';

	/*
	 * How a move ended while the page is open: the new storage in use (with
	 * the number of files copied and checked), or the failure with its reason
	 * and "Retry". After a failure Orrby still uses the old storage; the move
	 * can be retried or cancelled (the copies made are then erased).
	 */
	let {
		move,
		busy = false,
		onretry,
		oncancel
	}: {
		move: StorageMove;
		busy?: boolean;
		onretry: () => void | Promise<void>;
		oncancel: () => void | Promise<void>;
	} = $props();

	let cancelOpen = $state(false);
	const failed = $derived(move.state === 'failed');
</script>

<section aria-labelledby="move-result-title" class="flex flex-col gap-3" data-testid="move-result">
	<h3 id="move-result-title" class="text-lg font-semibold">{m.move_title()}</h3>
	{#if failed}
		<div
			role="alert"
			class="flex items-start gap-3 rounded-lg border border-destructive bg-destructive-soft p-4"
		>
			<CircleAlertIcon class="mt-0.5 size-5 shrink-0 text-destructive" aria-hidden="true" />
			<div class="min-w-0 flex-1">
				<p>{failedText(move, getLocale())}</p>
				<div class="mt-3 flex flex-wrap gap-2">
					<Button disabled={busy} onclick={() => onretry()}>{m.action_retry()}</Button>
					<Button variant="ghost" disabled={busy} onclick={() => (cancelOpen = true)}>
						{m.move_cancel()}
					</Button>
				</div>
			</div>
		</div>
	{:else}
		<p
			role="status"
			class="flex items-start gap-3 rounded-lg border border-border bg-success-soft p-4"
		>
			<CircleCheckIcon class="mt-0.5 size-5 shrink-0 text-success" aria-hidden="true" />
			<span>
				{m.move_done({
					target: whereText(move.target),
					objects: new Intl.NumberFormat().format(move.totalObjects)
				})}
			</span>
		</p>
	{/if}
</section>

<ConfirmDialog
	bind:open={cancelOpen}
	title={m.move_cancel_title()}
	description={m.move_cancel_text()}
	confirmLabel={m.move_cancel_confirm()}
	cancelLabel={m.move_cancel_keep()}
	onconfirm={oncancel}
/>
