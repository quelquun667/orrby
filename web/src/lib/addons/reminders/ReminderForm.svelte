<script lang="ts">
	import { Input } from '#lib/components/ui/input/index.ts';
	import * as m from '#lib/paraglide/messages.js';
	import RepeatEditor from '../shared/RepeatEditor.svelte';
	import type { DeviceFields, RepeatRule } from '../shared/repeat.ts';
	import { getLocale } from '#lib/i18n/locale.ts';
	import { displayName } from '../shared/collections.ts';
	import type { ReminderListInfo } from './types';
	import { MAX_NOTE_BYTES, noteBytes } from './view.ts';

	/*
	 * The fields of a reminder, shared by the "New reminder" dialog and the
	 * open reminder: title, note, date and time (or none), repeat. A repeat
	 * needs a date, so it is off while there is none. What the device wrote
	 * and Orrby only shows (`device`) is read-only: a title or a note cut
	 * short, a repeat Orrby does not understand.
	 */
	let {
		title = $bindable(''),
		note = $bindable(''),
		hasDate = $bindable(true),
		date = $bindable(''),
		time = $bindable('09:00'),
		rule = $bindable<RepeatRule | null>(null),
		replaceRule = $bindable(false),
		ruleInvalid = $bindable(false),
		listId = $bindable(''),
		listChoices = [],
		readOnly = false,
		zoneNote = null,
		device = null,
		idPrefix
	}: {
		title: string;
		note: string;
		hasDate: boolean;
		date: string;
		time: string;
		rule: RepeatRule | null;
		replaceRule?: boolean;
		/** Out: the repeat editor holds a refused rule. */
		ruleInvalid?: boolean;
		/** The list the reminder is in (1.9.0). */
		listId?: string;
		/** The lists it may be put in; none: no choice is shown. */
		listChoices?: ReminderListInfo[];
		/** A reminder of a list shared to read: every field is read-only. */
		readOnly?: boolean;
		/** The zone of the date, said under the fields when it is not the browser's. */
		zoneNote?: string | null;
		/** What the server says of the reminder's origin (an open reminder only). */
		device?: DeviceFields | null;
		/** Makes the ids of the fields unique on the page. */
		idPrefix: string;
	} = $props();

	const truncated = $derived(device?.truncated ?? []);
	const untitled = $derived(device?.untitled === true);
	const keptLabel: Record<string, () => string> = {
		alarms: m.device_kept_alarms,
		attendees: m.device_kept_attendees,
		attachments: m.device_kept_attachments,
		other: m.device_kept_other
	};
	/** A rule only the device understands needs its date: it stays until the rule is replaced. */
	const dateLocked = $derived(device?.ruleForeign != null && !replaceRule);
	const kept = $derived((device?.kept ?? []).map((p) => keptLabel[p]?.() ?? p).join(', '));

	// The server counts bytes: say so once the note nears the ceiling.
	const used = $derived(noteBytes(note));
	const over = $derived(used > MAX_NOTE_BYTES);

	const field =
		'h-9 rounded-md border border-input bg-secondary px-2 text-sm text-foreground outline-none focus-visible:border-ring focus-visible:ring-[3px] focus-visible:ring-ring/40 disabled:opacity-50 pointer-coarse:h-11 pointer-coarse:text-base';
</script>

