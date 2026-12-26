<script lang="ts">
	import PlusIcon from '@lucide/svelte/icons/plus';
	import { onDestroy, onMount } from 'svelte';
	import { toast } from 'svelte-sonner';
	import { ApiError } from '#lib/api/client.ts';
	import { Button, buttonVariants } from '#lib/components/ui/button/index.ts';
	import * as Dialog from '#lib/components/ui/dialog/index.ts';
	import { Input } from '#lib/components/ui/input/index.ts';
	import * as m from '#lib/paraglide/messages.js';
	import { limitMessage } from './limits.ts';
	import type { NotesApi } from './types';
	import { noteTitle } from './view.ts';

	/*
	 * "+ Link" > "Link a note", from the details panel of a file or folder:
	 * the notes of the caller, the latest first or those a search finds, to
	 * link one of them; or a new note, titled after the item, linked at once.
	 * A note already linked to the item is shown as such and cannot be picked
	 * again.
	 */
	let {
		nodeId,
		name,
		api,
		onclosed
	}: {
		nodeId: string;
		name: string;
		api: NotesApi;
		/** The dialog is closed: the caller may unmount it. */
		onclosed: () => void;
	} = $props();

	interface Row {
		id: string;
		title: string;
		text: string;
	}

	let open = $state(true);
	let query = $state('');
	let rows = $state.raw<Row[]>([]);
	let linked = $state.raw<ReadonlySet<string>>(new Set());
	let phase = $state<'loading' | 'ready' | 'failed'>('loading');
	let busy = $state(false);
	let timer: ReturnType<typeof setTimeout> | null = null;
	let turn = 0;

	$effect(() => {
		if (!open) onclosed();
	});

	async function show(q: string) {
		const mine = ++turn;
		try {
			if (q.trim() === '') {
				const { notes } = await api.listNotes({ sort: 'updated', limit: 50 });
				if (mine !== turn) return;
				rows = notes.map((n) => ({
					id: n.id,
					title: noteTitle(n, m.notes_untitled()),
					text: n.title.trim() === '' ? '' : n.excerpt
				}));
			} else {
				const { notes } = await api.searchNotes(q.trim().slice(0, 200), 30);
				if (mine !== turn) return;
				rows = notes.map((n) => ({
					id: n.id,
					title: n.title || m.notes_untitled(),
					text: n.snippet
				}));
			}
			phase = 'ready';
		} catch {
			if (mine === turn) phase = 'failed';
		}
	}

	onMount(() => {
		void show('');
		// The notes already linked here: not an error when they cannot be read.
		api.listNotes({ node: nodeId, limit: 100 }).then(
			({ notes }) => (linked = new Set(notes.map((n) => n.id))),
			() => {}
		);
	});
	onDestroy(() => {
		turn++;
		if (timer !== null) clearTimeout(timer);
	});

	function search(value: string) {
		query = value;
		if (timer !== null) clearTimeout(timer);
		timer = setTimeout(() => {
			timer = null;
			void show(value);
		}, 250);
	}

	function failure(error: unknown) {
		toast.error(
			limitMessage(error) ??
				(error instanceof ApiError && error.code === 'notes_too_many_links'
					? m.notes_link_too_many()
					: m.notes_link_failed())
		);
	}

	async function link(id: string) {
		busy = true;
		try {
			await api.linkNote(id, nodeId);
			toast.success(m.notes_linkdialog_linked({ name }));
			open = false;
		} catch (error) {
			failure(error);
		} finally {
			busy = false;
		}
	}

	async function createAndLink() {
		busy = true;
		try {
			const note = await api.createNote({ title: name.slice(0, 300) });
			await api.linkNote(note.id, nodeId);
			toast.success(m.notes_linkdialog_created({ name }));
			open = false;
		} catch (error) {
			failure(error);
		} finally {
			busy = false;
		}
	}
</script>

<Dialog.Root bind:open>
	<Dialog.Content>
		<div class="grid gap-4" data-slot="link-note-dialog">
			<Dialog.Header>
				<Dialog.Title>{m.notes_linkdialog_title({ name })}</Dialog.Title>
				<Dialog.Description>{m.notes_linkdialog_text()}</Dialog.Description>
			</Dialog.Header>

			<Button variant="secondary" disabled={busy} onclick={createAndLink}>
				<PlusIcon aria-hidden="true" />
				{m.notes_linkdialog_new()}
			</Button>

			<Input
				type="search"
				maxlength={200}
				aria-label={m.notes_search_label()}
				placeholder={m.notes_search_placeholder()}
				value={query}
				oninput={(event) => search(event.currentTarget.value)}
			/>

			<div
				class="h-56 overflow-y-auto rounded-lg border p-1"
				role="group"
				aria-label={m.notes_list_label()}
			>
				{#if phase === 'loading'}
					<p role="status" class="p-4 text-sm text-muted-foreground">
						{m.notes_loading()}
					</p>
				{:else if phase === 'failed'}
					<div class="grid place-items-center gap-2 p-4 text-center">
						<p role="alert" class="text-sm text-destructive">{m.notes_load_failed()}</p>
						<Button variant="secondary" onclick={() => show(query)}>
							{m.action_retry()}
						</Button>
					</div>
				{:else if rows.length === 0}
					<p class="p-4 text-sm text-muted-foreground">
						{query.trim() === ''
							? m.notes_empty()
							: m.notes_search_none({ query: query.trim() })}
					</p>
				{:else}
					<ul class="grid gap-0.5">
						{#each rows as row (row.id)}
							{const already = $derived(linked.has(row.id))}
							<li>
								<button
									type="button"
									data-note={row.id}
									disabled={busy || already}
									class="block w-full cursor-pointer rounded-md px-2.5 py-2 text-start hover:bg-accent disabled:cursor-default disabled:opacity-60 disabled:hover:bg-transparent"
									onclick={() => link(row.id)}
								>
									<span class="flex items-baseline gap-2">
										<span class="min-w-0 flex-1 truncate font-semibold">
											{row.title}
										</span>
										{#if already}
											<span class="shrink-0 text-xs text-muted-foreground">
												{m.notes_linkdialog_already()}
											</span>
										{/if}
									</span>
									{#if row.text}
										<span class="line-clamp-1 text-sm text-muted-foreground">
											{row.text}
										</span>
									{/if}
								</button>
							</li>
						{/each}
					</ul>
				{/if}
			</div>

			<Dialog.Footer>
				<Dialog.Close class={buttonVariants({ variant: 'ghost' })}>
					{m.action_cancel()}
				</Dialog.Close>
			</Dialog.Footer>
		</div>
	</Dialog.Content>
</Dialog.Root>
