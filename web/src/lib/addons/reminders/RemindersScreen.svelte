<script lang="ts">
	import { shownTitle } from '../shared/repeat';
	import CheckIcon from '@lucide/svelte/icons/check';
	import PlusIcon from '@lucide/svelte/icons/plus';
	import RepeatIcon from '@lucide/svelte/icons/repeat';
	import ListsIcon from '@lucide/svelte/icons/list';
	import { onDestroy, onMount } from 'svelte';
	import { MediaQuery } from 'svelte/reactivity';
	import { toast } from 'svelte-sonner';
	import { goto } from '$app/navigation';
	import { resolve } from '$app/paths';
	import { refreshBadges } from '#lib/addons/badges.svelte.ts';
	import { session } from '#lib/auth/session.svelte.ts';
	import { Button } from '#lib/components/ui/button/index.ts';
	import * as Sheet from '#lib/components/ui/sheet/index.ts';
	import ColumnDrawerHeader from '../shared/ColumnDrawerHeader.svelte';
	import { Input } from '#lib/components/ui/input/index.ts';
	import { getLocale } from '#lib/i18n/locale.ts';
	import * as m from '#lib/paraglide/messages.js';
	import { shownIds } from '../shared/collections.ts';
	import ExportButton from '../shared/ExportButton.svelte';
	import ExportHelp from '../shared/ExportHelp.svelte';
	import { errorMessage } from './errors.ts';
	import { realFiles, type RemindersFiles } from './files-port.ts';
	import { remindersApi } from './index.ts';
	import ListsColumn from './ListsColumn.svelte';
	import NewReminderDialog from './NewReminderDialog.svelte';
	import ReminderDetail from './ReminderDetail.svelte';
	import type {
		Reminder,
		ReminderListInfo,
		ReminderListName,
		RemindersApi,
		ReminderSummary
	} from './types';
	import {
		browserZone,
		endOfDay,
		formatDay,
		formatWhen,
		groupByDay,
		isOverdue,
		type Group
	} from './view.ts';

	/*
	 * The screens of the Reminders component, at `/a/reminders` and
	 * `/a/reminders/<id>`: the lists (To do, Today, Scheduled, Done) and the
	 * reminders on the left, the open reminder on the right; on a phone one of
	 * the two fills the screen. The open reminder is the address.
	 *
	 * Since 1.9.0 a column of lists (mine and shared with me, shown or hidden by
	 * a box) sits at the left of a wide window, or opens as a drawer; clicking a
	 * list shows only its reminders, and the four views above gather the lists shown.
	 *
	 * Keyboard: Tab reaches the lists, the search, the sort and the rows;
	 * in the rows ArrowUp and ArrowDown move between reminders, Home and End
	 * go to the first and the last; Enter opens one, the check button marks
	 * it done.
	 */
	let {
		rest,
		api = remindersApi,
		files = realFiles,
		now = () => new Date(),
		navigate = (to: string) => {
			void goto(resolve('/(app)/a/[id]/[...rest]', { id: 'reminders', rest: to }));
		}
	}: {
		rest: string;
		api?: RemindersApi;
		files?: RemindersFiles;
		now?: () => Date;
		navigate?: (to: string) => void;
	} = $props();

	const selectedId = $derived(rest.split('/')[0] || null);
	const LISTS: { id: ReminderListName; label: () => string }[] = [
		{ id: 'todo', label: m.reminders_list_todo },
		{ id: 'today', label: m.reminders_list_today },
		{ id: 'scheduled', label: m.reminders_list_scheduled },
		{ id: 'done', label: m.reminders_list_done }
	];

	let list = $state<ReminderListName>('todo');
	let sort = $state<'due' | 'created' | 'title'>('due');
	let grouping = $state<'day' | 'none'>('day');
	let query = $state('');
	let items = $state.raw<Reminder[]>([]);
	let more = $state(false);
	let phase = $state<'loading' | 'ready' | 'failed'>('loading');
	let counts = $state.raw<ReminderSummary | null>(null);
	let creating = $state(false);
	let lists = $state.raw<ReminderListInfo[]>([]);
	let listsKnown = false;
	/** The one list the person looks at; null: every list shown. */
	let activeList = $state<string | null>(null);
	let drawer = $state(false);
	const wide: { current: boolean } =
		typeof window !== 'undefined' && typeof window.matchMedia === 'function'
			? new MediaQuery('min-width: 1024px', true)
			: { current: true };
	let turn = 0;
	let timer: ReturnType<typeof setTimeout> | null = null;
	let rowsEl = $state<HTMLElement | null>(null);

	async function load() {
		const mine = ++turn;
		const until = endOfDay(now());
		try {
			const q = query.trim();
			if (!listsKnown) {
				const known = await api.lists();
				if (mine !== turn) return;
				lists = known.lists;
				listsKnown = true;
				// The list looked at was deleted or is gone: back to every list shown.
				if (activeList !== null && !lists.some((l) => l.id === activeList))
					activeList = null;
			}
			const answer =
				shownIds(lists).length === 0
					? { reminders: [], more: false }
					: q
						? await api.searchReminders(q.slice(0, 200), 100)
						: await api.listReminders({
								list,
								sort: list === 'done' ? 'done' : sort,
								until,
								...(activeList !== null ? { listId: activeList } : {})
							});
			if (mine !== turn) return;
			items = answer.reminders;
			more = answer.more;
			phase = 'ready';
		} catch {
			if (mine === turn) phase = 'failed';
		}
		try {
			counts = await api.summary(until, activeList ?? undefined);
		} catch {
			// The counts are a help: the list stands without them.
		}
		void refreshBadges(session.addons, true);
	}

	onMount(() => void load());
	onDestroy(() => {
		turn++;
		if (timer !== null) clearTimeout(timer);
	});

	/** A list was changed, shown, hidden or deleted: the column and the reminders read again. */
	function reload() {
		listsKnown = false;
		void load();
	}

	function pickList(id: string | null) {
		activeList = id;
		drawer = false;
		void load();
	}

	function choose(next: ReminderListName) {
		list = next;
		query = '';
		void load();
	}

	function search(value: string) {
		query = value;
		if (timer !== null) clearTimeout(timer);
		timer = setTimeout(() => {
			timer = null;
			void load();
		}, 250);
	}

	async function toggle(r: Reminder) {
		try {
			const next = await api.updateReminder(r.id, { done: !r.done, homeTz: browserZone() });
			if (!r.done && next.done)
				toast.success(
					m.reminders_done_toast({ title: shownTitle(r, m.device_untitled()) })
				);
			else if (!r.done && next.dueAt)
				toast.success(m.reminders_next({ when: formatWhen(next, getLocale()) }));
			await load();
		} catch (error) {
			toast.error(errorMessage(error) ?? m.reminders_save_failed());
		}
	}

	const groups = $derived.by((): Group[] => {
		if (query.trim() || grouping === 'none' || list === 'done')
			return [{ key: 'nodate', items }];
		return groupByDay(items, now());
	});

	function heading(g: Group): string {
		switch (g.key) {
			case 'overdue':
				return m.reminders_group_overdue();
			case 'today':
				return m.reminders_group_today();
			case 'tomorrow':
				return m.reminders_group_tomorrow();
			case 'later':
				return formatDay(g.date ?? '', getLocale());
			case 'done':
				return m.reminders_group_done();
			default:
				return m.reminders_group_nodate();
		}
	}

	/** ArrowUp, ArrowDown, Home and End move between the rows. */
	function onRowsKey(event: KeyboardEvent) {
		if (!['ArrowDown', 'ArrowUp', 'Home', 'End'].includes(event.key)) return;
		const rows = [...(rowsEl?.querySelectorAll<HTMLElement>('[data-reminder]') ?? [])];
		if (rows.length === 0) return;
		const at = rows.indexOf(document.activeElement as HTMLElement);
		const to =
			event.key === 'Home'
				? 0
				: event.key === 'End'
					? rows.length - 1
					: Math.min(
							rows.length - 1,
							Math.max(0, at + (event.key === 'ArrowDown' ? 1 : -1))
						);
		event.preventDefault();
		rows[to].focus();
	}

	const selectClass =
		'h-9 min-w-0 flex-1 rounded-md border border-input bg-secondary px-2 text-sm text-foreground outline-none focus-visible:border-ring focus-visible:ring-[3px] focus-visible:ring-ring/40 pointer-coarse:h-11 pointer-coarse:text-base';
	const showSort = $derived(list !== 'done');
