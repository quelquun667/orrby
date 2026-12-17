<script lang="ts">
	import ConfirmDialog from '#lib/components/app/ConfirmDialog.svelte';
	import * as m from '#lib/paraglide/messages.js';

	/*
	 * The question before the files are decrypted. While an old S3 storage that
	 * is itself encrypted is kept (a move made with the encryption on), the
	 * window says to keep the recovery key until it is erased (B-B15). Focus
	 * starts on Cancel, and goes back to the button that opened it.
	 */
	let {
		open = $bindable(false),
		oldKept = false,
		onconfirm
	}: {
		open?: boolean;
		/** An old S3 storage is kept. */
		oldKept?: boolean;
		onconfirm: () => Promise<void> | void;
	} = $props();
</script>

<ConfirmDialog
	bind:open
	title={m.crypt_disable_title()}
	description={m.crypt_disable_text()}
	extra={oldKept ? m.crypt_disable_old_storage() : undefined}
	confirmLabel={m.crypt_disable_confirm()}
	cancelLabel={m.action_cancel()}
	{onconfirm}
/>
