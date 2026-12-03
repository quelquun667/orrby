<script lang="ts">
	import Trash2Icon from '@lucide/svelte/icons/trash-2';
	import { toast } from 'svelte-sonner';
	import { ApiError } from '#lib/api/client.ts';
	import { Button, buttonVariants } from '#lib/components/ui/button/index.ts';
	import * as Dialog from '#lib/components/ui/dialog/index.ts';
	import { Input } from '#lib/components/ui/input/index.ts';
	import * as m from '#lib/paraglide/messages.js';
	import type { NotesStore } from './store.svelte.ts';
	import type { NoteLabel } from './types';

	/*
	 * Rename and delete notebooks and tags. Deleting a notebook keeps its
	 * notes (without notebook); deleting a tag takes it off its notes. Both
	 * apply at once: they are organisation, not rights or settings.
	 */
	let { open = $bindable(false), store }: { open?: boolean; store: NotesStore } = $props();

	type Kind = 'notebook' | 'tag';

	async function rename(kind: Kind, label: NoteLabel, name: string) {
		name = name.trim();
		if (name === '' || name === label.name) return;
		try {
			if (kind === 'notebook') await store.api.renameNotebook(label.id, name);
			else await store.api.renameTag(label.id, name);
			await store.refreshLabels();
		} catch (error) {
			toast.error(
				error instanceof ApiError && error.code === 'notes_name_taken'
					? m.notes_label_taken({ name })
					: m.notes_label_failed({ name })
			);
			await store.refreshLabels().catch(() => {});
		}
	}

	async function remove(kind: Kind, label: NoteLabel) {
		try {
			if (kind === 'notebook') await store.api.deleteNotebook(label.id);
			else await store.api.deleteTag(label.id);
			const f = store.filter;
			if (
				(f.kind === 'notebook' && kind === 'notebook' && f.id === label.id) ||
				(f.kind === 'tag' && kind === 'tag' && f.id === label.id)
			) {
				store.setFilter({ kind: 'all' });
			} else {
				await store.load();
			}
		} catch {
			toast.error(m.notes_label_delete_failed({ name: label.name }));
		}
	}
</script>

{#snippet section(kind: Kind, title: string, labels: NoteLabel[])}
	<section aria-label={title} data-labels={kind}>
		<h3 class="mb-2 text-sm font-bold">{title}</h3>
		{#if labels.length === 0}
			<p class="text-sm text-muted-foreground">{m.notes_manage_none()}</p>
		{:else}
			<ul class="space-y-2">
				{#each labels as label (label.id)}
					<li class="flex items-center gap-2">
						<Input
							class="h-9 flex-1"
							maxlength={kind === 'notebook' ? 100 : 50}
							aria-label={m.notes_manage_rename({ name: label.name })}
							value={label.name}
							onchange={(event) => rename(kind, label, event.currentTarget.value)}
						/>
						<span class="w-8 text-end text-sm text-muted-foreground" aria-hidden="true">
							{label.notes}
						</span>
						<Button
							variant="ghost"
							size="icon"
							aria-label={m.notes_manage_delete({ name: label.name })}
							onclick={() => remove(kind, label)}
						>
							<Trash2Icon aria-hidden="true" />
						</Button>
					</li>
				{/each}
			</ul>
		{/if}
	</section>
{/snippet}

<Dialog.Root bind:open>
	<Dialog.Content>
		<Dialog.Header>
			<Dialog.Title>{m.notes_manage()}</Dialog.Title>
			<Dialog.Description>{m.notes_manage_text()}</Dialog.Description>
		</Dialog.Header>
		<div class="max-h-[60dvh] space-y-5 overflow-y-auto">
			{@render section('notebook', m.notes_filter_notebooks(), store.notebooks)}
			{@render section('tag', m.notes_filter_tags(), store.tags)}
		</div>
		<Dialog.Footer>
			<Dialog.Close type="button" class={buttonVariants({ variant: 'secondary' })}>
				{m.action_close()}
			</Dialog.Close>
		</Dialog.Footer>
	</Dialog.Content>
</Dialog.Root>
