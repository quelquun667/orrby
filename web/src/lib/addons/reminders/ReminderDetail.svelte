<script lang="ts">
	import ArrowLeftIcon from '@lucide/svelte/icons/arrow-left';
	import FileIcon from '@lucide/svelte/icons/file';
	import FolderIcon from '@lucide/svelte/icons/folder';
	import LinkIcon from '@lucide/svelte/icons/link';
	import Trash2Icon from '@lucide/svelte/icons/trash-2';
	import XIcon from '@lucide/svelte/icons/x';
	import { onMount } from 'svelte';
	import { toast } from 'svelte-sonner';
	import { Button } from '#lib/components/ui/button/index.ts';
	import * as m from '#lib/paraglide/messages.js';
	import LinkPicker from '../shared/LinkPicker.svelte';
	import {
		convertible,
		dayShift,
		isUTCSeries,
		isUTCZone,
		localRule,
		repeatShape,
		shiftWall,
		utcRuleBack,
		viewKey,
		viewOffset
	} from '../shared/utc-series.ts';
	import { otherZoneNote, utcSeriesNote } from '../shared/zone.ts';
	import { errorMessage } from './errors.ts';
	import type { RemindersFiles } from './files-port.ts';
	import ReminderForm from './ReminderForm.svelte';
	import { checkRule, ruleFromRepeat, ruleInput, type RepeatRule } from '../shared/repeat.ts';
	import { writable } from '../shared/collections.ts';
	import type { Reminder, ReminderLink, ReminderListInfo, RemindersApi } from './types';
	import { browserZone, defaultDue, MAX_NOTE_BYTES, noteBytes } from './view.ts';

	/*
	 * The open reminder: its fields with "Save", "Mark done" (a repeating one
	 * moves to its next time), "Delete", and the files and folders it is
	 * linked to, with "Link to a file or folder".
	 */
	let {
		id,
		api,
		files,
		now = () => new Date(),
		lists = [],
		onchanged,
		onclose
	}: {
		id: string;
		api: RemindersApi;
		files: RemindersFiles;
		now?: () => Date;
		/** The lists the person sees (1.9.0). */
		lists?: ReminderListInfo[];
		/** The reminder changed (null: deleted); the list reads itself again. */
		onchanged: (reminder: Reminder | null) => void;
		onclose: () => void;
	} = $props();

	let phase = $state<'loading' | 'ready' | 'failed'>('loading');
	let current = $state.raw<Reminder | null>(null);
	let title = $state('');
	let note = $state('');
	let hasDate = $state(false);
	let date = $state('');
	let time = $state('09:00');
	let rule = $state<RepeatRule | null>(null);
	let replaceRule = $state(false);
	let ruleInvalid = $state(false);
	let listId = $state('');
	/** The offset of the browser's clock from UTC for a series a device wrote on UTC's clock (#135); null: it is not one. */
	let utcOff = $state<number | null>(null);
	/** Such a series whose days do not read exactly on the browser's clock: it stays on UTC's unless its repeat is made again. */
	let keepUTC = $state(false);
	/** The repeat as it was shown. */
	let shownRule: RepeatRule | null = null;
	/** The date, time and repeat as they were shown, to tell whether one changed. */
	let shownKey = '';
	/** A reminder of a list shared to read: nothing in it changes. */
	const readOnly = $derived(current?.level === 'read');
	const ownerOnly = $derived(current?.level === 'owner');
	const listOf = $derived(lists.find((l) => l.id === current?.listId));
	/** The lists it may move to: where the person may add, of the same owner. */
	const choices = $derived.by(() => {
		const owner = listOf?.owner?.id ?? null;
		return writable(lists).filter((l) => (l.owner?.id ?? null) === owner);
	});
	/**
	 * The date keeps the zone it was written in until it changes: say it when
	 * it is not the browser's. A date alone has no hour to place in a zone.
	 */
	const zoneNote = $derived(
		utcOff !== null
			? utcSeriesNote(readOnly || keepUTC)
			: current?.due &&
				  time !== '' &&
				  date === current.due.date &&
				  (time || null) === current.due.time
				? otherZoneNote(current.due.tz, browserZone())
				: null
	);
	const timeKey = () => viewKey({ allDay: hasDate, start: `${date} ${time}`, rule });
	let busy = $state(false);
	let links = $state.raw<ReminderLink[]>([]);
	let picking = $state(false);

	function show(r: Reminder) {
		current = r;
		listId = r.listId;
		title = r.title;
		note = r.note ?? '';
		hasDate = r.due !== null;
		const due = r.due ?? defaultDue(now());
		// A series on UTC's clock reads on the browser's (#135); the moment shown is the next one.
		const first =
			due.time !== null && r.due !== null ? { date: due.date, time: due.time } : null;
		utcOff =
			first &&
			isUTCSeries(r.due?.tz, r.repeat !== 'none' || !!r.ruleForeign) &&
			!isUTCZone(browserZone())
				? viewOffset(browserZone(), first)
				: null;
		const local = first && utcOff !== null ? shiftWall(first, utcOff) : null;
		date = local?.date ?? due.date;
		time = local?.time ?? due.time ?? '';
		rule =
			r.rule !== undefined
				? r.rule && first && utcOff !== null
					? localRule(r.rule, first, utcOff)
					: r.rule
				: ruleFromRepeat(r.repeat, null, date);
		keepUTC =
			first !== null &&
			utcOff !== null &&
			!convertible(
				r.rule?.freq ?? (r.repeat === 'none' ? null : r.repeat),
				!!r.ruleForeign,
				first,
				utcOff
			);
		shownRule = rule;
		replaceRule = false;
		shownKey = timeKey();
	}

	async function loadLinks() {
		try {
			links = (await api.reminderLinks(id)).links;
		} catch {
			links = [];
		}
	}

	onMount(async () => {
		try {
			show(await api.getReminder(id));
			phase = 'ready';
		} catch {
			phase = 'failed';
			return;
		}
		await loadLinks();
	});

	async function write(input: Parameters<RemindersApi['updateReminder']>[1], done?: string) {
		busy = true;
		try {
			const r = await api.updateReminder(id, input);
			show(r);
			onchanged(r);
			toast.success(done ?? m.reminders_saved());
		} catch (error) {
			toast.error(errorMessage(error) ?? m.reminders_save_failed());
		} finally {
			busy = false;
		}
	}

	function save(event: SubmitEvent) {
		event.preventDefault();
		// A series on UTC's clock whose date, time and repeat were not touched goes back as it
		// came, on UTC; if one changed it moves to the browser's clock (#135).
		const asRead = utcOff !== null && !replaceRule && timeKey() === shownKey;
		// A series whose days do not read on the browser's clock stays on UTC's when only
		// its date, time or end changes; its repeat made again, or its time moved to the
		// other side of midnight, it moves to the browser's clock (#135).
		const shownDue =
			utcOff !== null && current?.due?.time
				? shiftWall({ date: current.due.date, time: current.due.time }, utcOff)
				: null;
		// Only the end of its repeat changed (its last day or its count): no
		// occurrence moves, so any series stays on UTC's clock. On the browser's
		// clock, a summer occurrence would move by an hour the form never showed (#135).
		const endOnly =
			shownDue !== null &&
			!asRead &&
			hasDate &&
			!replaceRule &&
			date === shownDue.date &&
			time === shownDue.time &&
			repeatShape(rule) === repeatShape(shownRule);
		const staysUTC =
			endOnly ||
			(utcOff !== null &&
				!asRead &&
				keepUTC &&
				hasDate &&
				time !== '' &&
				!replaceRule &&
				repeatShape(rule) === repeatShape(shownRule) &&
				dayShift({ date, time }, utcOff) ===
					dayShift(
						shiftWall(current?.due as { date: string; time: string }, utcOff),
						utcOff
					));
		const back = staysUTC && utcOff !== null ? shiftWall({ date, time }, -utcOff) : null;
		// An empty time is a date without a time (time null).
		const due =
			asRead && current?.due
				? { ...current.due }
				: back
					? { ...back, tz: 'UTC' }
					: hasDate
						? { date, time: time || null, tz: current?.due?.tz ?? browserZone() }
						: null;
		// The zone of the reminder is kept unless the date changes: then it is the browser's.
		if (
			due &&
			!asRead &&
			!back &&
			(utcOff !== null || due.date !== current?.due?.date || due.time !== current?.due?.time)
		) {
			due.tz = browserZone();
		}
		// A rule only the device understands is left alone until replaced.
		const ruleFields =
			current?.ruleForeign != null && !replaceRule
				? {}
				: back && current?.rule && rule && utcOff !== null
					? ruleInput(
							utcRuleBack(current.rule, shownRule?.until ?? null, rule, time, utcOff),
							false
						)
					: asRead && current
						? ruleInput(
								current.rule !== undefined
									? current.rule
									: ruleFromRepeat(
											current.repeat,
											null,
											current.due?.date ?? date
										),
								false
							)
						: ruleInput(hasDate ? rule : null, replaceRule);
		// A reminder without a title on the device stays so until one is typed.
		const titleField = current?.untitled === true && title.trim() === '' ? {} : { title };
		const move = listId && listId !== current?.listId ? { listId } : {};
		void write({ ...titleField, note, due, homeTz: browserZone(), ...ruleFields, ...move });
	}

	async function remove() {
		busy = true;
		try {
			await api.deleteReminder(id);
			toast.success(m.reminders_deleted());
			onchanged(null);
			onclose();
		} catch {
			toast.error(m.reminders_delete_failed());
		} finally {
			busy = false;
		}
	}

	async function link(node: { id: string; name: string; isDir: boolean }) {
		try {
			await api.linkReminder(id, node.id);
		} catch (error) {
			toast.error(errorMessage(error) ?? m.reminders_link_failed());
			throw error;
		}
		toast.success(m.reminders_link_done({ name: node.name }));
		await loadLinks();
	}

	async function unlink(item: ReminderLink) {
		try {
			await api.unlinkReminder(id, item.linkId);
			links = links.filter((l) => l.linkId !== item.linkId);
		} catch {
			toast.error(m.reminders_link_failed());
		}
	}

	const stateText = (l: ReminderLink) =>
		l.state === 'trashed'
			? m.reminders_link_trashed()
			: l.state === 'gone'
				? m.reminders_link_gone()
				: m.reminders_link_unavailable();
