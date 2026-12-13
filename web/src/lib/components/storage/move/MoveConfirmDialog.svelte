<script lang="ts">
	import CircleAlertIcon from '@lucide/svelte/icons/circle-alert';
	import type { StorageMoveCheck } from '#lib/api/types.ts';
	import { Button, buttonVariants } from '#lib/components/ui/button/index.ts';
	import * as Dialog from '#lib/components/ui/dialog/index.ts';
	import { focusFirstControl } from '#lib/components/ui/dialog/focus.ts';
	import { formatBytes, formatExactDate } from '#lib/i18n/format.ts';
	import { getLocale } from '#lib/i18n/locale.ts';
	import * as m from '#lib/paraglide/messages.js';
	import { needsCapAck } from '#lib/storage/move.ts';

	/*
	 * The last question before a storage move: what will happen, in the order
	 * the person needs it (copy, keep using Orrby, the old storage is kept,
	 * make a backup first, and a smaller cap of old versions when the move
	 * changes it, with a box to tick). Focus enters on the first control, Tab
	 * stays inside, and focus goes back to the button that opened it. The page
	 * owns the call and its error; a window for the password may open on top.
	 */
	let {
		open = $bindable(false),
		check,
		target,
		busy = false,
		error = null,
		onconfirm
	}: {
		open?: boolean;
		check: StorageMoveCheck | null;
		/** Where the files go, in words ("S3 (orrby-files)"). */
		target: string;
		busy?: boolean;
		error?: string | null;
		onconfirm: (ticked: boolean) => void;
	} = $props();

	const locale = getLocale();
	let ticked = $state(false);

	const cap = $derived(check?.historyCap ?? null);
	const needsTick = $derived(needsCapAck(check));
	const lastBackup = $derived(
		check?.lastBackupAt ? formatExactDate(new Date(check.lastBackupAt), locale) : null
	);

	// A fresh window each time: the box is never ticked in advance.
	$effect(() => {
		if (open) ticked = false;
	});
</script>

<Dialog.Root bind:open>
	<Dialog.Content onOpenAutoFocus={focusFirstControl} data-testid="move-confirm">
		<Dialog.Header>
			<Dialog.Title>{m.move_confirm_title()}</Dialog.Title>
			<Dialog.Description>{m.move_confirm_copy({ target })}</Dialog.Description>
		</Dialog.Header>
		<div class="flex flex-col gap-2 text-sm">
			<p>{m.move_confirm_use()}</p>
			<p>{m.move_confirm_old()}</p>
			<p data-testid="move-confirm-backup">
				{lastBackup
					? m.move_confirm_backup({ date: lastBackup })
					: m.move_confirm_no_backup()}
			</p>
			{#if cap}
				<p data-testid="move-confirm-cap" class="font-medium">
					{cap.prunedBytes > 0
						? m.move_confirm_cap({
								from: formatBytes(cap.from, locale),
								to: formatBytes(cap.to, locale),
								pruned: formatBytes(cap.prunedBytes, locale)
							})
						: m.move_confirm_cap_only({
								from: formatBytes(cap.from, locale),
								to: formatBytes(cap.to, locale)
							})}
				</p>
				<label class="flex items-center gap-2 font-medium">
					<input
						type="checkbox"
						class="size-4 accent-primary"
						bind:checked={ticked}
						data-testid="move-confirm-ack"
					/>
					{m.move_confirm_cap_ack()}
				</label>
			{/if}
			{#if error}
				<p role="alert" class="flex items-start gap-1.5 text-destructive">
					<CircleAlertIcon class="mt-0.5 size-4 shrink-0" aria-hidden="true" />
					<span>{error}</span>
				</p>
			{/if}
		</div>
		<Dialog.Footer>
			<Dialog.Close class={buttonVariants({ variant: 'ghost' })}>
				{m.action_cancel()}
			</Dialog.Close>
			<Button
				disabled={busy || (needsTick && !ticked)}
				onclick={() => onconfirm(ticked)}
				data-testid="move-confirm-button"
			>
				{m.move_confirm_button()}
			</Button>
		</Dialog.Footer>
	</Dialog.Content>
</Dialog.Root>
