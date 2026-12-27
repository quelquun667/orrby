<script lang="ts">
	import FileIcon from '@lucide/svelte/icons/file';
	import FolderIcon from '@lucide/svelte/icons/folder';
	import LinkIcon from '@lucide/svelte/icons/link';
	import TriangleAlertIcon from '@lucide/svelte/icons/triangle-alert';
	import Trash2Icon from '@lucide/svelte/icons/trash-2';
	import XIcon from '@lucide/svelte/icons/x';
	import { tick, untrack } from 'svelte';
	import { toast } from 'svelte-sonner';
	import ConfirmDialog from '#lib/components/app/ConfirmDialog.svelte';
	import { Button, buttonVariants } from '#lib/components/ui/button/index.ts';
	import * as Dialog from '#lib/components/ui/dialog/index.ts';
	import { focusFirstControl } from '#lib/components/ui/dialog/focus.ts';
	import { Input } from '#lib/components/ui/input/index.ts';
	import { getLocale } from '#lib/i18n/locale.ts';
	import * as m from '#lib/paraglide/messages.js';
	import LinkPicker from '../shared/LinkPicker.svelte';
	import RepeatEditor from '../shared/RepeatEditor.svelte';
	import { checkRule, ruleFromRepeat, ruleInput, type RepeatRule } from '../shared/repeat.ts';
	import {
		convertible,
		dayShift,
		isUTCSeries,
		isUTCZone,
		localRule,
		localUntil,
		repeatShape,
		shiftWall,
		utcRuleBack,
		viewKey,
		viewOffset
	} from '../shared/utc-series.ts';
	import { otherZoneNote, utcSeriesNote } from '../shared/zone.ts';
	import { errorMessage } from './errors.ts';
	import type { CalendarFiles } from './files-port.ts';
	import { defaultOf, displayName, writable } from '../shared/collections.ts';
	import type {
		CalendarApi,
		CalendarEvent,
		CalendarInfo,
		Colour,
		EventLink,
		WallClock
	} from './types';
	import {
		browserZone,
		COLOURS,
		defaultTimes,
		type DialogTarget,
		losesExceptions,
		MAX_DESCRIPTION_BYTES,
		midnight,
		moveSeries,
		textBytes
	} from './view.ts';

	/*
	 * The box of an event, to create one or change one. For an occurrence of a
	 * repeating event, "This event" or "All events" says what Save and Delete
	 * touch. The focus starts on the title, Tab stays in the box, Enter saves,
	 * and the focus goes back to what opened it when it closes. Its fields
	 * scroll between a fixed title and a fixed row of buttons, so that Save
	 * and Delete stay in view on a short screen.
	 *
	 * Since 1.9.0 it has a "Calendar" choice (only the calendars the person may add
	 * to; on an existing event, those of the same owner), and an event of a calendar
	 * shared to read opens read-only, with who shares it. Linking a file is the
	 * owner's.
	 *
	 * From "+ Link" > "Link an event" of a file (LinkEventDialog), a new event
	 * starts with the item's name as its title and is linked to it once made.
	 */
	let {
		open = $bindable(false),
		target,
		api,
		files,
		now = () => new Date(),
		linkTo = null,
		calendars = [],
		onchanged
	}: {
		open: boolean;
		target: DialogTarget;
		api: CalendarApi;
		files: CalendarFiles;
		now?: () => Date;
		/** A new event is linked to this file or folder once made, and titled after it. */
		linkTo?: { nodeId: string; name: string } | null;
		/** The calendars the person sees (1.9.0). */
		calendars?: CalendarInfo[];
		/** Something was saved or deleted: the view reads itself again. */
		onchanged: () => void;
	} = $props();

	const LAST_KEY = 'orrby.calendar.lastCalendar';
	let phase = $state<'loading' | 'ready' | 'failed'>('ready');
	/** The event as the server sent it. */
	let shown = $state.raw<CalendarEvent | null>(null);
	/**
	 * What the fields show of it: the same, except for a series a device wrote
	 * on UTC's clock (#135), which reads on the browser's clock.
	 */
	let display = $state.raw<CalendarEvent | null>(null);
	/** The offset of that clock from UTC in minutes; null: the event is not such a series. */
	let utcOff = $state<number | null>(null);
	/**
	 * The offset at the moment the box shows: the occurrence opened, in its own
	 * season; the series' first moment when the series itself is opened. Its
	 * repeat and last day read with `utcOff`, its times with this one.
	 */
	let shownOff = $state<number | null>(null);
	/**
	 * Such a series whose days do not read exactly on the browser's clock
	 * (`convertible`): it stays on UTC's clock unless its repeat is made again.
	 */
	let keepUTC = $state(false);
	/** The time fields as they were shown, to tell whether a time changed. */
	let shownKey = '';
	let title = $state('');
	let place = $state('');
	let description = $state('');
	/** '' : the colour of the calendar. */
	let colour = $state<Colour | ''>('');
	let calendarId = $state('');
	let allDay = $state(false);
	let startDate = $state('');
	let startTime = $state('09:00');
	let endDate = $state('');
	let endTime = $state('10:00');
	/** The repeat Orrby understands; null: it does not repeat. */
	let rule = $state<RepeatRule | null>(null);
	/** The device's rule is replaced by `rule` on saving. */
	let replaceRule = $state(false);
	/** The repeat editor holds a refused rule (an end chosen and left empty, say). */
	let repeatInvalid = $state(false);
	let scope = $state<'one' | 'all'>('one');
	let busy = $state(false);
	let links = $state.raw<EventLink[]>([]);
	let picking = $state(false);
	let turn = 0;
	let confirmOpen = $state(false);

	const editing = $derived(target.kind === 'edit');
	/** An event of a calendar shared to read: nothing in it changes. */
	const readOnly = $derived(editing && shown?.level === 'read');
	const ownerOnly = $derived(shown?.level === 'owner');
	const ownerName = $derived(
		calendars.find((c) => c.id === shown?.calendarId)?.owner?.name ?? ''
	);
	/** The calendars the event may be put in: where the person may add; on an existing event, its owner's. */
	const choices = $derived.by(() => {
		const may = writable(calendars);
		if (!editing || !shown) return may;
		const owner = calendars.find((c) => c.id === shown!.calendarId)?.owner?.id ?? null;
		return may.filter((c) => (c.owner?.id ?? null) === owner);
	});
	const oneOfMany = $derived(shown !== null && shown.occurrence !== null);
	/** The device's own repeat, which Orrby shows but does not edit. */
	const foreign = $derived(shown?.ruleForeign ?? null);
	const truncated = $derived(shown?.truncated ?? []);
	const untitled = $derived(shown?.untitled === true);
	/** The event keeps its own zone: its fields read in it, which may not be the browser's. */
	const zoneNote = $derived(
		editing
			? utcOff !== null
				? utcSeriesNote(readOnly || keepUTC)
				: otherZoneNote(shown?.tz, browserZone())
			: null
	);
	const ruleErrors = $derived(rule ? checkRule(rule, startDate) : {});
	const ruleInvalid = $derived(
		repeatInvalid || (!(foreign !== null && !replaceRule) && Object.keys(ruleErrors).length > 0)
	);

	/** The calendar a new event goes to: the one used last, else the person's own default. */
	function firstChoice(): string {
		let last: string | null = null;
		try {
			last = localStorage.getItem(LAST_KEY);
		} catch {
			// Storage is off: the default applies.
		}
		const may = writable(calendars);
		return may.find((c) => c.id === last)?.id ?? defaultOf(may)?.id ?? may[0]?.id ?? '';
	}

	/**
	 * A series on UTC's clock, on the browser's: `master` is the series' first
	 * occurrence. Its repeat reads in the season of that first occurrence, the
	 * times shown in the season of the occurrence opened: a summer occurrence
	 * shows the summer time the grid shows.
	 */
	function utcView(
		e: CalendarEvent,
		master: CalendarEvent
	): { display: CalendarEvent; off: number; at: number; keep: boolean } | null {
		if (!isUTCSeries(e.tz, e.repeat !== 'none' || !!e.ruleForeign, !e.allDay)) return null;
		// A browser on UTC reads the series as it is: nothing moves, nothing to say.
		if (isUTCZone(browserZone())) return null;
		const first = master.start;
		const off = viewOffset(browserZone(), first);
		const at = viewOffset(browserZone(), e.start);
		const rule = e.rule ? localRule(e.rule, first, off) : e.rule;
		const freq = e.rule?.freq ?? (e.repeat === 'none' ? null : e.repeat);
		return {
			off,
			at,
			keep: !convertible(freq, !!e.ruleForeign, first, off),
			display: {
				...e,
				start: shiftWall(e.start, at),
				end: shiftWall(e.end, at),
				until: localUntil(e.until, first, off),
				...(rule !== undefined ? { rule } : {})
			}
		};
	}

	/** What the time fields hold now. */
	const timeKey = () =>
		viewKey({
			allDay,
			start: `${startDate} ${startTime}`,
			end: `${endDate} ${endTime}`,
			rule
		});

	function fill(
		e: CalendarEvent | null,
		day: string,
		view: { display: CalendarEvent; off: number; at: number; keep: boolean } | null = null
	) {
		shown = e;
		display = view?.display ?? e;
		utcOff = view?.off ?? null;
		shownOff = view?.at ?? null;
		keepUTC = view?.keep ?? false;
		const d = view?.display ?? e;
		const times = d ?? defaultTimes(day, now());
		title = e?.title ?? linkTo?.name.slice(0, 300) ?? '';
		place = e?.place ?? '';
		description = e?.description ?? '';
		colour = e?.colour ?? '';
		calendarId = e?.calendarId ?? firstChoice();
		allDay = e?.allDay ?? false;
		startDate = times.start.date;
		startTime = e?.allDay ? '09:00' : times.start.time;
		endDate = times.end.date;
		endTime = e?.allDay ? '10:00' : times.end.time;
		rule =
			d?.rule !== undefined
				? d.rule
				: ruleFromRepeat(d?.repeat ?? 'none', d?.until ?? null, times.start.date);
		replaceRule = false;
		scope = 'one';
		links = [];
		// Read untracked: fill() runs in the effect that opens the box, which must not
		// depend on the fields (a change to them would fill the box again).
		shownKey = untrack(timeKey);
	}

	async function loadLinks(id: string) {
		try {
			links = (await api.eventLinks(id)).links;
		} catch {
			links = [];
		}
	}

	// A fresh box each time it opens.
	$effect(() => {
		if (!open) return;
		const t = target;
		const mine = ++turn;
		if (t.kind === 'new') {
			fill(null, t.day);
			phase = 'ready';
			return;
		}
		phase = 'loading';
		api.getEvent(t.id, t.occurrence).then(
			async (e) => {
				// A series on UTC's clock reads on the browser's: its repeat in the season of its
				// first occurrence, the occurrence opened in its own.
				const utc = isUTCSeries(e.tz, e.repeat !== 'none' || !!e.ruleForeign, !e.allDay);
				const master =
					utc && e.occurrence !== null ? await api.getEvent(t.id).catch(() => e) : e;
				if (mine !== turn) return;
				const view = utcView(e, master);
				fill(e, (view?.display ?? e).start.date, view);
				phase = 'ready';
				void loadLinks(t.id);
				// The box opened on "Loading": its focus goes to the title now
				// there is one, unless the person already moved it.
				void tick().then(() => {
					const title = document.getElementById('event-title');
					const box = title?.closest('[data-slot="dialog-content"]');
					const at = document.activeElement;
					if (
						title &&
						box &&
						(!box.contains(at) ||
							at?.closest('[data-slot="event-actions"]') ||
							at === box)
					)
						title.focus();
				});
			},
			() => {
				if (mine === turn) phase = 'failed';
			}
		);
	});

	/**
	 * How many occurrences changed on their own saving would drop: only when
	 * "all" is what is saved and the start, the all-day or the repeat changes.
	 */
	const lost = $derived.by(() => {
		if (!shown || !display || target.kind !== 'edit' || (oneOfMany && scope === 'one'))
			return 0;
		const start: WallClock = { date: startDate, time: allDay ? '00:00' : startTime };
		// What an occurrence changed on its own hangs on the shape of the repeat
		// (how often, which days), not on how it ends.
		const shape = (r: RepeatRule | null | undefined) =>
			r ? JSON.stringify([r.freq, r.interval, r.days, r.monthly]) : 'none';
		const was =
			display.rule !== undefined
				? display.rule
				: ruleFromRepeat(display.repeat, null, display.start.date);
		const reshaped = shown.repeat !== 'none' && shape(rule) !== shape(was);
		return reshaped || losesExceptions(display, { allDay, repeat: shown.repeat, start })
			? (shown.exceptions ?? 0)
			: 0;
	});

	/** What deleting touches: one date, the whole series, or an event that does not repeat. */
	const deleting = $derived<'one' | 'series' | 'event'>(
		oneOfMany && scope === 'one'
			? 'one'
			: shown && (shown.repeat !== 'none' || shown.ruleForeign)
				? 'series'
				: 'event'
	);
	const confirmText = $derived.by(() => {
		const name = shown?.title || title || m.device_untitled();
		if (deleting === 'one') {
			const day = new Intl.DateTimeFormat(getLocale(), {
				weekday: 'long',
				day: 'numeric',
				month: 'long'
			}).format(midnight(display?.start.date ?? startDate));
			return {
				title: m.calendar_delete_title_one(),
				text: m.calendar_delete_text_one({ title: name, day }),
				label: m.calendar_delete_one()
			};
		}
		return deleting === 'series'
			? {
					title: m.calendar_delete_title_series(),
					text: m.calendar_delete_text_series({ title: name }),
					label: m.calendar_delete()
				}
			: {
					title: m.calendar_delete_title_event(),
					text: m.calendar_delete_text_event({ title: name }),
					label: m.calendar_delete()
				};
	});
	const confirmExtra = $derived(
		deleting === 'series' && (shown?.exceptions ?? 0) > 0
			? m.calendar_delete_series_extra({ count: shown?.exceptions ?? 0 })
			: undefined
	);

	const tooLong = $derived(textBytes(description) > MAX_DESCRIPTION_BYTES);

	async function submit(event: SubmitEvent) {
		event.preventDefault();
		busy = true;
		let start: WallClock = { date: startDate, time: allDay ? '00:00' : startTime };
		let end: WallClock = { date: endDate, time: allDay ? '00:00' : endTime };
		// A series on UTC's clock whose time fields were not touched goes back exactly as it
		// came, on UTC; one whose time or repeat changed moves to the browser's clock (#135).
		const utcSeries =
			utcOff !== null && shownOff !== null && shown !== null && display !== null;
		const asRead = utcSeries && timeKey() === shownKey;
		if (asRead && shown) {
			start = shown.start;
			end = shown.end;
		}
		const storedRule = shown
			? shown.rule !== undefined
				? shown.rule
				: ruleFromRepeat(shown.repeat, shown.until, shown.start.date)
			: null;
		const shownRule = display
			? display.rule !== undefined
				? display.rule
				: ruleFromRepeat(display.repeat, display.until, display.start.date)
			: null;
		// Only its end changed (the end time or date, the last day or the count of the
		// repeat): no occurrence moves, so any series stays on UTC's clock, its
		// exceptions with it. On the browser's clock, a summer occurrence would move
		// by an hour the form never showed (#135).
		const endOnly =
			utcSeries &&
			!asRead &&
			!allDay &&
			!replaceRule &&
			start.date === display!.start.date &&
			start.time === display!.start.time &&
			repeatShape(rule) === repeatShape(shownRule);
		// A series whose days do not read on the browser's clock stays on UTC's when
		// only its time, date or end changes: the new values go back on UTC's clock,
		// its rule as the device wrote it. Its repeat made again, or its start moved
		// to the other side of midnight, it moves to the browser's clock (#135).
		const staysUTC =
			endOnly ||
			(utcSeries &&
				!asRead &&
				keepUTC &&
				shownOff !== null &&
				!allDay &&
				!replaceRule &&
				repeatShape(rule) === repeatShape(shownRule) &&
				dayShift(start, shownOff) === dayShift(display!.start, shownOff));
		// The times go back on UTC's clock in the season they were shown in.
		if (staysUTC && shownOff !== null) {
			start = shiftWall(start, -shownOff);
			end = shiftWall(end, -shownOff);
		}
		const moved = utcSeries && !asRead && !staysUTC;
		const sentRule =
			asRead && shown
				? storedRule
				: staysUTC && storedRule && rule && utcOff !== null
					? // The last day reads in the season of the first occurrence: so does its time.
						utcRuleBack(
							storedRule,
							shownRule?.until ?? null,
							rule,
							shiftWall(start, utcOff).time,
							utcOff
						)
					: rule;
		const fields = {
			// An event without a title on the device stays so until one is typed.
			...(untitled && title.trim() === '' ? {} : { title }),
			place,
			description,
			colour: colour === '' ? null : colour,
			allDay,
			tz: moved ? browserZone() : (shown?.tz ?? browserZone()),
			homeTz: browserZone()
		};
		try {
			if (target.kind === 'new') {
				try {
					localStorage.setItem(LAST_KEY, calendarId);
				} catch {
					// Storage is off: the next event starts on the default.
				}
				const made = await api.createEvent({
					...fields,
					...(calendarId ? { calendarId } : {}),
					start,
					end,
					...(rule ? { rule } : {})
				});
				if (linkTo) await api.linkEvent(made.id, linkTo.nodeId);
			} else if (oneOfMany && scope === 'one') {
				await api.updateEvent(
					target.id,
					{
						...fields,
						...(calendarId && calendarId !== shown?.calendarId ? { calendarId } : {}),
						start,
						end
					},
					shown?.occurrence
				);
			} else {
				if (oneOfMany && shown) {
					// "All" from one occurrence: the series moves by what it moved.
					const series = await api.getEvent(target.id);
					// On the browser's clock when the series moves there, both sides in the season
					// of the occurrence shown: the series takes the time the form shows.
					const first =
						moved && shownOff !== null
							? shiftWall(series.start, shownOff)
							: series.start;
					({ start, end } = moveSeries(first, (moved ? display : shown)!.start, {
						start,
						end
					}));
				}
				await api.updateEvent(target.id, {
					...fields,
					// A move to another calendar of the same owner: only when it changed.
					...(calendarId && calendarId !== shown?.calendarId ? { calendarId } : {}),
					start,
					end,
					// A rule only the device understands is left alone until replaced.
					...(foreign !== null && !replaceRule ? {} : ruleInput(sentRule, replaceRule))
				});
			}
			toast.success(
				linkTo && target.kind === 'new'
					? m.calendar_linkdialog_created({ name: linkTo.name })
					: m.calendar_saved()
			);
			open = false;
			onchanged();
		} catch (error) {
			toast.error(errorMessage(error) ?? m.calendar_save_failed());
		} finally {
			busy = false;
		}
	}

	async function remove() {
		if (target.kind !== 'edit') return;
		busy = true;
		try {
			await api.deleteEvent(
				target.id,
				oneOfMany && scope === 'one' ? shown?.occurrence : null
			);
			toast.success(m.calendar_deleted());
			open = false;
			onchanged();
		} catch (error) {
			toast.error(errorMessage(error) ?? m.calendar_delete_failed());
		} finally {
			busy = false;
		}
	}

	async function link(node: { id: string; name: string }) {
		if (target.kind !== 'edit') return;
		try {
			await api.linkEvent(target.id, node.id);
			toast.success(m.calendar_link_done({ name: node.name }));
		} catch (error) {
			toast.error(errorMessage(error) ?? m.calendar_link_failed());
			throw error;
		}
		await loadLinks(target.id);
	}

	async function unlink(item: EventLink) {
		if (target.kind !== 'edit') return;
		try {
			await api.unlinkEvent(target.id, item.linkId);
			links = links.filter((l) => l.linkId !== item.linkId);
		} catch {
			toast.error(m.calendar_link_failed());
		}
	}

	const stateText = (l: EventLink) =>
		l.state === 'trashed'
			? m.calendar_link_trashed()
			: l.state === 'gone'
				? m.calendar_link_gone()
				: m.calendar_link_unavailable();

	const keptLabel: Record<string, () => string> = {
		alarms: m.device_kept_alarms,
		attendees: m.device_kept_attendees,
		attachments: m.device_kept_attachments,
		other: m.device_kept_other
	};
	const keptText = (parts: string[]) => parts.map((p) => keptLabel[p]?.() ?? p).join(', ');
	const colourLabel: Record<Colour, () => string> = {
		teal: m.calendar_colour_teal,
		blue: m.calendar_colour_blue,
		green: m.calendar_colour_green,
		amber: m.calendar_colour_amber,
		red: m.calendar_colour_red,
		violet: m.calendar_colour_violet,
		grey: m.calendar_colour_grey
	};

	const field =
		'h-9 min-w-0 rounded-md border border-input bg-secondary px-2 text-sm text-foreground outline-none focus-visible:border-ring focus-visible:ring-[3px] focus-visible:ring-ring/40 disabled:opacity-50 pointer-coarse:h-11 pointer-coarse:text-base';
