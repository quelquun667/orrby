<script lang="ts">
	import Field from '#lib/components/auth/Field.svelte';
	import { Button, buttonVariants } from '#lib/components/ui/button/index.ts';
	import * as Dialog from '#lib/components/ui/dialog/index.ts';
	import * as m from '#lib/paraglide/messages.js';
	import { removalConfirmed } from '#lib/storage/mounts.ts';

	/*
	 * Removing a mounted space from Orrby. It says what is forgotten and what
	 * stays on the disk, and asks to type the space's name because the index,
	 * the access and the links cannot be brought back. Confirming marks the
	 * removal as pending; the page applies it on "Save". Focus enters on the
	 * name field, Tab stays inside, Escape closes, focus goes back to the
	 * button that opened it.
	 */
	let {
		open = $bindable(false),
		name,
		onconfirm
	}: {
		open?: boolean;
		/** The space's current name: what has to be typed. */
		name: string;
		onconfirm: (typed: string) => void;
	} = $props();

	let typed = $state('');
	let input = $state<HTMLInputElement | null>(null);
	const ready = $derived(removalConfirmed(typed, name));

	// A fresh dialog each time it opens.
	$effect(() => {
		if (open) typed = '';
	});

	function focusField(event: Event) {
		event.preventDefault();
		input?.focus();
	}

	function confirm() {
		if (!ready) return;
		onconfirm(typed.trim());
		open = false;
	}
</script>

<Dialog.Root bind:open>
	<Dialog.Content onOpenAutoFocus={focusField} class="max-h-[92dvh] overflow-y-auto">
		<Dialog.Header>
			<Dialog.Title>{m.mount_remove_title({ name })}</Dialog.Title>
			<Dialog.Description>{m.mount_remove_intro()}</Dialog.Description>
		</Dialog.Header>

		<form
			class="grid gap-4"
			novalidate
			onsubmit={(event) => {
				event.preventDefault();
				confirm();
			}}
		>
			<div class="grid gap-3 sm:grid-cols-2">
				<section
					aria-labelledby="mount-forgotten"
					class="rounded-lg border border-border-strong p-3"
				>
					<h3 id="mount-forgotten" class="font-semibold">{m.mount_remove_forgotten()}</h3>
					<ul class="mt-1 list-disc ps-5 text-sm">
						<li>{m.mount_remove_forgotten_index()}</li>
						<li>{m.mount_remove_forgotten_access()}</li>
						<li>{m.mount_remove_forgotten_links()}</li>
					</ul>
				</section>
				<section
					aria-labelledby="mount-kept"
					class="rounded-lg border border-border-strong bg-secondary p-3"
				>
					<h3 id="mount-kept" class="font-semibold">{m.mount_remove_kept()}</h3>
					<ul class="mt-1 list-disc ps-5 text-sm">
						<li>{m.mount_remove_kept_files()}</li>
						<li>{m.mount_remove_kept_trash()}</li>
					</ul>
				</section>
			</div>

			<Field
				id="mount-remove-name"
				label={m.mount_remove_field()}
				hint={m.mount_remove_field_hint({ name })}
				bind:value={typed}
				bind:ref={input}
				autocomplete="off"
				autocapitalize="none"
				spellcheck={false}
			/>
			<p class="text-sm text-muted-foreground">{m.mount_remove_later()}</p>

			<Dialog.Footer>
				<Dialog.Close class={buttonVariants({ variant: 'ghost' })}>
					{m.action_cancel()}
				</Dialog.Close>
				<Button type="submit" variant="destructive" disabled={!ready}>
					{m.mount_remove_confirm()}
				</Button>
			</Dialog.Footer>
		</form>
	</Dialog.Content>
</Dialog.Root>
