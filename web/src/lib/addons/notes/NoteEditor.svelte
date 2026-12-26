<script lang="ts">
	import ArrowLeftIcon from '@lucide/svelte/icons/arrow-left';
	import PinIcon from '@lucide/svelte/icons/pin';
	import PinOffIcon from '@lucide/svelte/icons/pin-off';
	import Trash2Icon from '@lucide/svelte/icons/trash-2';
	import XIcon from '@lucide/svelte/icons/x';
	import { onDestroy, onMount } from 'svelte';
	import { toast } from 'svelte-sonner';
	import { ApiError } from '#lib/api/client.ts';
	import { Button, buttonVariants } from '#lib/components/ui/button/index.ts';
	import * as Dialog from '#lib/components/ui/dialog/index.ts';
	import { Input } from '#lib/components/ui/input/index.ts';
	import * as m from '#lib/paraglide/messages.js';
	import { NoteSaver, type SaveState } from './autosave.ts';
	import { limitMessage } from './limits.ts';
	import type { NotesFiles } from './files-port.ts';
	import NoteLinks from './NoteLinks.svelte';
	import NoteRender, { type Render } from './NoteRender.svelte';
	import type { NotesStore } from './store.svelte.ts';
	import type { NoteInput } from './types';
	import { noteTitle } from './view.ts';

	/*
	 * One note open for writing: its title, its notebook and tags, and its
	 * text in Markdown, written or rendered. Everything typed is saved by
	 * itself (autosave.ts) and the indicator says where it stands; there is
	 * no "Save" button, which is for rights and settings, not for content.
	 * The parent keys this component by note, so each note has its own
	 * saver and its own state.
	 */
	let {
		id,
		store,
		render,
		files,
		onclose,
		ondeleted
	}: {
		id: string;
		store: NotesStore;
		render?: Render;
		/** The files side of the app: the picker, the trash and the explorer. */
		files: NotesFiles;
		/** The back arrow (phones): to the list. */
		onclose: () => void;
		ondeleted: () => void;
	} = $props();

	let phase = $state<'loading' | 'ready' | 'missing' | 'failed'>('loading');
	let title = $state('');
	let body = $state('');
	let notebookId = $state<number | null>(null);
	let tagIds = $state<number[]>([]);
	let pinned = $state(false);
	let mode = $state<'write' | 'preview'>('write');

	let saveState = $state<SaveState>('idle');
	let retrying = $state(false);
	let saveError = $state<unknown>(null);
	let titleField = $state<HTMLInputElement | null>(null);
	let bodyField = $state<HTMLTextAreaElement | null>(null);

	const saver = new NoteSaver({
		save: (patch) => store.api.updateNote(id, patch),
		onState: (state, again, error) => {
			saveState = state;
			retrying = again;
			saveError = state === 'failed' ? error : null;
		},
		onSaved: (note) => store.applyNote(note)
	});

	async function load() {
		phase = 'loading';
		try {
			const note = await store.api.getNote(id);
			title = note.title;
			body = note.body;
			notebookId = note.notebookId;
			tagIds = note.tagIds;
			pinned = note.pinned;
			phase = 'ready';
			if (note.title === '' && note.body === '') {
				queueMicrotask(() => titleField?.focus());
			}
		} catch (error) {
			phase = error instanceof ApiError && error.status === 404 ? 'missing' : 'failed';
		}
	}
	onMount(() => void load());

	// Leaving with something unsaved: one last send, and a warning on closing the tab.
	onDestroy(() => saver.dispose());
	$effect(() => {
		const warn = (event: BeforeUnloadEvent) => {
			if (saver.pending) event.preventDefault();
		};
		const hidden = () => {
			if (document.visibilityState === 'hidden') void saver.flush();
		};
		window.addEventListener('beforeunload', warn);
		document.addEventListener('visibilitychange', hidden);
		return () => {
			window.removeEventListener('beforeunload', warn);
			document.removeEventListener('visibilitychange', hidden);
		};
	});

	function change(patch: NoteInput, immediate = false) {
		saver.push(patch, immediate);
	}

	// A notebook or a tag made here, in a field, with its error as a message.
	function labelError(error: unknown, name: string) {
		toast.error(
			error instanceof ApiError && error.code === 'notes_name_taken'
				? m.notes_label_taken({ name })
				: m.notes_label_failed({ name })
		);
	}

	let newNotebook = $state<string | null>(null);
	const NEW = '__new__';

	function pickNotebook(value: string) {
		if (value === NEW) {
			newNotebook = '';
			return;
		}
		notebookId = value === '' ? null : Number(value);
		change({ notebookId }, true);
	}

	async function createNotebook() {
		const name = (newNotebook ?? '').trim();
		if (name === '') {
			newNotebook = null;
			return;
		}
		try {
			const made = await store.api.createNotebook(name);
			await store.refreshLabels();
			notebookId = made.id;
			change({ notebookId }, true);
			newNotebook = null;
		} catch (error) {
			labelError(error, name);
		}
	}

	let tagText = $state('');

	async function addTag() {
		const name = tagText.trim();
		if (name === '') return;
		try {
			let tag = store.tags.find((t) => t.name.toLowerCase() === name.toLowerCase());
			if (!tag) {
				tag = await store.api.createTag(name);
				await store.refreshLabels();
			}
			tagText = '';
			if (!tagIds.includes(tag.id)) {
				tagIds = [...tagIds, tag.id].sort((a, b) => a - b);
				change({ tagIds }, true);
			}
		} catch (error) {
			labelError(error, name);
		}
	}

	function removeTag(tagId: number) {
		tagIds = tagIds.filter((t) => t !== tagId);
		change({ tagIds }, true);
	}

	function togglePin() {
		pinned = !pinned;
		change({ pinned }, true);
	}

	let deleting = $state(false);
	let deleteBusy = $state(false);
	const shownTitle = $derived(
		noteTitle({ title, excerpt: body.replace(/\s+/g, ' ').trim() }, m.notes_untitled())
	);

	async function remove() {
		deleteBusy = true;
		try {
			await store.api.deleteNote(id);
			saver.discard();
			store.removeNote(id);
			deleting = false;
			ondeleted();
		} catch {
			toast.error(m.notes_delete_failed());
		} finally {
			deleteBusy = false;
		}
	}

	const selectClass =
		'h-9 min-w-0 rounded-md border border-input bg-secondary px-2 text-sm text-foreground outline-none focus-visible:border-ring focus-visible:ring-[3px] focus-visible:ring-ring/40 pointer-coarse:h-11 pointer-coarse:text-base';
	const modes = [
		{ value: 'write', label: m.notes_mode_write },
		{ value: 'preview', label: m.notes_mode_preview }
	] as const;
