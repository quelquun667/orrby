<script lang="ts">
	import FileIcon from '@lucide/svelte/icons/file';
	import FolderIcon from '@lucide/svelte/icons/folder';
	import { Button } from '#lib/components/ui/button/index.ts';
	import * as Dialog from '#lib/components/ui/dialog/index.ts';
	import { conflictPrompt } from '#lib/files/conflict.svelte.ts';
	import type { Choice } from '#lib/files/conflicts.ts';
	import { formatBytes } from '#lib/i18n/format.ts';
	import { getLocale } from '#lib/i18n/locale.ts';
	import * as m from '#lib/paraglide/messages.js';

	/*
	 * "This name is already taken": Replace, Keep both or Skip, with an option
	 * to give the same answer to the other conflicts of the upload or the move. Focus
	 * starts on Keep both, the answer that loses nothing, so a stray Enter
	 * never replaces; it stays inside; Escape counts as Skip; focus goes back
	 * to what had it before the question.
	 */
	const locale = getLocale();
	const question = $derived(conflictPrompt.current);

	let all = $state(false);
	let safest = $state<HTMLButtonElement | null>(null);

	// The option starts off for each conflict.
	$effect(() => {
		if (question) all = false;
	});

	function answer(choice: Choice, forAll = all) {
		conflictPrompt.answer({ choice, all: forAll && (question?.remaining ?? 0) > 0 });
	}

	function focusSafest(event: Event) {
		event.preventDefault();
		safest?.focus();
	}

	function restoreFocus(event: Event) {
		const opener = conflictPrompt.opener;
		if (!opener?.isConnected) return;
		event.preventDefault();
		opener.focus();
	}
</script>

{#snippet describe(isDir: boolean, size: number)}
	{#if isDir}
		<FolderIcon class="size-4 shrink-0" aria-hidden="true" />
		{m.conflict_kind_folder()}
	{:else}
		<FileIcon class="size-4 shrink-0" aria-hidden="true" />
		{m.conflict_kind_file({ size: formatBytes(size, locale) })}
	{/if}
{/snippet}

<Dialog.Root
	open={question !== null}
	onOpenChange={(open) => {
		if (!open) answer('skip', false);
	}}
>
	<Dialog.Content
		showCloseButton={false}
		onOpenAutoFocus={focusSafest}
		onCloseAutoFocus={restoreFocus}
	>
		{#if question}
			{const { conflict, remaining, kind } = $derived(question)}
			<Dialog.Header>
				<Dialog.Title class="break-all">
					{m.conflict_title({ name: conflict.incoming.name })}
				</Dialog.Title>
				<Dialog.Description>{m.conflict_text()}</Dialog.Description>
			</Dialog.Header>
			<dl
				class="grid grid-cols-[auto_1fr] gap-x-4 gap-y-2 rounded-lg bg-secondary p-3 text-sm"
			>
				<dt class="font-semibold">{m.conflict_existing()}</dt>
				<dd class="flex items-center gap-1.5">
					{@render describe(conflict.existing.isDir, conflict.existing.size)}
				</dd>
				<dt class="font-semibold">
					{kind === 'move'
						? m.conflict_incoming_move()
						: kind === 'copy'
							? m.conflict_incoming_copy()
							: m.conflict_incoming()}
				</dt>
				<dd class="flex items-center gap-1.5">
					{@render describe(conflict.incoming.isDir, conflict.incoming.size)}
				</dd>
			</dl>
			{#if !conflict.existing.hidden}
				<p class="text-sm text-muted-foreground">
					{conflict.inPlace
						? m.conflict_replace_hint_version()
						: m.conflict_replace_hint()}
				</p>
			{/if}
			{#if conflict.existing.isDir && !conflict.existing.hidden}
				<p class="text-sm font-semibold">
					{m.conflict_folder_warning({ name: conflict.existing.name })}
				</p>
			{/if}
			{#if remaining > 0}
				<p class="text-sm text-muted-foreground">
					{m.conflict_remaining({ count: remaining })}
				</p>
				<label class="flex cursor-pointer items-start gap-2.5 text-sm">
					<input
						type="checkbox"
						bind:checked={all}
						class="mt-0.5 size-4 shrink-0 cursor-pointer accent-primary"
					/>
					{kind === 'move'
						? m.conflict_all_move({ count: remaining })
						: kind === 'copy'
							? m.conflict_all_copy({ count: remaining })
							: m.conflict_all({ count: remaining })}
				</label>
			{/if}
			<Dialog.Footer class="flex-col sm:flex-row sm:flex-wrap sm:justify-start">
				<!-- An item hidden from the person cannot be replaced (a copy's refusal names only its name). -->
				{#if !conflict.existing.hidden}
					<Button onclick={() => answer('replace')}>
						{m.conflict_replace()}
					</Button>
				{/if}
				<Button bind:ref={safest} variant="secondary" onclick={() => answer('keep')}>
					{m.conflict_keep()}
				</Button>
				<Button variant="ghost" onclick={() => answer('skip')}>{m.conflict_skip()}</Button>
			</Dialog.Footer>
		{/if}
	</Dialog.Content>
</Dialog.Root>
