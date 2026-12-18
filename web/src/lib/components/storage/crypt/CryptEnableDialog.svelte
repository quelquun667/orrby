<script lang="ts">
	import CircleAlertIcon from '@lucide/svelte/icons/circle-alert';
	import { untrack } from 'svelte';
	import { api } from '#lib/api/index.ts';
	import type { FilesEncryption, FilesEncryptionCheck } from '#lib/api/types.ts';
	import CryptKeyBox from '#lib/components/storage/crypt/CryptKeyBox.svelte';
	import { Button, buttonVariants } from '#lib/components/ui/button/index.ts';
	import * as Dialog from '#lib/components/ui/dialog/index.ts';
	import { focusFirstControl } from '#lib/components/ui/dialog/focus.ts';
	import { formatBytes } from '#lib/i18n/format.ts';
	import { getLocale } from '#lib/i18n/locale.ts';
	import * as m from '#lib/paraglide/messages.js';
	import { errorText, refusalText } from '#lib/storage/crypt.ts';

	/*
	 * The window that turns the encryption on, in two steps: first what the
	 * bucket keeps in the clear and the recovery key to download; then the boxes
	 * that unlock "Start the encryption". Focus enters on the first control, Tab
	 * stays inside, Escape closes, and focus goes back to the button that opened
	 * it. A refusal of the check (a move running, local storage) says why and
	 * offers nothing else. The page owns what follows a start.
	 */
	let {
		open = $bindable(false),
		encryption,
		onstarted
	}: {
		open?: boolean;
		encryption: FilesEncryption;
		/** The server accepted: the state it answered. */
		onstarted: (encryption: FilesEncryption) => void;
	} = $props();

	const locale = getLocale();
	let check = $state<FilesEncryptionCheck | null>(null);
	let checking = $state(false);
	let keyId = $state<string | undefined>(undefined);
	let ready = $state(false);
	let accepted = $state(false);
	let busy = $state(false);
	let error = $state<string | null>(null);
	// The key box is made again each time the window opens: nothing stays ticked.
	let round = $state(0);
	let shown = $state(false);

	const refusal = $derived(check?.refusal);

	// A fresh window each time it opens (only `open` is tracked).
	$effect(() => {
		if (!open) return;
		untrack(() => {
			round += 1;
			check = null;
			error = null;
			busy = false;
			ready = false;
			accepted = false;
			keyId = encryption.keyId;
			shown = encryption.keyId !== undefined && encryption.recoveryShownAt !== undefined;
			checking = true;
			void api
				.filesCryptCheck()
				.then((answer) => (check = answer))
				.catch((failure) => (error = errorText(failure)))
				.finally(() => (checking = false));
		});
	});

	async function start() {
		if (!ready || !keyId || busy) return;
		busy = true;
		error = null;
		try {
			const answer = await api.filesCryptStart({
				keyId,
				keyStored: true,
				acceptPlainCopies: accepted
			});
			open = false;
			onstarted(answer.encryption);
		} catch (failure) {
			error = errorText(failure);
		} finally {
			busy = false;
		}
	}
</script>

<Dialog.Root bind:open>
	<Dialog.Content onOpenAutoFocus={focusFirstControl} data-testid="crypt-enable">
		<Dialog.Header>
			<Dialog.Title>{m.crypt_enable_title()}</Dialog.Title>
			<Dialog.Description>{m.crypt_loss()}</Dialog.Description>
		</Dialog.Header>
		<div class="flex flex-col gap-3 text-sm">
			{#if checking}
				<p role="status" class="text-muted-foreground">{m.crypt_checking()}</p>
			{:else if refusal}
				<p role="alert" class="flex items-start gap-1.5" data-testid="crypt-refusal">
					<CircleAlertIcon
						class="mt-0.5 size-4 shrink-0 text-destructive"
						aria-hidden="true"
					/>
					<span>{refusalText(refusal)}</span>
				</p>
			{:else if check}
				{#if check.objects > 0}
					<p data-testid="crypt-enable-files">
						{m.crypt_enable_files({
							count: new Intl.NumberFormat(locale).format(check.objects),
							size: formatBytes(check.bytes, locale)
						})}
					</p>
				{/if}
				{#key round}
					<CryptKeyBox {check} bind:keyId {shown} bind:ready bind:accepted />
				{/key}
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
			{#if !refusal}
				<Button
					disabled={!ready || busy || checking || !check}
					onclick={start}
					data-testid="crypt-start"
				>
					{m.crypt_start()}
				</Button>
			{/if}
		</Dialog.Footer>
	</Dialog.Content>
</Dialog.Root>
