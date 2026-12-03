<script lang="ts">
	import { onDestroy, onMount, untrack } from 'svelte';
	import { toast } from 'svelte-sonner';
	import { goto } from '$app/navigation';
	import { resolve } from '$app/paths';
	import * as m from '#lib/paraglide/messages.js';
	import { notesApi } from './index.ts';
	import { realFiles, type NotesFiles } from './files-port.ts';
	import { limitMessage } from './limits.ts';
	import LabelsDialog from './LabelsDialog.svelte';
	import NoteEditor from './NoteEditor.svelte';
	import NoteList from './NoteList.svelte';
	import type { Render } from './NoteRender.svelte';
	import { NotesStore } from './store.svelte.ts';
	import type { NotesApi } from './types';

	/*
	 * The screens of the Notes component, at `/a/notes` and `/a/notes/<id>`:
	 * the list on the left and the open note on the right; on a phone one
	 * of the two fills the screen, the list until a note is opened, then the
	 * editor with a way back. The open note is the address, so the back
	 * button, a reload and a link all land on the same note.
	 */
	let {
		rest,
		api = notesApi,
		render,
		files = realFiles,
		navigate = (to: string) => {
			void goto(resolve('/(app)/a/[id]/[...rest]', { id: 'notes', rest: to }));
		}
	}: {
		/** What follows `/a/notes/`: a note id, or nothing. */
		rest: string;
		/** The API; tests give the in-memory one. */
		api?: NotesApi;
		render?: Render;
		/** The files side of the app; tests give their own. */
		files?: NotesFiles;
		/** Opens the note `to`, or the list when empty. */
		navigate?: (to: string) => void;
	} = $props();

	const store = new NotesStore(untrack(() => api));
	const selectedId = $derived(rest.split('/')[0] || null);
	let creating = $state(false);
	let managing = $state(false);

	onMount(() => void store.load());
	// Coming back to the tab: a linked folder trashed or restored elsewhere meanwhile
	// shows in the folder groups (the list carries each note's linked folders).
	onMount(() => {
		const onVisible = () => {
			if (!document.hidden && store.groupBy === 'folder') void store.refreshLinks();
		};
		document.addEventListener('visibilitychange', onVisible);
		return () => document.removeEventListener('visibilitychange', onVisible);
	});
	onDestroy(() => store.dispose());

	async function create() {
		creating = true;
		try {
			const f = store.filter;
			const note = await store.api.createNote({
				...(f.kind === 'notebook' ? { notebookId: f.id } : {}),
				...(f.kind === 'tag' ? { tagIds: [f.id] } : {})
			});
			store.applyNote(note);
			navigate(note.id);
		} catch (error) {
			toast.error(limitMessage(error) ?? m.notes_create_failed());
		} finally {
			creating = false;
		}
	}
</script>

<svelte:head>
	<title>{m.notes_title()} · Orrby</title>
</svelte:head>

<div class="flex min-h-0 min-w-0 flex-1" data-slot="notes">
	<aside
		class="min-h-0 w-full md:w-88 md:shrink-0 md:border-e {selectedId ? 'max-md:hidden' : ''}"
		aria-label={m.notes_title()}
	>
		<NoteList
			{store}
			{selectedId}
			{creating}
			onopen={navigate}
			oncreate={create}
			onmanage={() => (managing = true)}
		/>
	</aside>
	<section class="min-h-0 min-w-0 flex-1 {selectedId ? '' : 'max-md:hidden'}">
		{#if selectedId}
			{#key selectedId}
				<NoteEditor
					id={selectedId}
					{store}
					{render}
					{files}
					onclose={() => navigate('')}
					ondeleted={() => navigate('')}
				/>
			{/key}
		{:else}
			<p class="grid size-full place-items-center p-6 text-center text-muted-foreground">
				{m.notes_choose()}
			</p>
		{/if}
	</section>
</div>

<LabelsDialog bind:open={managing} {store} />
