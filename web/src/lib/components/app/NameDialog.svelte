<script lang="ts">
	import { untrack } from 'svelte';
	import { Button, buttonVariants } from '#lib/components/ui/button/index.ts';
	import * as Dialog from '#lib/components/ui/dialog/index.ts';
	import { Input } from '#lib/components/ui/input/index.ts';
	import { submitName } from '#lib/files/actions.ts';
	import { explorer, files } from '#lib/files/explorer.svelte.ts';
	import {
		action_cancel,
		action_create,
		action_new_folder,
		action_rename,
		action_save,
		dialog_new_folder_description,
		dialog_rename_description,
		field_folder_name
	} from '#lib/paraglide/messages.js';
	import { stemLength } from '#lib/shell/keys.ts';
	import { shell } from '#lib/shell/shell.svelte.ts';

	/*
	 * One dialog for the two things that ask for a name: a new folder and a
	 * rename. A name this screen refuses (a bad character, one already in the
	 * folder) is shown under the field, in words; the dialog closes at once on any
	 * other, and the server's refusal comes as a toast that reopens it. Focus goes to the field when it opens
	 * and comes back to what opened it when it closes (the dialog does both).
	 */
	const target = $derived(
		shell.dialog?.kind === 'rename'
			? (files.entries.find((entry) => entry.id === (shell.dialog as { id: string }).id) ??
					null)
			: null
	);
	const renaming = $derived(shell.dialog?.kind === 'rename');
	let name = $state('');
	let error = $state<string | null>(null);

	// Starts from the current name when renaming, empty for a new folder. Only
	// opening the dialog resets the field: a reload of the folder (an upload
	// finishing) makes new entry objects and must not erase what was typed.
	let wasOpen = false;
	$effect(() => {
		const open = shell.dialog !== null;
		if (open && !wasOpen) {
			// A dialog reopened after the server refused starts from what was typed.
			const draft = untrack(() => shell.dialog?.draft);
			name = untrack(() => draft?.name ?? target?.name ?? '');
			error = draft?.error ?? null;
		}
		wasOpen = open;
	});

	// Focus goes to the field once bits-ui has recorded the opener, so Escape
	// and the buttons give focus back to it.
	function focusField(event: Event) {
		event.preventDefault();
		const input = document.getElementById('entry-name') as HTMLInputElement | null;
		input?.focus();
		// A rename selects the name without its extension, so typing keeps ".pdf".
		if (target && target.kind !== 'folder')
			input?.setSelectionRange(0, stemLength(input.value));
		else input?.select();
	}

	// The dialog closes at once when the name passes here; the server's answer
	// comes later, as a toast (see submitName).
	function onsubmit(event: SubmitEvent) {
		event.preventDefault();
		error = submitName(name);
	}
</script>

<Dialog.Root bind:open={() => shell.dialog !== null, (open) => !open && (shell.dialog = null)}>
	<Dialog.Content onOpenAutoFocus={focusField}>
		<form class="grid gap-4" {onsubmit}>
			<Dialog.Header>
				<Dialog.Title>{renaming ? action_rename() : action_new_folder()}</Dialog.Title>
				<Dialog.Description>
					{renaming
						? dialog_rename_description({ name: target?.name ?? '' })
						: dialog_new_folder_description({ folder: explorer.title })}
				</Dialog.Description>
			</Dialog.Header>
			<label for="entry-name" class="text-sm font-semibold">{field_folder_name()}</label>
			<div class="grid gap-1.5">
				<Input
					id="entry-name"
					bind:value={name}
					autocomplete="off"
					aria-invalid={error ? true : undefined}
					aria-describedby={error ? 'entry-name-error' : undefined}
					oninput={() => (error = null)}
				/>
				{#if error}
					<p id="entry-name-error" role="alert" class="text-sm text-destructive">
						{error}
					</p>
				{/if}
			</div>
			<Dialog.Footer>
				<!-- type=button: as the first button of the form, a default one would take Enter and cancel. -->
				<Dialog.Close type="button" class={buttonVariants({ variant: 'ghost' })}>
					{action_cancel()}
				</Dialog.Close>
				<Button type="submit" disabled={!name.trim()}>
					{renaming ? action_save() : action_create()}
				</Button>
			</Dialog.Footer>
		</form>
	</Dialog.Content>
</Dialog.Root>