</script>

<div class="flex h-full min-h-0 flex-col" data-slot="reminder-detail">
	<div class="flex items-center gap-2 border-b px-4 py-2">
		<Button
			variant="ghost"
			size="icon"
			class="md:hidden"
			aria-label={m.reminders_back()}
			onclick={onclose}
		>
			<ArrowLeftIcon aria-hidden="true" />
		</Button>
		<h2 class="min-w-0 flex-1 truncate font-semibold">{current?.title ?? ''}</h2>
		{#if current && !readOnly}
			<Button
				variant="secondary"
				size="sm"
				disabled={busy}
				onclick={() =>
					write(
						{ done: !current!.done },
						current!.done
							? m.reminders_saved()
							: m.reminders_done_toast({ title: current!.title })
					)}
			>
				{current.done ? m.reminders_mark_todo_short() : m.reminders_mark_done_short()}
			</Button>
			<Button
				variant="ghost"
				size="icon"
				disabled={busy}
				aria-label={m.reminders_delete()}
				onclick={remove}
			>
				<Trash2Icon aria-hidden="true" />
			</Button>
		{/if}
	</div>

	<div class="min-h-0 flex-1 overflow-y-auto p-4">
		{#if phase === 'loading'}
			<p role="status" class="text-sm text-muted-foreground">{m.reminders_loading()}</p>
		{:else if phase === 'failed'}
			<p role="alert" class="text-sm text-destructive">{m.reminders_load_failed()}</p>
		{:else}
			{#if readOnly}
				<p
					class="mb-4 max-w-xl rounded-md bg-muted p-3 text-sm text-muted-foreground"
					role="status"
					data-slot="reminder-read-only"
				>
					{m.lists_read_only({ owner: listOf?.owner?.name ?? '' })}
				</p>
			{/if}
			<form class="grid max-w-xl gap-4" onsubmit={save}>
				<ReminderForm
					bind:listId
					listChoices={choices}
					{readOnly}
					bind:title
					bind:note
					bind:hasDate
					bind:date
					bind:time
					bind:rule
					bind:replaceRule
					bind:ruleInvalid
					{zoneNote}
					device={current}
					idPrefix="edit"
				/>
				{#if !readOnly}
					<div>
						<Button
							type="submit"
							disabled={busy ||
								(title.trim() === '' && current?.untitled !== true) ||
								noteBytes(note) > MAX_NOTE_BYTES ||
								(hasDate &&
									rule !== null &&
									(ruleInvalid || Object.keys(checkRule(rule, date)).length > 0))}
						>
							{m.action_save()}
						</Button>
					</div>
				{/if}
			</form>

			<section class="mt-6 grid max-w-xl gap-2" aria-label={m.reminders_links_heading()}>
				<div class="flex items-center gap-2">
					<h3 class="flex-1 text-sm font-semibold text-muted-foreground">
						{m.reminders_links_heading()}
					</h3>
					{#if ownerOnly}
						<Button variant="secondary" size="sm" onclick={() => (picking = true)}>
							<LinkIcon aria-hidden="true" />
							{m.reminders_links_add()}
						</Button>
					{/if}
				</div>
				{#if links.length === 0}
					<p class="text-sm text-muted-foreground">{m.reminders_links_none()}</p>
				{:else}
					<ul class="grid gap-1" data-slot="reminder-links">
						{#each links as l (l.linkId)}
							{const Icon = $derived(l.isDir ? FolderIcon : FileIcon)}
							<li
								class="flex items-center gap-2 rounded-md border px-2 py-1.5 text-sm"
							>
								<Icon
									class="size-4 shrink-0 text-muted-foreground"
									aria-hidden="true"
								/>
								{#if l.state === 'live'}
									<button
										type="button"
										class="min-w-0 flex-1 truncate text-start hover:underline"
										onclick={() =>
											files
												.open(l)
												.catch(() =>
													toast.error(m.reminders_link_failed())
												)}
									>
										{l.name}
										<span class="text-muted-foreground">{l.path}</span>
									</button>
								{:else}
									<span class="min-w-0 flex-1 truncate">
										{#if l.state === 'trashed'}{l.name} ·{/if}
										<span class="text-muted-foreground">{stateText(l)}</span>
									</span>
								{/if}
								{#if ownerOnly}
									<Button
										variant="ghost"
										size="icon"
										aria-label={m.reminders_unlink({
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
	</div>
</div>

<LinkPicker bind:open={picking} api={files.api} onpick={link} />
