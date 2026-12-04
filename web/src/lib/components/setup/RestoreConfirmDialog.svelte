<script lang="ts">
	import { Button, buttonVariants } from '#lib/components/ui/button/index.ts';
	import * as Dialog from '#lib/components/ui/dialog/index.ts';
	import * as m from '#lib/paraglide/messages.js';

	/*
	 * The last question before a restore: Orrby puts the backup in place of
	 * the empty installation and restarts by itself, which takes long and
	 * cannot be taken back. Focus enters on "Cancel", the choice that loses
	 * nothing; Tab stays inside, Escape closes, and focus goes back to the
	 * button that opened it. Enter on "Restore" confirms.
	 */
	let {
		open = $bindable(false),
		busy = false,
		onconfirm
	}: {
		open?: boolean;
		busy?: boolean;
		onconfirm: () => void;
	} = $props();

	let cancel = $state<HTMLButtonElement | null>(null);

	function focusCancel(event: Event) {
		event.preventDefault();
		cancel?.focus();
	}
</script>

<Dialog.Root bind:open>
	<Dialog.Content onOpenAutoFocus={focusCancel} data-restore-confirm>
		<Dialog.Header>
			<Dialog.Title>{m.restore_confirm_title()}</Dialog.Title>
			<Dialog.Description>{m.restore_confirm_text()}</Dialog.Description>
		</Dialog.Header>
		<Dialog.Footer>
			<Dialog.Close
				bind:ref={cancel}
				type="button"
				class={buttonVariants({ variant: 'ghost' })}
				disabled={busy}
			>
				{m.action_cancel()}
			</Dialog.Close>
			<Button type="button" loading={busy} onclick={onconfirm} data-restore-confirm-button>
				{m.restore_run_button()}
			</Button>
		</Dialog.Footer>
	</Dialog.Content>
</Dialog.Root>
