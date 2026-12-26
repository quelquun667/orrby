<script lang="ts">
	import { shownTitle } from '../shared/repeat';
	import ChevronLeftIcon from '@lucide/svelte/icons/chevron-left';
	import ChevronRightIcon from '@lucide/svelte/icons/chevron-right';
	import MapPinIcon from '@lucide/svelte/icons/map-pin';
	import PlusIcon from '@lucide/svelte/icons/plus';
	import RepeatIcon from '@lucide/svelte/icons/repeat';
	import CalendarsIcon from '@lucide/svelte/icons/calendar-days';
	import { onDestroy, untrack } from 'svelte';
	import { MediaQuery } from 'svelte/reactivity';
	import { goto, pushState, replaceState } from '$app/navigation';
	import { resolve } from '$app/paths';
	import { page } from '$app/state';
	import { Button } from '#lib/components/ui/button/index.ts';
	import * as Sheet from '#lib/components/ui/sheet/index.ts';
	import ColumnDrawerHeader from '../shared/ColumnDrawerHeader.svelte';
	import { getLocale } from '#lib/i18n/locale.ts';
	import * as m from '#lib/paraglide/messages.js';
	import { colourOf, hexOf, shownIds } from '../shared/collections.ts';
	import ExportButton from '../shared/ExportButton.svelte';
	import ExportHelp from '../shared/ExportHelp.svelte';
	import CalendarsColumn from './CalendarsColumn.svelte';
	import EventDialog from './EventDialog.svelte';
	import { realFiles, type CalendarFiles } from './files-port.ts';
	import { calendarApi } from './index.ts';
	import type { CalendarApi, CalendarEvent, CalendarInfo } from './types';
	import {
		byDay,
		daysOf,
		LIST_DAYS,
		localDate,
		localTime,
		locationSearch,
		midnight,
		parseLocation,
		step,
		windowOf,
		type DialogTarget,
		type View
	} from './view.ts';

	/*
	 * The screen of the Calendar component, at `/a/calendar` and
	 * `/a/calendar/<id>` (an event opened from a link or a search): the month,
	 * the week, or the list of what is coming, with "Today" and the arrows to
	 * page. A phone starts on the list. Clicking an event opens its box; a day
	 * of the month opens its week.
	 *
	 * Since 1.9.0 a column at the left lists the calendars (a drawer on a phone):
	 * mine and the ones shared with me, each shown or hidden by its box. The
	 * events asked for are those of the calendars shown, each in the colour of
	 * its calendar for the person unless it has its own.
	 *
	 * The view and the day are in the address (`?view=week&date=2026-11-23`): the
	 * arrows and "Today" replace the entry of the history, a change of view adds
	 * one, a reload or a shared link opens the same view, and the back button
	 * goes back to the previous one. What is missing or invalid is the default.
	 */
	let {
		rest,
		api = calendarApi,
		files = realFiles,
		now = () => new Date(),
		navigate = (to: string) => {
			// The view and the day stay in the address when the box closes.
			const path = resolve('/(app)/a/[id]/[...rest]', { id: 'calendar', rest: to });
			// eslint-disable-next-line svelte/no-navigation-without-resolve
			void goto(path + page.url.search);
		}
	}: {
		rest: string;
		api?: CalendarApi;
		files?: CalendarFiles;
		now?: () => Date;
		navigate?: (to: string) => void;
	} = $props();

	const phone =
		typeof window !== 'undefined' && window.matchMedia?.('(max-width: 767px)').matches;
	const defaultView: View = phone ? 'list' : 'month';
	// The day the screen opens on: the clock is read once, when it opens.
	const opening = untrack(() => localDate(now()));
	const named = untrack(() => parseLocation(page.url.search, opening, defaultView));
	let view = $state<View>(named.view);
	let anchor = $state(named.anchor);
	let items = $state.raw<CalendarEvent[]>([]);
	let more = $state(false);
	let calendars = $state.raw<CalendarInfo[]>([]);
	let calendarsKnown = false;
	let drawer = $state(false);
	let phase = $state<'loading' | 'ready' | 'failed'>('loading');
	let dialogOpen = $state(false);
	let target = $state<DialogTarget>({ kind: 'new', day: opening });
	let turn = 0;

	// The column sits at the left of a wide window; a narrow one opens it as a drawer.
	const wide: { current: boolean } =
		typeof window !== 'undefined' && typeof window.matchMedia === 'function'
			? new MediaQuery('min-width: 1024px', true)
			: { current: true };

	const today = $derived(localDate(now()));
	const days = $derived(daysOf(view, anchor));
	const perDay = $derived(byDay(items, days));

	async function load() {
		const mine = ++turn;
		const { from, to } = windowOf(days);
		try {
			if (!calendarsKnown) {
				const answer = await api.calendars();
				if (mine !== turn) return;
				calendars = answer.calendars;
				calendarsKnown = true;
			}
			const shown = shownIds(calendars);
			// No calendar shown: nothing to ask for (an empty list would ask for them all).
			const answer =
				shown.length === 0
					? { occurrences: [], more: false }
					: await api.occurrences(from, to, shown);
			if (mine !== turn) return;
			items = answer.occurrences;
			more = answer.more;
			phase = 'ready';
		} catch {
			if (mine === turn) phase = 'failed';
		}
	}

	$effect(() => {
		void days;
		untrack(() => void load());
	});
	onDestroy(() => turn++);

	/** A calendar was changed, shown, hidden or deleted: both the column and the events read again. */
	function reload() {
		calendarsKnown = false;
		void load();
	}

	// An event named by the address (a link or a search) opens in its box.
	$effect(() => {
		const id = rest.split('/')[0];
		if (!id) return;
		untrack(() => {
			target = { kind: 'edit', id, occurrence: null };
			dialogOpen = true;
		});
	});
	$effect(() => {
		if (!dialogOpen && rest) untrack(() => navigate(''));
	});

	function openEvent(o: CalendarEvent) {
		target = { kind: 'edit', id: o.id, occurrence: o.occurrence };
		dialogOpen = true;
	}

	function create(day: string) {
		target = { kind: 'new', day };
		dialogOpen = true;
	}

	/** Shows a view on a day and writes it in the address: a new entry of the history, or the same one. */
	function go(nextView: View, nextAnchor: string, how: 'push' | 'replace') {
		if (nextView === view && nextAnchor === anchor && how === 'push') return;
		view = nextView;
		anchor = nextAnchor;
		// The address on screen with another query: already resolved.
		const url = new URL(locationSearch(nextView, nextAnchor), page.url.href);
		/* eslint-disable svelte/no-navigation-without-resolve */
		if (how === 'push') pushState(url, page.state);
		else replaceState(url, page.state);
		/* eslint-enable svelte/no-navigation-without-resolve */
	}

	// The back and forward buttons: the address names the view again.
	$effect(() => {
		const search = page.url.search;
		untrack(() => {
			const wanted = parseLocation(search, today, defaultView);
			if (wanted.view !== view || wanted.anchor !== anchor) {
				view = wanted.view;
				anchor = wanted.anchor;
			}
		});
	});

	const locale = $derived(getLocale());
	const heading = $derived.by(() => {
		if (view === 'month')
			return new Intl.DateTimeFormat(locale, { month: 'long', year: 'numeric' }).format(
				midnight(anchor)
			);
		const fmt = new Intl.DateTimeFormat(locale, { day: 'numeric', month: 'short' });
		return `${fmt.format(midnight(days[0]))} – ${fmt.format(midnight(days[days.length - 1]))}`;
	});
	const weekdayNames = $derived(
		daysOf('week', '2026-11-16').map((d) =>
			new Intl.DateTimeFormat(locale, { weekday: 'short' }).format(midnight(d))
		)
	);
	const dayLabel = (d: string) =>
		new Intl.DateTimeFormat(locale, { weekday: 'long', day: 'numeric', month: 'long' }).format(
			midnight(d)
		);
	// The date in full, with its year, for what a screen reader says.
	const fullDay = (d: string) =>
		new Intl.DateTimeFormat(locale, { dateStyle: 'full' }).format(midnight(d));
	/** The first day an occurrence shows on: the days after it say it continues. */
	const firstDay = (o: CalendarEvent) =>
		o.allDay ? o.start.date : localDate(new Date(o.startAt));
	const timeLabel = (o: CalendarEvent, d: string) =>
		o.allDay
			? m.calendar_all_day()
			: d === firstDay(o)
				? localTime(new Date(o.startAt))
				: m.calendar_continued();
	const rangeLabel = (o: CalendarEvent, d: string) =>
		o.allDay
			? m.calendar_all_day()
			: d === firstDay(o)
				? `${localTime(new Date(o.startAt))} – ${localTime(new Date(o.endAt))}`
				: m.calendar_continued();
	/** The colour of an event: its own, else its calendar's for the person. */
	const hexFor = (o: CalendarEvent) => {
		if (o.colour) return hexOf(o.colour);
		const calendar = calendars.find((c) => c.id === o.calendarId);
		return hexOf(calendar ? colourOf(calendar) : 'teal');
	};
	const chip = (o: CalendarEvent) =>
		`border-color: ${hexFor(o)}; background: color-mix(in srgb, ${hexFor(o)} 14%, transparent)`;

	const VIEWS: { id: View; label: () => string }[] = [
		{ id: 'month', label: m.calendar_view_month },
		{ id: 'week', label: m.calendar_view_week },
		{ id: 'list', label: m.calendar_view_list }
	];
	const listDays = $derived(days.filter((d) => (perDay.get(d)?.length ?? 0) > 0));
