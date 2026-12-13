<script lang="ts">
	import { untrack } from 'svelte';
	import { Button, buttonVariants } from '#lib/components/ui/button/index.ts';
	import * as Dialog from '#lib/components/ui/dialog/index.ts';
	import { focusFirstControl } from '#lib/components/ui/dialog/focus.ts';
	import { Input } from '#lib/components/ui/input/index.ts';
	import * as m from '#lib/paraglide/messages.js';

	/*
	 * Asks for the name of a calendar or a list, to create one or rename one.
	 * The focus enters on the field, Tab stays inside, Escape closes, and the
	 * focus goes back to the button that opened it. `onsubmit` may refuse (it
	 * throws): the dialog stays open and the caller says why.
	 */
	let {
		open = $bindable(false),
		title,
		label,
		initial = '',
		onsubmit
	}: {
		open: boolean;
		title: string;
		label: string;
		initial?: string;
		onsubmit: (name: string) => Promise<void>;
	} = $props();

	let name = $state('');
	let busy = $state(false);

	// Only opening the dialog resets the field: a parent that recomputes
	// `initial` while the person types must not erase what was typed.
	$effect(() => {
		if (open) name = untrack(() => initial);
	});

	async function submit(event: SubmitEvent) {
		event.preventDefault();
		busy = true;
		try {
			await onsubmit(name.trim());
			open = false;
		} catch {
			// The caller showed the reason; the dialog stays for another try.
		} finally {
			busy = false;
		}
	}
</script>

<Dialog.Root bind:open>
	<Dialog.Content onOpenAutoFocus={focusFirstControl}>
		<form class="grid gap-4" onsubmit={submit} data-slot="name-input-dialog">
			<Dialog.Header>
				<Dialog.Title>{title}</Dialog.Title>
			</Dialog.Header>
			<label class="grid gap-1 text-sm font-medium">
				{label}
				<Input bind:value={name} maxlength={100} autocomplete="off" />
			</label>
			<Dialog.Footer>
				<Dialog.Close type="button" class={buttonVariants({ variant: 'ghost' })}>
					{m.action_cancel()}
				</Dialog.Close>
				<Button type="submit" loading={busy} disabled={name.trim() === ''}>
					{m.action_save()}
				</Button>
			</Dialog.Footer>
		</form>
	</Dialog.Content>
</Dialog.Root>
