<script lang="ts">
	import { Button, buttonVariants } from '#lib/components/ui/button/index.ts';
	import * as Dialog from '#lib/components/ui/dialog/index.ts';
	import { action_cancel } from '#lib/paraglide/messages.js';

	/*
	 * A question with two answers. The dialog takes focus when it opens, keeps
	 * Tab inside and gives focus back to what opened it. Focus starts on
	 * Cancel, so a stray Enter never confirms something that cannot be undone.
	 */
	let {
		open = $bindable(false),
		title,
		description,
		confirmLabel,
		cancelLabel,
		extra,
		onconfirm
	}: {
		open?: boolean;
		title: string;
		description: string;
		confirmLabel: string;
		/** The label of the safe answer, where "Cancel" would be taken for the action itself. */
		cancelLabel?: string;
		/** A second sentence under the description (what else the action takes with it). */
		extra?: string;
		onconfirm: () => Promise<void> | void;
	} = $props();

	let pending = $state(false);
	let cancelButton = $state<HTMLButtonElement | null>(null);

	// Focus goes to Cancel once bits-ui has recorded the opener, so Escape and
	// the buttons give focus back to it. The event is not stopped: bits-ui's own
	// choice (the first button) is Cancel too, and it leaves the focus where it
	// is once it is inside the dialog, so stopping it changed nothing.
	function focusCancel() {
		cancelButton?.focus();
	}

	async function confirm() {
		pending = true;
		try {
			await onconfirm();
		} finally {
			pending = false;
			open = false;
		}
	}
</script>

<Dialog.Root bind:open>
	<Dialog.Content onOpenAutoFocus={focusCancel}>
		<Dialog.Header>
			<Dialog.Title>{title}</Dialog.Title>
			<Dialog.Description>{description}</Dialog.Description>
			{#if extra}<p data-testid="confirm-extra" class="text-sm font-medium">{extra}</p>{/if}
		</Dialog.Header>
		<Dialog.Footer>
			<Dialog.Close class={buttonVariants({ variant: 'ghost' })} bind:ref={cancelButton}>
				{cancelLabel ?? action_cancel()}
			</Dialog.Close>
			<Button variant="destructive" disabled={pending} onclick={confirm}>
				{confirmLabel}
			</Button>
		</Dialog.Footer>
	</Dialog.Content>
</Dialog.Root>
