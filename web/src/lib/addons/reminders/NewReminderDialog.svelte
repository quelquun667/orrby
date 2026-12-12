<script lang="ts">
	import { toast } from 'svelte-sonner';
	import { Button, buttonVariants } from '#lib/components/ui/button/index.ts';
	import * as Dialog from '#lib/components/ui/dialog/index.ts';
	import { focusFirstControl } from '#lib/components/ui/dialog/focus.ts';
	import * as m from '#lib/paraglide/messages.js';
	import { errorMessage } from './errors.ts';
	import ReminderForm from './ReminderForm.svelte';
	import { checkRule, ruleInput, type RepeatRule } from '../shared/repeat.ts';
	import { defaultOf, writable } from '../shared/collections.ts';
	import type { Reminder, ReminderListInfo, RemindersApi } from './types';
	import { browserZone, defaultDue, MAX_NOTE_BYTES, noteBytes } from './view.ts';

	/*
	 * "New reminder": a title, a note, tomorrow at 9:00 unless changed, and a
	 * repeat. The focus starts on the title, Tab stays in the dialog, and it
	 * goes back to the button that opened it when the dialog closes.
	 */
	let {
		open = $bindable(false),
		api,
		now = () => new Date(),
		lists = [],
		preferredList = null,
		oncreated
	}: {
		open: boolean;
		api: RemindersApi;
		now?: () => Date;
		/** The lists the person sees (1.9.0). */
		lists?: ReminderListInfo[];
		/** The list the screen is on, taken as the default when the person may add to it. */
		preferredList?: string | null;
		oncreated: (reminder: Reminder) => void;
	} = $props();

	let title = $state('');
	let note = $state('');
	let hasDate = $state(true);
	let date = $state('');
	let time = $state('09:00');
	let rule = $state<RepeatRule | null>(null);
	let replaceRule = $state(false);
	let ruleInvalid = $state(false);
	let busy = $state(false);
	let listId = $state('');
	const choices = $derived(writable(lists));

	// A fresh form each time the dialog opens.
	$effect(() => {
		if (!open) return;
		const due = defaultDue(now());
		title = '';
		note = '';
		hasDate = true;
		date = due.date;
		time = due.time ?? '';
		rule = null;
		replaceRule = false;
		const may = writable(lists);
		listId =
			may.find((l) => l.id === preferredList)?.id ?? defaultOf(may)?.id ?? may[0]?.id ?? '';
	});

	async function submit(event: SubmitEvent) {
		event.preventDefault();
		busy = true;
		try {
			const created = await api.createReminder({
				title,
				note,
				due: hasDate ? { date, time: time || null, tz: browserZone() } : null,
				homeTz: browserZone(),
				...(listId ? { listId } : {}),
				...(hasDate && rule ? ruleInput(rule, false) : {})
			});
			open = false;
			oncreated(created);
		} catch (error) {
			toast.error(errorMessage(error) ?? m.reminders_create_failed());
		} finally {
			busy = false;
		}
	}
</script>

<Dialog.Root bind:open>
	<Dialog.Content onOpenAutoFocus={focusFirstControl}>
		<form class="grid gap-4" data-slot="new-reminder" onsubmit={submit}>
			<Dialog.Header>
				<Dialog.Title>{m.reminders_new()}</Dialog.Title>
			</Dialog.Header>
			<ReminderForm
				bind:title
				bind:note
				bind:hasDate
				bind:date
				bind:time
				bind:rule
				bind:replaceRule
				bind:ruleInvalid
				bind:listId
				listChoices={choices}
				idPrefix="new"
			/>
			<Dialog.Footer>
				<Dialog.Close type="button" class={buttonVariants({ variant: 'ghost' })}>
					{m.action_cancel()}
				</Dialog.Close>
				<Button
					type="submit"
					disabled={busy ||
						title.trim() === '' ||
						noteBytes(note) > MAX_NOTE_BYTES ||
						(hasDate &&
							rule !== null &&
							(ruleInvalid || Object.keys(checkRule(rule, date)).length > 0))}
				>
					{m.reminders_create()}
				</Button>
			</Dialog.Footer>
		</form>
	</Dialog.Content>
</Dialog.Root>