</script>

<svelte:head>
	<title>{m.calendar_title()} · Orrby</title>
</svelte:head>

<div class="flex min-h-0 min-w-0 flex-1 flex-col" data-slot="calendar">
	<header class="flex flex-wrap items-center gap-2 border-b p-3">
		<h1 class="text-lg font-bold">{m.calendar_title()}</h1>
		<div class="flex items-center gap-1">
			<Button variant="secondary" size="sm" onclick={() => go(view, today, 'replace')}>
				{m.calendar_today()}
			</Button>
			<Button
				variant="ghost"
				size="icon"
				aria-label={m.calendar_previous()}
				onclick={() => go(view, step(view, anchor, -1), 'replace')}
			>
				<ChevronLeftIcon aria-hidden="true" />
			</Button>
			<Button
				variant="ghost"
				size="icon"
				aria-label={m.calendar_next()}
				onclick={() => go(view, step(view, anchor, 1), 'replace')}
			>
				<ChevronRightIcon aria-hidden="true" />
			</Button>
		</div>
		<p class="min-w-0 flex-1 truncate font-semibold first-letter:uppercase" aria-live="polite">
			{heading}
		</p>
		<div class="flex rounded-md border p-0.5" role="group" aria-label={m.calendar_view_label()}>
			{#each VIEWS as v (v.id)}
				<button
					type="button"
					data-view={v.id}
					aria-pressed={view === v.id}
					class="rounded px-2.5 py-1 text-sm font-medium hover:bg-accent aria-pressed:bg-primary-soft aria-pressed:text-primary-ink pointer-coarse:py-2"
					onclick={() => go(v.id, anchor, 'push')}
				>
					{v.label()}
				</button>
			{/each}
		</div>
		{#if !wide.current}
			<Button variant="secondary" size="sm" onclick={() => (drawer = true)}>
				<CalendarsIcon aria-hidden="true" />
				<span>{m.calendars_drawer()}</span>
			</Button>
		{/if}
		<ExportButton addon="calendar" helpId="calendar-export-help" />
		<Button size="sm" onclick={() => create(anchor < today ? today : anchor)}>
			<PlusIcon aria-hidden="true" />
			<span class="max-sm:sr-only">{m.calendar_new()}</span>
		</Button>
	</header>
	<ExportHelp id="calendar-export-help" class="border-b px-3 py-1" />

	<div class="flex min-h-0 flex-1">
		{#if wide.current}
			<aside
				class="w-60 shrink-0 overflow-y-auto border-e"
				aria-label={m.calendars_drawer()}
				data-slot="calendars-aside"
			>
				<CalendarsColumn items={calendars} {api} onreload={reload} />
			</aside>
		{/if}
		<div class="min-h-0 min-w-0 flex-1 overflow-y-auto">
			{#if phase === 'loading'}
				<p role="status" class="p-4 text-sm text-muted-foreground">
					{m.calendar_loading()}
				</p>
			{:else if phase === 'failed'}
				<div class="grid place-items-center gap-2 p-4 text-center">
					<p role="alert" class="text-sm text-destructive">{m.calendar_load_failed()}</p>
					<Button variant="secondary" onclick={() => load()}>{m.action_retry()}</Button>
				</div>
			{:else if view === 'list'}
				<div class="mx-auto grid max-w-3xl gap-4 p-3" data-slot="calendar-list">
					{#if listDays.length === 0}
						<p class="p-4 text-sm text-muted-foreground">
							{m.calendar_list_empty({ days: LIST_DAYS })}
						</p>
					{/if}
					{#each listDays as d (d)}
						<section aria-label={dayLabel(d)}>
							<h2
								class="mb-1 text-sm font-semibold first-letter:uppercase {d ===
								today
									? 'text-primary-ink'
									: 'text-muted-foreground'}"
							>
								{d === today ? `${m.calendar_today()} · ` : ''}{dayLabel(d)}
							</h2>
							<ul class="grid gap-1">
								{#each perDay.get(d) ?? [] as o (o.id + (o.occurrence ?? ''))}
									<li>
										<button
											type="button"
											class="flex w-full items-start gap-3 rounded-md border-s-4 px-3 py-2 text-start hover:brightness-95 pointer-coarse:py-3"
											style={chip(o)}
											onclick={() => openEvent(o)}
										>
											<span
												class="w-24 shrink-0 text-sm text-muted-foreground tabular-nums"
											>
												{rangeLabel(o, d)}
											</span>
											<span class="min-w-0 flex-1">
												<span class="flex items-center gap-1 font-medium">
													<span class="truncate">
														{shownTitle(o, m.device_untitled())}
													</span>
													{#if o.repeat !== 'none'}
														<RepeatIcon
															class="size-3.5 shrink-0 text-muted-foreground"
															aria-label={m.calendar_repeating()}
														/>
													{/if}
												</span>
												{#if o.place}
													<span
														class="flex items-center gap-1 truncate text-xs text-muted-foreground"
													>
														<MapPinIcon
															class="size-3"
															aria-hidden="true"
														/>{o.place}
													</span>
												{/if}
											</span>
										</button>
									</li>
								{/each}
							</ul>
						</section>
					{/each}
				</div>
			{:else}
				<div
					class="grid min-h-full grid-cols-7 {view === 'month'
						? 'grid-rows-[auto_repeat(6,minmax(5.5rem,1fr))] max-md:grid-rows-[auto_repeat(6,minmax(3.25rem,1fr))]'
						: 'grid-rows-[auto_1fr] max-md:grid-cols-1 max-md:grid-rows-none'}"
					data-slot="calendar-{view}"
				>
					{#each weekdayNames as w, i (i)}
						<div
							class="border-b px-2 py-1 text-xs font-semibold text-muted-foreground uppercase {view ===
							'week'
								? 'max-md:hidden'
								: ''}"
						>
							{w}
						</div>
					{/each}
					{#each days as d (d)}
						{const list = $derived(perDay.get(d) ?? [])}
						{const outside = $derived(
							view === 'month' && d.slice(0, 7) !== anchor.slice(0, 7)
						)}
						{const cap = $derived(view === 'month' ? 3 : 50)}
						<div
							role="group"
							aria-label={fullDay(d)}
							aria-current={d === today ? 'date' : undefined}
							class="relative flex min-w-0 flex-col gap-0.5 border-e border-b p-1 {outside
								? 'bg-muted/40 text-muted-foreground'
								: ''} {view === 'week' ? 'min-h-40' : ''}"
							data-day={d}
						>
							<div class="flex items-center gap-1">
								<button
									type="button"
									class="grid h-7 min-w-7 place-items-center rounded-full px-1 text-sm tabular-nums hover:bg-accent {d ===
									today
										? 'bg-primary font-bold text-primary-foreground hover:bg-primary'
										: ''} {view === 'month' ? 'max-md:hidden' : ''}"
									aria-label={m.calendar_new_on({ day: dayLabel(d) })}
									onclick={() => create(d)}
								>
									{Number(d.slice(8))}
								</button>
								{#if view === 'month'}
									<!-- A phone: the number is text, the whole cell opens the week. -->
									<span
										class="grid h-6 min-w-6 place-items-center rounded-full px-1 text-xs tabular-nums md:hidden {d ===
										today
											? 'bg-primary font-bold text-primary-foreground'
											: ''}"
										aria-hidden="true"
									>
										{Number(d.slice(8))}
									</span>
								{/if}
								{#if view === 'week'}
									<span
										class="text-xs text-muted-foreground first-letter:uppercase md:hidden"
									>
										{dayLabel(d)}
									</span>
								{/if}
							</div>
							{#if view === 'month'}
								<button
									type="button"
									class="absolute inset-0 rounded-sm focus-visible:ring-[3px] focus-visible:ring-ring/50 focus-visible:outline-none md:hidden"
									data-slot="day-open"
									aria-label={m.calendar_day_open({
										day: fullDay(d),
										count: list.length
									})}
									onclick={() => go('week', d, 'push')}
								></button>
								<div
									class="flex flex-wrap items-center gap-0.5 px-0.5 md:hidden"
									data-slot="day-dots"
									aria-hidden="true"
								>
									{#each list.slice(0, 4) as o (o.id + (o.occurrence ?? ''))}
										<span
											class="size-1.5 rounded-full"
											style="background: {hexFor(o)}"
										></span>
									{/each}
									{#if list.length > 4}
										<span
											class="text-[10px] leading-none text-muted-foreground"
										>
											+{list.length - 4}
										</span>
									{/if}
								</div>
							{/if}
							<div
								class="flex min-w-0 flex-col gap-0.5 {view === 'month'
									? 'max-md:hidden'
									: ''}"
							>
								{#each list.slice(0, cap) as o (o.id + (o.occurrence ?? ''))}
									<button
										type="button"
										class="rounded flex min-w-0 items-center gap-1 border-s-[3px] px-1 py-0.5 text-start text-xs hover:brightness-95 pointer-coarse:py-1.5"
										style={chip(o)}
										title={`${rangeLabel(o, d)} · ${shownTitle(o, m.device_untitled())}`}
										aria-label={m.calendar_event_label({
											title: shownTitle(o, m.device_untitled()),
											day: fullDay(d),
											time: rangeLabel(o, d)
										})}
										onclick={() => openEvent(o)}
									>
										{#if !o.allDay}
											<span
												class="shrink-0 text-muted-foreground tabular-nums"
											>
												{timeLabel(o, d)}
											</span>
										{/if}
										<span class="truncate font-medium">
											{shownTitle(o, m.device_untitled())}
										</span>
									</button>
								{/each}
								{#if list.length > cap}
									<button
										type="button"
										class="px-1 text-start text-xs text-muted-foreground hover:underline"
										onclick={() => go('week', d, 'push')}
									>
										{m.calendar_more_on_day({ count: list.length - cap })}
									</button>
								{/if}
							</div>
						</div>
					{/each}
				</div>
			{/if}
			{#if more}
				<p class="p-2 text-xs text-muted-foreground">{m.calendar_more()}</p>
			{/if}
		</div>
	</div>
</div>

{#if !wide.current}
	<Sheet.Root bind:open={drawer}>
		<Sheet.Content side="left" data-slot="calendars-drawer">
			<ColumnDrawerHeader title={m.calendars_drawer()} />
			<CalendarsColumn items={calendars} {api} onreload={reload} />
		</Sheet.Content>
	</Sheet.Root>
{/if}

<EventDialog
	bind:open={dialogOpen}
	{target}
	{api}
	{files}
	{now}
	{calendars}
	onchanged={() => load()}
/>