</script>

<Dialog.Root bind:open>
	<Dialog.Content
		onOpenAutoFocus={focusFirstControl}
		class="flex max-h-[90dvh] flex-col overflow-hidden sm:max-w-lg"
	>
		<form class="flex min-h-0 flex-1 flex-col gap-4" data-slot="event-dialog" onsubmit={submit}>
			<Dialog.Header>
				<Dialog.Title>{editing ? m.calendar_edit() : m.calendar_new()}</Dialog.Title>
				{#if oneOfMany}
					<Dialog.Description>{m.calendar_repeating_hint()}</Dialog.Description>
				{/if}
			</Dialog.Header>
			<!-- The fields scroll; the title above and the buttons below stay. -->
			<div
				class="-mx-5 -my-1 grid min-h-0 flex-1 content-start gap-4 overflow-y-auto px-5 py-1 sm:-mx-6 sm:px-6"
				data-slot="event-fields"
			>
				{#if phase === 'loading'}
					<p role="status" class="text-sm text-muted-foreground">
						{m.calendar_loading()}
					</p>
				{:else if phase === 'failed'}
					<p role="alert" class="text-sm text-destructive">{m.calendar_load_failed()}</p>
				{:else}
					{#if readOnly}
						<p
							class="rounded-md bg-muted p-3 text-sm text-muted-foreground"
							role="status"
							data-slot="event-read-only"
						>
							{m.calendars_read_only({ owner: ownerName })}
						</p>
					{/if}
					<fieldset disabled={readOnly} class="grid min-w-0 gap-4" data-slot="event-form">
						<label class="grid gap-1 text-sm font-medium" for="event-title">
							{m.calendar_field_title()}
							<Input
								id="event-title"
								maxlength={300}
								required={!untitled}
								readonly={truncated.includes('title')}
								placeholder={untitled ? m.device_untitled() : undefined}
								bind:value={title}
							/>
						</label>
						{#if choices.length > 0 || readOnly}
							<label class="grid gap-1 text-sm font-medium" for="event-calendar">
								{m.calendars_field()}
								<select
									id="event-calendar"
									class={field}
									bind:value={calendarId}
									data-slot="event-calendar"
								>
									{#if readOnly}
										{const own = $derived(
											calendars.find((c) => c.id === shown?.calendarId)
										)}
										<option value={shown?.calendarId}>
											{own
												? displayName(own, m.calendars_default_name())
												: ''}
										</option>
									{:else}
										{#each choices as c (c.id)}
											<option value={c.id}>
												{displayName(c, m.calendars_default_name())}{c.owner
													? ` · ${c.owner.name}`
													: ''}
											</option>
										{/each}
									{/if}
								</select>
							</label>
						{/if}
						<label class="flex items-center gap-2 text-sm font-medium">
							<input
								type="checkbox"
								class="size-4 accent-primary"
								bind:checked={allDay}
							/>
							{m.calendar_field_all_day()}
						</label>
						<div class="grid grid-cols-2 gap-2">
							<label class="grid gap-1 text-sm" for="event-start-date">
								{m.calendar_field_start()}
								<input
									id="event-start-date"
									aria-describedby={zoneNote ? 'event-zone-note' : undefined}
									type="date"
									min="1900-01-01"
									max="2999-12-31"
									required
									class={field}
									bind:value={startDate}
									onchange={() => {
										if (endDate < startDate) endDate = startDate;
									}}
								/>
							</label>
							<label class="grid gap-1 text-sm" for="event-start-time">
								<span class={allDay ? 'opacity-50' : ''}>
									{m.calendar_field_time()}
								</span>
								<input
									id="event-start-time"
									aria-describedby={zoneNote ? 'event-zone-note' : undefined}
									type="time"
									required={!allDay}
									disabled={allDay}
									class={field}
									bind:value={startTime}
								/>
							</label>
							<label class="grid gap-1 text-sm" for="event-end-date">
								{m.calendar_field_end()}
								<input
									id="event-end-date"
									aria-describedby={zoneNote ? 'event-zone-note' : undefined}
									type="date"
									min="1900-01-01"
									max="2999-12-31"
									required
									class={field}
									bind:value={endDate}
								/>
							</label>
							<label class="grid gap-1 text-sm" for="event-end-time">
								<span class={allDay ? 'opacity-50' : ''}>
									{m.calendar_field_time()}
								</span>
								<input
									id="event-end-time"
									aria-describedby={zoneNote ? 'event-zone-note' : undefined}
									type="time"
									required={!allDay}
									disabled={allDay}
									class={field}
									bind:value={endTime}
								/>
							</label>
						</div>
						{#if zoneNote}
							<p
								id="event-zone-note"
								class="-mt-2 text-xs text-muted-foreground"
								data-slot="event-zone"
							>
								{zoneNote}
							</p>
						{/if}
						<RepeatEditor
							bind:rule
							bind:replaceRule
							bind:invalid={repeatInvalid}
							start={startDate}
							{foreign}
							disabled={oneOfMany && scope === 'one'}
							idPrefix="event"
						/>
						<label class="grid gap-1 text-sm font-medium" for="event-place">
							{m.calendar_field_place()}
							<Input
								id="event-place"
								maxlength={300}
								readonly={truncated.includes('place')}
								bind:value={place}
							/>
						</label>
						<fieldset class="grid gap-1 text-sm">
							<legend class="mb-1 font-medium">{m.calendar_field_colour()}</legend>
							<div class="flex flex-wrap gap-2">
								<label
									class="grid h-8 cursor-pointer place-items-center rounded-full border px-2 text-xs ring-offset-2 ring-offset-background has-checked:ring-2 has-checked:ring-ring has-focus-visible:ring-2 has-focus-visible:ring-ring pointer-coarse:h-10"
								>
									<input
										type="radio"
										name="event-colour"
										value=""
										class="sr-only"
										bind:group={colour}
									/>
									{m.calendars_colour_calendar()}
								</label>
								{#each Object.entries(COLOURS) as [name, hex] (name)}
									<label
										class="grid size-8 cursor-pointer place-items-center rounded-full ring-offset-2 ring-offset-background has-checked:ring-2 has-checked:ring-ring has-focus-visible:ring-2 has-focus-visible:ring-ring pointer-coarse:size-10"
										style="background: {hex}"
										title={colourLabel[name as Colour]()}
									>
										<input
											type="radio"
											name="event-colour"
											value={name}
											class="sr-only"
											aria-label={colourLabel[name as Colour]()}
											bind:group={colour}
										/>
									</label>
								{/each}
							</div>
						</fieldset>
						<label class="grid gap-1 text-sm font-medium" for="event-description">
							{m.calendar_field_description()}
							<textarea
								id="event-description"
								rows="3"
								class="min-h-16 rounded-md border border-input bg-secondary px-2 py-1.5 text-sm outline-none focus-visible:border-ring focus-visible:ring-[3px] focus-visible:ring-ring/40 pointer-coarse:text-base"
								aria-invalid={tooLong}
								readonly={truncated.includes('description')}
								bind:value={description}></textarea>
							{#if tooLong}
								<span role="alert" class="text-xs text-destructive">
									{m.calendar_error_description_too_long()}
								</span>
							{/if}
						</label>
						{#if truncated.length > 0 || (shown?.kept?.length ?? 0) > 0 || shown?.zone === 'guessed' || shown?.zone === 'unknown' || shown?.floating}
							<div
								class="grid gap-1 text-xs text-muted-foreground"
								data-slot="device-notes"
							>
								{#if truncated.length > 0}
									<p>{m.device_truncated()}</p>
								{/if}
								{#if shown?.kept?.length}
									<p>{m.device_kept({ parts: keptText(shown.kept) })}</p>
								{/if}
								{#if shown?.zone === 'guessed'}
									<p>{m.device_zone_guessed()}</p>
								{:else if shown?.zone === 'unknown'}
									<p>{m.device_zone_unknown()}</p>
								{/if}
								{#if shown?.floating}
									<p>{m.device_floating()}</p>
								{/if}
							</div>
						{/if}
						{#if oneOfMany}
							<fieldset
								class="grid gap-1 rounded-md border p-3 text-sm"
								data-slot="scope"
							>
								<legend class="px-1 font-medium">{m.calendar_scope_label()}</legend>
								<label class="flex items-center gap-2">
									<input
										type="radio"
										name="event-scope"
										value="one"
										class="size-4 accent-primary"
										bind:group={scope}
									/>
									{m.calendar_scope_one()}
								</label>
								<label class="flex items-center gap-2">
									<input
										type="radio"
										name="event-scope"
										value="all"
										class="size-4 accent-primary"
										bind:group={scope}
									/>
									{m.calendar_scope_all()}
								</label>
							</fieldset>
						{/if}
						{#if lost > 0}
							<p
								role="status"
								class="flex items-start gap-2 rounded-md bg-warning-soft p-3 text-sm text-warning"
								data-slot="exceptions-warning"
							>
								<TriangleAlertIcon
									class="mt-0.5 size-4 shrink-0"
									aria-hidden="true"
								/>
								{m.calendar_exceptions_warning({ count: lost })}
							</p>
						{/if}
					</fieldset>
					{#if editing}
						<section class="grid gap-2" aria-label={m.calendar_links_heading()}>
							<div class="flex items-center gap-2">
								<h3 class="flex-1 text-sm font-semibold text-muted-foreground">
									{m.calendar_links_heading()}
								</h3>
								{#if ownerOnly}
									<Button
										type="button"
										variant="secondary"
										size="sm"
										onclick={() => (picking = true)}
									>
										<LinkIcon aria-hidden="true" />
										{m.calendar_links_add()}
									</Button>
								{/if}
							</div>
							{#if links.length === 0}
								<p class="text-sm text-muted-foreground">
									{m.calendar_links_none()}
								</p>
							{:else}
								<ul class="grid gap-1" data-slot="event-links">
									{#each links as l (l.linkId)}
										{const Icon = $derived(l.isDir ? FolderIcon : FileIcon)}
										<li
											class="flex items-center gap-2 rounded-md border px-2 py-1 text-sm"
										>
											<Icon
												class="size-4 shrink-0 text-muted-foreground"
												aria-hidden="true"
											/>
											{#if l.state === 'live'}
												<button
													type="button"
													class="min-w-0 flex-1 truncate text-start hover:underline"
													onclick={() => {
														open = false;
														files
															.open(l)
															.catch(() =>
																toast.error(
																	m.calendar_link_failed()
																)
															);
													}}
												>
													{l.name}
													<span class="text-muted-foreground">
														{l.path}
													</span>
												</button>
											{:else}
												<span
													class="min-w-0 flex-1 truncate text-muted-foreground"
												>
													{stateText(l)}
												</span>
											{/if}
											{#if ownerOnly}
												<Button
													type="button"
													variant="ghost"
													size="icon"
													aria-label={m.calendar_unlink({
														name: l.name ?? stateText(l)
													})}
													onclick={() => unlink(l)}
												>
													<XIcon aria-hidden="true" />
												</Button>
											{/if}
										</li>
									{/each}
								</ul>
							{/if}
						</section>
					{/if}
				{/if}
			</div>
			<Dialog.Footer class="shrink-0 gap-2 border-t pt-4" data-slot="event-actions">
				{#if editing && phase === 'ready' && !readOnly}
					<Button
						type="button"
						variant="ghost"
						class="text-destructive sm:me-auto"
						disabled={busy}
						onclick={() => (confirmOpen = true)}
					>
						<Trash2Icon aria-hidden="true" />
						{oneOfMany && scope === 'one'
							? m.calendar_delete_one()
							: m.calendar_delete()}
					</Button>
				{/if}
				<Dialog.Close type="button" class={buttonVariants({ variant: 'ghost' })}>
					{m.action_cancel()}
				</Dialog.Close>
				{#if !readOnly}
					<Button
						type="submit"
						disabled={busy ||
							phase !== 'ready' ||
							(title.trim() === '' && !untitled) ||
							tooLong ||
							ruleInvalid}
					>
						{editing ? m.action_save() : m.calendar_create()}
					</Button>
				{/if}
			</Dialog.Footer>
		</form>
	</Dialog.Content>
</Dialog.Root>

<ConfirmDialog
	bind:open={confirmOpen}
	title={confirmText.title}
	description={confirmText.text}
	confirmLabel={confirmText.label}
	extra={confirmExtra}
	onconfirm={remove}
/>

<LinkPicker bind:open={picking} api={files.api} onpick={link} />
