<script lang="ts">
	import { Button, buttonVariants } from '#lib/components/ui/button/index.ts';
	import * as Dialog from '#lib/components/ui/dialog/index.ts';
	import * as m from '#lib/paraglide/messages.js';
	import { pending } from './pending.svelte.ts';

	/*
	 * The window of LeaveGuard: three buttons, focus on "Stay", the choice that
	 * loses nothing. The guard decides when it is open and what each button does.
	 */
	let {
		open,
		onstay,
		ondiscard,
		onsave
	}: { open: boolean; onstay: () => void; ondiscard: () => void; onsave: () => void } = $props();

	let stayButton = $state<HTMLButtonElement | null>(null);

	function focusStay(event: Event) {
		event.preventDefault();
		stayButton?.focus();
	}
</script>

<Dialog.Root
	{open}
	onOpenChange={(next) => {
		if (!next && !pending.saving) onstay();
	}}
>
	<Dialog.Content onOpenAutoFocus={focusStay} showCloseButton={false}>
		<Dialog.Header>
			<Dialog.Title>{m.leave_title()}</Dialog.Title>
			<Dialog.Description>{m.leave_text()}</Dialog.Description>
		</Dialog.Header>
		<Dialog.Footer class="sm:flex-wrap">
			<Dialog.Close
				bind:ref={stayButton}
				disabled={pending.saving}
				class={buttonVariants({ variant: 'ghost' })}
			>
				{m.leave_stay()}
			</Dialog.Close>
			<Button variant="secondary" disabled={pending.saving} onclick={ondiscard}>
				{m.leave_discard()}
			</Button>
			<Button loading={pending.saving} onclick={onsave}>{m.leave_save()}</Button>
		</Dialog.Footer>
	</Dialog.Content>
</Dialog.Root>
