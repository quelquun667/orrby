<script lang="ts">
	import CircleAlertIcon from '@lucide/svelte/icons/circle-alert';
	import InfoIcon from '@lucide/svelte/icons/info';
	import type { FilesCryptState, OldStorage, StorageMove } from '#lib/api/types.ts';
	import ConfirmDialog from '#lib/components/app/ConfirmDialog.svelte';
	import { Button } from '#lib/components/ui/button/index.ts';
	import { formatBytes, formatExactDate } from '#lib/i18n/format.ts';
	import { getLocale } from '#lib/i18n/locale.ts';
	import * as m from '#lib/paraglide/messages.js';
	import {
		eraseConfirmText,
		forgetConfirmText,
		eraseProgressText,
		forgetMissingText,
		oldReasonText,
		whereText
	} from '#lib/storage/move.ts';

	/*
	 * The storage Orrby left behind: where it is, how much it holds, since
	 * when, and the three things to do with it. "Erase" deletes only the
	 * files Orrby had copied, after a question and the password; "Forget"
	 * leaves everything in place and says the person must empty it by hand;
	 * "Remind me" only shows after 30 days. While an erase runs, only its
	 * progress is shown. Both big actions ask first, with the safe answer
	 * focused.
	 */
	let {
		old,
		encryption,
		move = null,
		busy = false,
		onerase,
		onforget,
		onremind
	}: {
		old: OldStorage;
		/** The last move: its state tells an erase is running, its reason why one stopped. */
		move?: StorageMove | null;
		busy?: boolean;
		/** 1.12.0: the state of the encryption of the files; the old S3 bucket keeps them in the clear unless it is off. */
		encryption?: FilesCryptState;
		onerase: () => void | Promise<void>;
		onforget: () => void | Promise<void>;
		onremind: () => void | Promise<void>;
	} = $props();

	const locale = getLocale();
	const where = $derived(whereText(old.side));
	const erasing = $derived(move?.state === 'old_deleting');
	const why = $derived(erasing ? '' : oldReasonText(move));
	let eraseOpen = $state(false);
	let forgetOpen = $state(false);
</script>

<section aria-labelledby="old-storage-title" class="flex flex-col gap-3" data-testid="old-storage">
	<div class="flex flex-col gap-3 rounded-lg border border-border p-4">
		<h3 id="old-storage-title" class="text-lg font-semibold">
			{m.move_old_title({
				where,
				size: formatBytes(old.bytes, locale),
				date: formatExactDate(new Date(old.keptSince), locale)
			})}
		</h3>
		<p class="flex items-start gap-2 text-sm text-muted-foreground">
			<InfoIcon class="mt-0.5 size-4 shrink-0" aria-hidden="true" />
			{m.move_old_warning()}
		</p>
		{#if old.side.backend === 's3' && encryption !== undefined && encryption !== 'off'}
			<p class="text-sm" data-testid="old-storage-plain">
				{m.crypt_warn_old_storage({ bucket: old.side.s3?.bucket ?? '' })}
			</p>
		{/if}
		{#if erasing}
			<p role="status" data-testid="old-erase-progress">
				{eraseProgressText(old.erasedObjects, old.objects, locale)}
			</p>
		{:else}
			{#if why}
				<p role="alert" class="flex items-start gap-1.5 text-sm text-destructive">
					<CircleAlertIcon class="mt-0.5 size-4 shrink-0" aria-hidden="true" />
					<span>{why}</span>
				</p>
			{/if}
			<div class="flex flex-wrap gap-2">
				<Button variant="destructive" disabled={busy} onclick={() => (eraseOpen = true)}>
					{m.move_old_erase()}
				</Button>
				<Button variant="secondary" disabled={busy} onclick={() => (forgetOpen = true)}>
					{m.move_old_forget()}
				</Button>
				{#if old.remind}
					<Button variant="ghost" disabled={busy} onclick={() => onremind()}>
						{m.move_old_remind_later()}
					</Button>
				{/if}
			</div>
		{/if}
	</div>
</section>

<ConfirmDialog
	bind:open={eraseOpen}
	title={m.move_old_erase_title()}
	description={`${eraseConfirmText(where, old.objects, locale)} ${m.move_old_erase_restored()}`}
	confirmLabel={m.move_old_erase_button()}
	onconfirm={onerase}
/>
<ConfirmDialog
	bind:open={forgetOpen}
	title={m.move_old_forget_title()}
	description={[forgetConfirmText(where, old.objects, locale), forgetMissingText(move)]
		.filter(Boolean)
		.join(' ')}
	confirmLabel={m.move_old_forget_button()}
	onconfirm={onforget}
/>
