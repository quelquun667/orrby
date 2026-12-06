<script lang="ts">
	import { Input } from '#lib/components/ui/input/index.ts';
	import * as m from '#lib/paraglide/messages.js';
	import RepeatEditor from '../shared/RepeatEditor.svelte';
	import type { DeviceFields, RepeatRule } from '../shared/repeat.ts';
	import { getLocale } from '#lib/i18n/locale.ts';
	import { MAX_NOTE_BYTES, noteBytes, REPEATS } from './view.ts';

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
	const kept = $derived((device?.kept ?? []).map((p) => keptLabel[p]?.() ?? p).join(', '));

	// The server counts bytes: say so once the note nears the ceiling.
	const used = $derived(noteBytes(note));
	const over = $derived(used > MAX_NOTE_BYTES);

	const field =
		'h-9 rounded-md border border-input bg-secondary px-2 text-sm text-foreground outline-none focus-visible:border-ring focus-visible:ring-[3px] focus-visible:ring-ring/40 disabled:opacity-50 pointer-coarse:h-11 pointer-coarse:text-base';
</script>

<div class="grid gap-3">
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
			onchange={() => {
				if (!hasDate) {
					rule = null;
					replaceRule = false;
				}
			}}
		/>
		{m.reminders_field_has_date()}
	</label>
	<div class="grid grid-cols-2 gap-2">
		<label class="grid gap-1 text-sm" for="{idPrefix}-date">
			{m.reminders_field_date()}
			<input
				id="{idPrefix}-date"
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
				required={hasDate}
				bind:value={time}
			/>
		</label>
	</div>
	<RepeatEditor
		bind:rule
		bind:replaceRule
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
</div>
