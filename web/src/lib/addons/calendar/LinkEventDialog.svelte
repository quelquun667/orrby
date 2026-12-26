<script lang="ts">
	import PlusIcon from '@lucide/svelte/icons/plus';
	import RepeatIcon from '@lucide/svelte/icons/repeat';
	import { onDestroy, onMount } from 'svelte';
	import { toast } from 'svelte-sonner';
	import { Button, buttonVariants } from '#lib/components/ui/button/index.ts';
	import * as Dialog from '#lib/components/ui/dialog/index.ts';
	import { focusFirstControl } from '#lib/components/ui/dialog/focus.ts';
	import { Input } from '#lib/components/ui/input/index.ts';
	import { getLocale } from '#lib/i18n/locale.ts';
	import * as m from '#lib/paraglide/messages.js';
	import EventDialog from './EventDialog.svelte';
	import { errorMessage } from './errors.ts';
	import type { CalendarFiles } from './files-port.ts';
	import type { CalendarApi, CalendarEvent } from './types';
	import { localDate } from './view.ts';

	/*
	 * "+ Link" > "Link an event", from the details panel of a file or folder:
	 * the caller's events of the coming four months (each series once, at its
	 * next occurrence), or what a search finds, to link one of them; or the
	 * box of a new event titled after the item, linked to it once made. One
	 * already linked to the item cannot be picked again.
	 */
	let {
		nodeId,
		name,
		api,
		files,
		now = () => new Date(),
		onclosed
	}: {
		nodeId: string;
		name: string;
		api: CalendarApi;
		files: CalendarFiles;
		now?: () => Date;
		/** Both boxes are closed: the caller may unmount this. */
		onclosed: () => void;
	} = $props();

	/** How far ahead the list looks: within the longest window the server answers (120 days). */
	const AHEAD_DAYS = 119;

	let picking = $state(true);
	let creating = $state(false);
	let query = $state('');
	let rows = $state.raw<CalendarEvent[]>([]);
	let linked = $state.raw<ReadonlySet<string>>(new Set());
	let phase = $state<'loading' | 'ready' | 'failed'>('loading');
	let busy = $state(false);
	let timer: ReturnType<typeof setTimeout> | null = null;
	let turn = 0;

	$effect(() => {
		if (!picking && !creating) onclosed();
	});

	/** Each event once, at its first occurrence in the list. */
	function once(list: CalendarEvent[]): CalendarEvent[] {
		return list.filter((e, i) => list.findIndex((x) => x.id === e.id) === i);
	}

	async function show(q: string) {
		const mine = ++turn;
		try {
			let list: CalendarEvent[];
			if (q.trim() === '') {
				const from = now();
				const to = new Date(from.getTime() + AHEAD_DAYS * 86_400_000);
				list = (await api.occurrences(from.toISOString(), to.toISOString())).occurrences;
			} else {
				list = (await api.searchEvents(q.trim().slice(0, 200), 30)).events;
			}
			if (mine !== turn) return;
			rows = once(list).slice(0, 50);
			phase = 'ready';
		} catch {
			if (mine === turn) phase = 'failed';
		}
	}

	onMount(() => {
		void show('');
		api.linkedEvents(nodeId).then(
			({ events }) => (linked = new Set(events.map((e) => e.id))),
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
			await api.linkEvent(id, nodeId);
			toast.success(m.calendar_linkdialog_linked({ name }));
			picking = false;
		} catch (error) {
			toast.error(errorMessage(error) ?? m.calendar_link_failed());
		} finally {
			busy = false;
		}
	}

	function when(e: CalendarEvent): string {
		// A day over whole days is a date, not a moment: it is written in UTC, whatever
		// the zone of the browser (Auckland would show the next day).
		const options: Intl.DateTimeFormatOptions = e.allDay
			? { dateStyle: 'full', timeZone: 'UTC' }
			: { dateStyle: 'full', timeStyle: 'short' };
		return new Intl.DateTimeFormat(getLocale(), options).format(
			e.allDay ? new Date(`${e.start.date}T12:00:00Z`) : new Date(e.startAt)
		);
	}

	// The box of a new event opens on today.
	const today = $derived(localDate(now()));
</script>

<Dialog.Root bind:open={picking}>
	<Dialog.Content onOpenAutoFocus={focusFirstControl}>
		<div class="grid gap-4" data-slot="link-event-dialog">
			<Dialog.Header>
				<Dialog.Title>{m.calendar_linkdialog_title({ name })}</Dialog.Title>
				<Dialog.Description>{m.calendar_linkdialog_text()}</Dialog.Description>
			</Dialog.Header>

			<Button
				type="button"
				variant="secondary"
				disabled={busy}
				onclick={() => {
					picking = false;
					creating = true;
				}}
			>
				<PlusIcon aria-hidden="true" />
				{m.calendar_linkdialog_new()}
			</Button>

			<Input
				type="search"
				maxlength={200}
				aria-label={m.calendar_linkdialog_search_label()}
				placeholder={m.calendar_linkdialog_search_placeholder()}
				value={query}
				oninput={(event) => search(event.currentTarget.value)}
			/>

			<div
				class="h-56 overflow-y-auto rounded-lg border p-1"
				role="group"
				aria-label={m.calendar_linkdialog_list()}
			>
				{#if phase === 'loading'}
					<p role="status" class="p-4 text-sm text-muted-foreground">
						{m.calendar_loading()}
					</p>
				{:else if phase === 'failed'}
					<div class="grid place-items-center gap-2 p-4 text-center">
						<p role="alert" class="text-sm text-destructive">
							{m.calendar_load_failed()}
						</p>
						<Button type="button" variant="secondary" onclick={() => show(query)}>
							{m.action_retry()}
						</Button>
					</div>
				{:else if rows.length === 0}
					<p class="p-4 text-sm text-muted-foreground">
						{query.trim() === ''
							? m.calendar_linkdialog_empty()
							: m.calendar_linkdialog_search_none({ query: query.trim() })}
					</p>
				{:else}
					<ul class="grid gap-0.5">
						{#each rows as row (row.id)}
							{const already = $derived(linked.has(row.id))}
							<li>
								<button
									type="button"
									data-event={row.id}
									disabled={busy || already}
									class="block w-full cursor-pointer rounded-md px-2.5 py-2 text-start hover:bg-accent disabled:cursor-default disabled:opacity-60 disabled:hover:bg-transparent"
									onclick={() => link(row.id)}
								>
									<span class="flex items-baseline gap-2">
										<span class="min-w-0 flex-1 truncate font-semibold">
											{row.title}
										</span>
										{#if row.repeat !== 'none'}
											<RepeatIcon
												class="size-3.5 shrink-0 text-muted-foreground"
												aria-label={m.calendar_repeating()}
											/>
										{/if}
										{#if already}
											<span class="shrink-0 text-xs text-muted-foreground">
												{m.calendar_linkdialog_already()}
											</span>
										{/if}
									</span>
									<span class="text-sm text-muted-foreground">{when(row)}</span>
								</button>
							</li>
						{/each}
					</ul>
				{/if}
			</div>

			<Dialog.Footer>
				<Dialog.Close type="button" class={buttonVariants({ variant: 'ghost' })}>
					{m.action_cancel()}
				</Dialog.Close>
			</Dialog.Footer>
		</div>
	</Dialog.Content>
</Dialog.Root>

<EventDialog
	bind:open={creating}
	target={{ kind: 'new', day: today }}
	{api}
	{files}
	{now}
	linkTo={{ nodeId, name }}
	onchanged={() => {}}
/>