</script>

<svelte:head>
	<title>{m.reminders_title()} · Orrby</title>
</svelte:head>

<div class="flex min-h-0 min-w-0 flex-1" data-slot="reminders">
	{#if wide.current}
		<aside
			class="w-56 shrink-0 overflow-y-auto border-e max-md:hidden"
			aria-label={m.lists_drawer()}
			data-slot="lists-aside"
		>
			<ListsColumn
				items={lists}
				{api}
				selected={activeList}
				onselect={pickList}
				onreload={reload}
			/>
		</aside>
	{/if}
	<aside
		class="flex min-h-0 w-full flex-col md:w-96 md:shrink-0 md:border-e {selectedId
			? 'max-md:hidden'
			: ''}"
		aria-label={m.reminders_title()}
	>
		<div class="grid gap-2 border-b p-3">
			<div class="flex items-center gap-2">
				<h1 class="flex-1 text-lg font-bold">{m.reminders_title()}</h1>
				{#if !wide.current}
					<Button variant="secondary" size="sm" onclick={() => (drawer = true)}>
						<ListsIcon aria-hidden="true" />
						<span>{m.lists_drawer()}</span>
					</Button>
				{/if}
				<ExportButton addon="reminders" helpId="reminders-export-help" />
				<Button size="sm" onclick={() => (creating = true)}>
					<PlusIcon aria-hidden="true" />
					{m.reminders_new()}
				</Button>
			</div>
			<ExportHelp id="reminders-export-help" />
			<nav aria-label={m.reminders_lists_label()}>
				<ul class="grid grid-cols-4 gap-1">
					{#each LISTS as l (l.id)}
						{const n = $derived(counts ? counts[l.id] : null)}
						<li>
							<button
								type="button"
								data-list={l.id}
								aria-current={list === l.id && !query.trim() ? 'page' : undefined}
								class="flex w-full flex-col items-center rounded-md px-1 py-1.5 text-xs font-medium hover:bg-accent aria-[current=page]:bg-primary-soft aria-[current=page]:text-primary-ink pointer-coarse:py-2.5"
								onclick={() => choose(l.id)}
							>
								<span class="text-base font-bold tabular-nums">{n ?? '·'}</span>
								<span class="truncate">{l.label()}</span>
							</button>
						</li>
					{/each}
				</ul>
			</nav>
			<Input
				type="search"
				maxlength={200}
				aria-label={m.reminders_search_label()}
				placeholder={m.reminders_search_placeholder()}
				value={query}
				oninput={(event) => search(event.currentTarget.value)}
			/>
			{#if showSort}
				<div class="flex gap-2">
					<select
						class={selectClass}
						aria-label={m.reminders_sort_label()}
						bind:value={sort}
						onchange={() => load()}
					>
						<option value="due">{m.reminders_sort_due()}</option>
						<option value="created">{m.reminders_sort_created()}</option>
						<option value="title">{m.reminders_sort_title()}</option>
					</select>
					<select
						class={selectClass}
						aria-label={m.reminders_group_label()}
						bind:value={grouping}
					>
						<option value="day">{m.reminders_group_day()}</option>
						<option value="none">{m.reminders_group_none()}</option>
					</select>
				</div>
			{/if}
		</div>

		<!-- svelte-ignore a11y_no_noninteractive_element_interactions -->
		<div
			class="min-h-0 flex-1 overflow-y-auto p-2"
			bind:this={rowsEl}
			onkeydown={onRowsKey}
			aria-label={m.reminders_list_label()}
			role="group"
		>
			{#if phase === 'loading'}
				<p role="status" class="p-4 text-sm text-muted-foreground">
					{m.reminders_loading()}
				</p>
			{:else if phase === 'failed'}
				<div class="grid place-items-center gap-2 p-4 text-center">
					<p role="alert" class="text-sm text-destructive">{m.reminders_load_failed()}</p>
					<Button variant="secondary" onclick={() => load()}>{m.action_retry()}</Button>
				</div>
			{:else if items.length === 0}
				<p class="p-4 text-sm text-muted-foreground">
					{query.trim()
						? m.reminders_search_none({ query: query.trim() })
						: m.reminders_empty()}
				</p>
			{:else}
				{#each groups as g (g.key + (g.date ?? ''))}
					<section data-group={g.key} class="mb-2">
						{#if groups.length > 1 || g.key !== 'nodate'}
							<h2
								class="px-2 py-1 text-xs font-semibold tracking-wide uppercase {g.key ===
								'overdue'
									? 'text-destructive'
									: 'text-muted-foreground'}"
							>
								{heading(g)}
							</h2>
						{/if}
						<ul class="grid gap-0.5">
							{#each g.items as r (r.id)}
								{const late = $derived(isOverdue(r, now()))}
								<li
									class="flex items-start gap-2 rounded-md px-1 hover:bg-accent {selectedId ===
									r.id
										? 'bg-primary-soft'
										: ''}"
								>
									<button
										type="button"
										role="checkbox"
										aria-checked={r.done}
										aria-label={r.done
											? m.reminders_mark_todo({
													title: shownTitle(r, m.device_untitled())
												})
											: m.reminders_mark_done({
													title: shownTitle(r, m.device_untitled())
												})}
										disabled={r.level === 'read'}
										class="mt-2 grid size-5 shrink-0 place-items-center rounded-full border-2 disabled:cursor-not-allowed disabled:opacity-50 {r.done
											? 'border-primary bg-primary text-primary-foreground'
											: late
												? 'border-destructive'
												: 'border-muted-foreground'} pointer-coarse:size-7"
										onclick={() => toggle(r)}
									>
										{#if r.done}<CheckIcon
												class="size-3"
												aria-hidden="true"
											/>{/if}
									</button>
									<button
										type="button"
										data-reminder={r.id}
										aria-current={selectedId === r.id ? 'true' : undefined}
										class="min-w-0 flex-1 py-1.5 text-start pointer-coarse:py-2.5"
										onclick={() => navigate(r.id)}
									>
										<span
											class="block truncate font-medium {r.done
												? 'text-muted-foreground line-through'
												: ''}"
										>
											{shownTitle(r, m.device_untitled())}
										</span>
										{#if r.dueAt || r.excerpt}
											<span
												class="flex items-center gap-1 text-xs text-muted-foreground"
											>
												{#if r.dueAt}
													<span
														class={late
															? 'font-semibold text-destructive'
															: ''}
													>
														{formatWhen(r, getLocale())}
													</span>
												{/if}
												{#if r.repeat !== 'none'}
													<RepeatIcon
														class="size-3"
														aria-label={m.reminders_repeat_label()}
													/>
												{/if}
												{#if r.excerpt}<span class="truncate">
														{r.excerpt}
													</span>{/if}
											</span>
										{/if}
									</button>
								</li>
							{/each}
						</ul>
					</section>
				{/each}
				{#if more}
					<p class="p-2 text-xs text-muted-foreground">
						{m.reminders_more({ count: items.length })}
					</p>
				{/if}
			{/if}
		</div>
	</aside>
	<section class="min-h-0 min-w-0 flex-1 {selectedId ? '' : 'max-md:hidden'}">
		{#if selectedId}
			{#key selectedId}
				<ReminderDetail
					id={selectedId}
					{api}
					{files}
					{now}
					{lists}
					onchanged={() => load()}
					onclose={() => navigate('')}
				/>
			{/key}
		{:else}
			<p class="grid size-full place-items-center p-6 text-center text-muted-foreground">
				{m.reminders_choose()}
			</p>
		{/if}
	</section>
</div>

{#if !wide.current}
	<Sheet.Root bind:open={drawer}>
		<Sheet.Content side="left" data-slot="lists-drawer">
			<ColumnDrawerHeader title={m.lists_drawer()} />
			<ListsColumn
				items={lists}
				{api}
				selected={activeList}
				onselect={pickList}
				onreload={reload}
			/>
		</Sheet.Content>
	</Sheet.Root>
{/if}

<NewReminderDialog
	bind:open={creating}
	{api}
	{now}
	{lists}
	preferredList={activeList}
	oncreated={(r) => {
		void load();
		navigate(r.id);
	}}
/>