<fieldset disabled={readOnly} class="m-0 grid min-w-0 gap-3 border-0 p-0">
	<label class="grid gap-1 text-sm font-medium" for="{idPrefix}-title">
		{m.reminders_field_title()}
		<Input
			id="{idPrefix}-title"
			maxlength={300}
			required={!untitled}
			readonly={truncated.includes('title')}
			placeholder={untitled ? m.device_untitled() : undefined}
			bind:value={title}
		/>
	</label>
	{#if listChoices.length > 0}
		<label class="grid gap-1 text-sm font-medium" for="{idPrefix}-list">
			{m.lists_field()}
			<select
				id="{idPrefix}-list"
				class="h-9 min-w-0 rounded-md border border-input bg-secondary px-2 text-sm text-foreground outline-none focus-visible:border-ring focus-visible:ring-[3px] focus-visible:ring-ring/40 disabled:opacity-50 pointer-coarse:h-11 pointer-coarse:text-base"
				bind:value={listId}
				data-slot="reminder-list"
			>
				{#each listChoices as l (l.id)}
					<option value={l.id}>
						{displayName(l, m.lists_default_name())}{l.owner
							? ` · ${l.owner.name}`
							: ''}
					</option>
				{/each}
			</select>
		</label>
	{/if}
	<label class="grid gap-1 text-sm font-medium" for="{idPrefix}-note">
		{m.reminders_field_note()}
		<textarea
			id="{idPrefix}-note"
			rows="3"
			class="min-h-16 rounded-md border border-input bg-secondary px-2 py-1.5 text-sm outline-none focus-visible:border-ring focus-visible:ring-[3px] focus-visible:ring-ring/40 pointer-coarse:text-base"
			aria-invalid={over}
			readonly={truncated.includes('description')}
			bind:value={note}></textarea>
		{#if used > MAX_NOTE_BYTES * 0.8}
			<span
				class={over ? 'text-xs text-destructive' : 'text-xs text-muted-foreground'}
				role={over ? 'alert' : undefined}
			>
				{m.reminders_note_size({ used: used.toLocaleString(getLocale()) })}
			</span>
		{/if}
	</label>
	<label class="flex items-center gap-2 text-sm font-medium">
		<input
			type="checkbox"
			class="size-4 accent-primary"
			bind:checked={hasDate}
			disabled={dateLocked}
			aria-describedby={dateLocked ? `${idPrefix}-date-locked` : undefined}
			onchange={() => {
				if (!hasDate) {
					rule = null;
					replaceRule = false;
				}
			}}
		/>
		{m.reminders_field_has_date()}
	</label>
	{#if dateLocked}
		<p id="{idPrefix}-date-locked" class="-mt-2 text-xs text-muted-foreground">
			{m.reminders_has_date_locked()}
		</p>
	{/if}
	<div class="grid grid-cols-2 gap-2">
		<label class="grid gap-1 text-sm" for="{idPrefix}-date">
			{m.reminders_field_date()}
			<input
				id="{idPrefix}-date"
				aria-describedby={zoneNote && hasDate ? `${idPrefix}-zone` : undefined}
				type="date"
				min="1900-01-01"
				max="2999-12-31"
				class={field}
				disabled={!hasDate}
				required={hasDate}
				bind:value={date}
			/>
		</label>
		<label class="grid gap-1 text-sm" for="{idPrefix}-time">
			{m.reminders_field_time()}
			<input
				id="{idPrefix}-time"
				type="time"
				class={field}
				disabled={!hasDate}
				aria-describedby={[
					hasDate && time === '' ? `${idPrefix}-no-time` : '',
					zoneNote && hasDate ? `${idPrefix}-zone` : ''
				]
					.filter(Boolean)
					.join(' ') || undefined}
				bind:value={time}
			/>
		</label>
	</div>
	{#if hasDate && time === ''}
		<p
			id="{idPrefix}-no-time"
			class="-mt-2 text-xs text-muted-foreground"
			data-slot="reminder-no-time"
		>
			{m.reminders_no_time()}
		</p>
	{/if}
	{#if zoneNote && hasDate}
		<p
			id="{idPrefix}-zone"
			class="-mt-2 text-xs text-muted-foreground"
			data-slot="reminder-zone"
		>
			{zoneNote}
		</p>
	{/if}
	<RepeatEditor
		bind:rule
		bind:replaceRule
		bind:invalid={ruleInvalid}
		start={date}
		foreign={device?.ruleForeign ?? null}
		disabled={!hasDate}
		{idPrefix}
	/>
	{#if truncated.length > 0 || kept !== '' || device?.zone === 'guessed' || device?.zone === 'unknown' || device?.floating}
		<div class="grid gap-1 text-xs text-muted-foreground" data-slot="device-notes">
			{#if truncated.length > 0}
				<p>{m.device_truncated()}</p>
			{/if}
			{#if kept !== ''}
				<p>{m.device_kept({ parts: kept })}</p>
			{/if}
			{#if device?.zone === 'guessed'}
				<p>{m.device_zone_guessed()}</p>
			{:else if device?.zone === 'unknown'}
				<p>{m.device_zone_unknown()}</p>
			{/if}
			{#if device?.floating}
				<p>{m.device_floating()}</p>
			{/if}
		</div>
	{/if}
</fieldset>