</script>

<div class="flex size-full min-h-0 flex-col" data-slot="note-editor">
	{#if phase === 'loading'}
		<p role="status" class="grid size-full place-items-center text-sm text-muted-foreground">
			{m.notes_loading()}
		</p>
	{:else if phase === 'missing' || phase === 'failed'}
		<div class="grid size-full place-items-center p-6 text-center">
			<div class="space-y-3">
				<p role="alert" class="text-muted-foreground">
					{phase === 'missing' ? m.notes_not_found() : m.notes_open_failed()}
				</p>
				{#if phase === 'failed'}
					<Button variant="secondary" onclick={load}>{m.action_retry()}</Button>
				{/if}
				<Button variant="ghost" class="md:hidden" onclick={onclose}>
					{m.notes_back()}
				</Button>
			</div>
		</div>
	{:else}
		<div class="flex shrink-0 items-center gap-1 border-b px-2 py-2 md:px-4">
			<Button
				variant="ghost"
				size="icon"
				class="md:hidden"
				aria-label={m.notes_back()}
				onclick={onclose}
			>
				<ArrowLeftIcon aria-hidden="true" />
			</Button>
			<div
				role="group"
				aria-label={m.notes_mode_label()}
				class="flex gap-1 rounded-lg bg-muted p-1"
			>
				{#each modes as option (option.value)}
					<button
						type="button"
						class="cursor-pointer rounded-md px-3 py-1 text-sm font-semibold text-muted-foreground outline-none hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring aria-pressed:bg-card aria-pressed:text-foreground aria-pressed:shadow-sm pointer-coarse:min-h-9"
						aria-pressed={mode === option.value}
						onclick={() => (mode = option.value)}
					>
						{option.label()}
					</button>
				{/each}
			</div>
			<span class="flex-1"></span>
			<span
				role="status"
				aria-live="polite"
				data-slot="save-state"
				data-state={saveState}
				class="px-2 text-sm {saveState === 'failed'
					? 'font-medium text-destructive'
					: 'text-muted-foreground'}"
			>
				{#if saveState === 'saving'}
					{m.notes_save_saving()}
				{:else if saveState === 'saved'}
					{m.notes_save_saved()}
				{:else if saveState === 'failed'}
					{limitMessage(saveError) ??
						(retrying ? m.notes_save_failed_retry() : m.notes_save_failed())}
				{/if}
			</span>
			{#if saveState === 'failed'}
				<Button variant="secondary" size="sm" onclick={() => saver.flush()}>
					{m.notes_save_retry_now()}
				</Button>
			{/if}
			<Button
				variant="ghost"
				size="icon"
				aria-label={pinned ? m.notes_unpin() : m.notes_pin()}
				aria-pressed={pinned}
				onclick={togglePin}
			>
				{#if pinned}
					<PinOffIcon aria-hidden="true" />
				{:else}
					<PinIcon aria-hidden="true" />
				{/if}
			</Button>
			<Button
				variant="ghost"
				size="icon"
				aria-label={m.notes_delete()}
				onclick={() => (deleting = true)}
			>
				<Trash2Icon aria-hidden="true" />
			</Button>
		</div>

		<div class="flex shrink-0 flex-col gap-2 px-4 pt-3 md:px-6">
			<input
				bind:this={titleField}
				bind:value={title}
				type="text"
				maxlength="300"
				aria-label={m.notes_title_label()}
				placeholder={m.notes_title_placeholder()}
				class="w-full min-w-0 bg-transparent text-2xl font-bold tracking-tight outline-none placeholder:text-muted-foreground/70"
				oninput={() => change({ title })}
			/>
			<div class="flex flex-wrap items-center gap-2">
				{#if newNotebook === null}
					<select
						class={selectClass}
						aria-label={m.notes_notebook_label()}
						value={notebookId === null ? '' : String(notebookId)}
						onchange={(event) => pickNotebook(event.currentTarget.value)}
					>
						<option value="">{m.notes_no_notebook()}</option>
						{#each store.notebooks as notebook (notebook.id)}
							<option value={String(notebook.id)}>{notebook.name}</option>
						{/each}
						<option value={NEW}>{m.notes_notebook_new()}</option>
					</select>
				{:else}
					<form
						class="flex items-center gap-1"
						onsubmit={(event) => {
							event.preventDefault();
							void createNotebook();
						}}
					>
						<Input
							autofocus
							class="h-9 w-44"
							maxlength={100}
							aria-label={m.notes_notebook_name()}
							placeholder={m.notes_notebook_name()}
							bind:value={newNotebook}
							onkeydown={(event) => {
								if (event.key === 'Escape') newNotebook = null;
							}}
						/>
						<Button type="submit" size="sm">{m.notes_label_add()}</Button>
					</form>
				{/if}
				<ul class="contents" aria-label={m.notes_tags_label()}>
					{#each tagIds as tagId (tagId)}
						{const tag = $derived(store.tags.find((t) => t.id === tagId))}
						{#if tag}
							<li
								class="inline-flex h-7 items-center gap-1 rounded-full bg-accent ps-3 pe-1 text-sm font-medium text-accent-foreground"
							>
								{tag.name}
								<button
									type="button"
									class="grid size-6 cursor-pointer place-items-center rounded-full outline-none hover:bg-background/60 focus-visible:ring-2 focus-visible:ring-ring pointer-coarse:size-8"
									aria-label={m.notes_tag_remove({ name: tag.name })}
									onclick={() => removeTag(tagId)}
								>
									<XIcon class="size-3.5" aria-hidden="true" />
								</button>
							</li>
						{/if}
					{/each}
				</ul>
				<form
					class="contents"
					onsubmit={(event) => {
						event.preventDefault();
						void addTag();
					}}
				>
					<Input
						class="h-9 w-52 max-w-full"
						maxlength={50}
						list="notes-tag-names"
						aria-label={m.notes_tag_add_label()}
						placeholder={m.notes_tag_add_placeholder()}
						bind:value={tagText}
					/>
					<datalist id="notes-tag-names">
						{#each store.tags.filter((t) => !tagIds.includes(t.id)) as tag (tag.id)}
							<option value={tag.name}></option>
						{/each}
					</datalist>
				</form>
			</div>
			<NoteLinks {id} {store} {files} />
		</div>

		<div class="min-h-0 flex-1 px-4 pt-3 pb-4 md:px-6">
			{#if mode === 'write'}
				<textarea
					bind:this={bodyField}
					bind:value={body}
					aria-label={m.notes_body_label()}
					placeholder={m.notes_body_placeholder()}
					spellcheck="true"
					class="size-full resize-none rounded-md border border-input bg-secondary p-3 font-mono text-[0.9375rem] leading-relaxed outline-none placeholder:text-muted-foreground focus-visible:border-ring focus-visible:ring-[3px] focus-visible:ring-ring/40"
					oninput={() => change({ body })}></textarea>
			{:else}
				<!-- svelte-ignore a11y_no_noninteractive_tabindex -->
				<div
					class="size-full overflow-auto rounded-md border bg-card p-4"
					role="region"
					aria-label={m.notes_rendered_label({ title: shownTitle })}
					tabindex="0"
				>
					<NoteRender source={body} {render} />
				</div>
			{/if}
		</div>
	{/if}
</div>

<Dialog.Root bind:open={deleting}>
	<Dialog.Content>
		<Dialog.Header>
			<Dialog.Title>{m.notes_delete_title()}</Dialog.Title>
			<Dialog.Description>{m.notes_delete_text({ title: shownTitle })}</Dialog.Description>
		</Dialog.Header>
		<Dialog.Footer>
			<Dialog.Close type="button" class={buttonVariants({ variant: 'ghost' })}>
				{m.action_cancel()}
			</Dialog.Close>
			<Button variant="destructive" disabled={deleteBusy} onclick={remove}>
				{m.notes_delete_confirm()}
			</Button>
		</Dialog.Footer>
	</Dialog.Content>
</Dialog.Root>
