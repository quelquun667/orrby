<script lang="ts">
	import { Button, buttonVariants } from '#lib/components/ui/button/index.ts';
	import * as Dialog from '#lib/components/ui/dialog/index.ts';
	import * as m from '#lib/paraglide/messages.js';
	import { pending } from './pending.svelte.ts';

	/*
	 * The window of LeaveGuard: three buttons, focus on "Stay", the choice that
	 * loses nothing. The guard decides when it is open and what each button does.
	 * While a save runs (`waiting`, #156) it says so, offers "Stay" only, and
	 * lets Escape close it: leaving goes on by itself once the save has ended.
	 */
	let {
		open,
		waiting = false,
		onstay,
		ondiscard,
		onsave,
		onclosefocus
	}: {
		open: boolean;
		waiting?: boolean;
		onstay: () => void;
		ondiscard: () => void;
		onsave: () => void;
		onclosefocus?: (event: Event) => void;
	} = $props();

	let stayButton = $state<HTMLButtonElement | null>(null);

	function focusStay(event: Event) {
		event.preventDefault();
		stayButton?.focus();
	}
</script>

<Dialog.Root
	{open}
	onOpenChange={(next) => {
		if (!next && (waiting || !pending.saving)) onstay();
	}}
>
	<Dialog.Content
		onOpenAutoFocus={focusStay}
		onCloseAutoFocus={onclosefocus}
		showCloseButton={false}
	>
		<Dialog.Header>
			<Dialog.Title>{waiting ? m.leave_saving_title() : m.leave_title()}</Dialog.Title>
			<Dialog.Description>
				{waiting ? m.leave_saving_text() : m.leave_text()}
			</Dialog.Description>
		</Dialog.Header>
		<Dialog.Footer class="sm:flex-wrap">
			<Dialog.Close
				bind:ref={stayButton}
				disabled={!waiting && pending.saving}
				class={buttonVariants({ variant: 'ghost' })}
			>
				{m.leave_stay()}
			</Dialog.Close>
			{#if !waiting}
				<Button variant="secondary" disabled={pending.saving} onclick={ondiscard}>
					{m.leave_discard()}
				</Button>
				<Button loading={pending.saving} onclick={onsave}>{m.leave_save()}</Button>
			{/if}
		</Dialog.Footer>
	</Dialog.Content>
</Dialog.Root>
