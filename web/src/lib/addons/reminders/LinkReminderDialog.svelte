<script lang="ts">
	import PlusIcon from '@lucide/svelte/icons/plus';
	import { onDestroy, onMount } from 'svelte';
	import { toast } from 'svelte-sonner';
	import { Button, buttonVariants } from '#lib/components/ui/button/index.ts';
	import * as Dialog from '#lib/components/ui/dialog/index.ts';
	import { focusFirstControl } from '#lib/components/ui/dialog/focus.ts';
	import { Input } from '#lib/components/ui/input/index.ts';
	import { getLocale } from '#lib/i18n/locale.ts';
	import * as m from '#lib/paraglide/messages.js';
	import { errorMessage } from './errors.ts';
	import type { Reminder, RemindersApi } from './types';
	import { browserZone, formatWhen } from './view.ts';

	/*
	 * "+ Link" > "Link a reminder", from the details panel of a file or folder:
	 * the caller's reminders to do (by date, or what a search finds), to link
	 * one of them; or a new reminder titled after the item, without a date,
	 * linked at once. One already linked to the item cannot be picked again.
	 */
	let {
		nodeId,
		name,
		api,
		onclosed
	}: {
		nodeId: string;
		name: string;
		api: RemindersApi;
		/** The dialog is closed: the caller may unmount it. */
		onclosed: () => void;
	} = $props();

	let open = $state(true);
	let query = $state('');
	let rows = $state.raw<Reminder[]>([]);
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
			const answer =
				q.trim() === ''
					? await api.listReminders({ list: 'todo', sort: 'due', limit: 50 })
					: await api.searchReminders(q.trim().slice(0, 200), 30);
			if (mine !== turn) return;
			// Only the owner's reminders can be linked (1.9.0): one of a shared list is refused.
			rows = answer.reminders.filter((r) => r.level === 'owner');
			phase = 'ready';
		} catch {
			if (mine === turn) phase = 'failed';
		}
	}

	onMount(() => {
		void show('');
		api.listReminders({ node: nodeId, list: 'todo', limit: 500 }).then(
			({ reminders }) => (linked = new Set(reminders.map((r) => r.id))),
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

	async function link(id: string) {
		busy = true;
		try {
			await api.linkReminder(id, nodeId);
			toast.success(m.reminders_linkdialog_linked({ name }));
			open = false;
		} catch (error) {
			toast.error(errorMessage(error) ?? m.reminders_link_failed());
		} finally {
			busy = false;
		}
	}

	async function createAndLink() {
		busy = true;
		try {
			const r = await api.createReminder({
				title: name.slice(0, 300) || '…',
				homeTz: browserZone()
			});
			await api.linkReminder(r.id, nodeId);
			toast.success(m.reminders_linkdialog_created({ name }));
			open = false;
		} catch (error) {
			toast.error(errorMessage(error) ?? m.reminders_link_failed());
		} finally {
			busy = false;
		}
	}
</script>

<Dialog.Root bind:open>
	<Dialog.Content onOpenAutoFocus={focusFirstControl}>
		<div class="grid gap-4" data-slot="link-reminder-dialog">
			<Dialog.Header>
				<Dialog.Title>{m.reminders_linkdialog_title({ name })}</Dialog.Title>
				<Dialog.Description>{m.reminders_linkdialog_text()}</Dialog.Description>
			</Dialog.Header>

			<Button variant="secondary" disabled={busy} onclick={createAndLink}>
				<PlusIcon aria-hidden="true" />
				{m.reminders_linkdialog_new()}
			</Button>

			<Input
				type="search"
				maxlength={200}
				aria-label={m.reminders_search_label()}
				placeholder={m.reminders_search_placeholder()}
				value={query}
				oninput={(event) => search(event.currentTarget.value)}
			/>

			<div
				class="h-56 overflow-y-auto rounded-lg border p-1"
				role="group"
				aria-label={m.reminders_list_label()}
			>
				{#if phase === 'loading'}
					<p role="status" class="p-4 text-sm text-muted-foreground">
						{m.reminders_loading()}
					</p>
				{:else if phase === 'failed'}
					<div class="grid place-items-center gap-2 p-4 text-center">
						<p role="alert" class="text-sm text-destructive">
							{m.reminders_load_failed()}
						</p>
						<Button variant="secondary" onclick={() => show(query)}>
							{m.action_retry()}
						</Button>
					</div>
				{:else if rows.length === 0}
					<p class="p-4 text-sm text-muted-foreground">
						{query.trim() === ''
							? m.reminders_empty()
							: m.reminders_search_none({ query: query.trim() })}
					</p>
				{:else}
					<ul class="grid gap-0.5">
						{#each rows as row (row.id)}
							{const already = $derived(linked.has(row.id))}
							<li>
								<button
									type="button"
									data-reminder={row.id}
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
												{m.reminders_linkdialog_already()}
											</span>
										{/if}
									</span>
									{#if row.dueAt}
										<span class="text-sm text-muted-foreground">
											{formatWhen(row, getLocale())}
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
