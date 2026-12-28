<script lang="ts">
	import { tick } from 'svelte';
	import { toast } from 'svelte-sonner';
	import { api, ApiError } from '#lib/api/index.ts';
	import { isCancelled } from '#lib/api/client.ts';
	import type { AdminSettings } from '#lib/api/types.ts';
	import {
		browserZone,
		FOLLOW_MACHINE,
		formatNextBackup,
		formatZoneOf,
		machineText,
		zoneNotice,
		zoneOfChoice
	} from '#lib/admin/serverzone.ts';
	import ServerZoneSelect, {
		type ZoneChoice
	} from '#lib/components/admin/ServerZoneSelect.svelte';
	import { Button, buttonVariants } from '#lib/components/ui/button/index.ts';
	import * as Dialog from '#lib/components/ui/dialog/index.ts';
	import { Skeleton } from '#lib/components/ui/skeleton/index.ts';
	import type { PendingGroup } from '#lib/forms/pending-group.svelte.ts';
	import ServerZoneNotice from '#lib/components/admin/ServerZoneNotice.svelte';
	import { pending } from '#lib/forms/pending.svelte.ts';
	import { zonePhrase } from '#lib/admin/serverzone-phrase.ts';
	import { getLocale } from '#lib/i18n/locale.ts';
	import * as m from '#lib/paraglide/messages.js';
	import { page } from '$app/state';

	/*
	 * Administration > About, "Server time" (1.15, #168): the time zone the
	 * server writes its logs in and runs the automatic backup in. A draft until
	 * "Save", like the other settings (owner's decision, 2026-11-15). Calendar and
	 * Reminders do not read it: each person keeps the time of their own browser.
	 * When the zone changes and an automatic backup is set, a window says first
	 * that "02:00" stays "02:00" in the new zone, and when the next one runs
	 * (owner's decision, 2026-12-27). A notice offers the browser's zone when the
	 * server is at another time; it changes nothing by itself.
	 */
	let { group, onexpired }: { group?: PendingGroup; onexpired: () => void | Promise<void> } =
		$props();

	let settings = $state.raw<AdminSettings | null>(null);
	let draft = $state(FOLLOW_MACHINE);
	let failed = $state(false);
	/** "Keep the current time" was clicked: a choice to save, with the value in effect. */
	let keep = $state(false);
	const browser = browserZone();
	const locale = getLocale();

	/** `?use=` is read once, at the first reading: not again after "Save". */
	let useRead = false;

	function load(next: AdminSettings) {
		settings = next;
		keep = false;
		draft = next.timeZone ?? FOLLOW_MACHINE;
		if (useRead) return;
		useRead = true;
		// The notice of the Backup page leads here with its choice made, not saved.
		// Once a zone has been chosen the notice is gone: an old link changes nothing.
		const asked = page.url.searchParams.get('use');
		if (asked && next.timeZoneChosen !== true && next.timeZones?.includes(asked)) draft = asked;
	}

	/** Reads the settings; after "Retry" the focus goes to the field once it shows. */
	function read(retried: boolean) {
		api.adminSettings().then(
			(next) => {
				load(next);
				if (retried) focusField();
			},
			(error: unknown) => {
				if (error instanceof ApiError && error.status === 401) void onexpired();
				else failed = true;
			}
		);
	}

	function retry() {
		failed = false;
		read(true);
	}

	$effect(() => read(false));

	/** A server before 1.15 sends nothing: the section is not shown. */
	const available = $derived(
		settings?.timeZone !== undefined && settings.timeZoneMachine !== undefined
	);
	const count = $derived(settings && available && (draft !== settings.timeZone || keep) ? 1 : 0);

	/** Another choice in the field replaces "keep" (`ServerZoneSelect` `onchoose`; `load` and `discard` reset it too). */
	function keepCurrent() {
		if (!settings) return;
		draft = settings.timeZone ?? FOLLOW_MACHINE;
		keep = true;
	}

	const choices = $derived.by((): ZoneChoice[] => {
		if (!settings?.timeZoneMachine) return [];
		return [
			{
				value: FOLLOW_MACHINE,
				label: m.serverzone_machine({
					zone: machineText(settings.timeZoneMachine, browser)
				}),
				// Typing "paris" must find Europe/Paris, not "Like the machine (Europe/Paris)".
				search: m.serverzone_machine({ zone: '' })
			},
			...(settings.timeZones ?? []).map((name) => ({ value: name, label: name }))
		];
	});

	const notice = $derived(settings ? zoneNotice(settings, browser, Date.now()) : null);

	// The confirmation: opened by "Save", answered by one of its two buttons.
	let dialogOpen = $state(false);
	let dialogTime = $state('');
	let dialogZone = $state('');
	let dialogNext = $state('');
	let answer: ((ok: boolean) => void) | null = null;

	function ask(): Promise<boolean> {
		return new Promise((resolve) => {
			answer = resolve;
			dialogOpen = true;
			pending.askingPerson = true;
		});
	}

	function settle(ok: boolean) {
		const resolve = answer;
		answer = null;
		dialogOpen = false;
		pending.askingPerson = false;
		confirmed = ok;
		resolve?.(ok);
	}

	/** The window was left some other way than the buttons (Escape, a click outside): "Cancel". */
	function onOpenChange(open: boolean) {
		if (!open && answer) settle(false);
	}

	/**
	 * "Save" disappears from the bar once the setting is saved, and the focus with
	 * it: when the window closes on "Save", the focus goes to the field instead.
	 * On "Cancel" it goes back to where it was.
	 */
	let confirmed = false;
	function closeFocus(event: Event) {
		if (!confirmed) return;
		confirmed = false;
		event.preventDefault();
		if (pending.saving) focusAfterSave = true;
		else focusField();
	}
	function focusField() {
		void tick().then(() =>
			document.getElementById('server-time-field')?.focus({ preventScroll: true })
		);
	}
	/** The window opens on its first control, "Cancel", the safe answer. */
	function openFocus(event: Event) {
		const cancel = document.querySelector<HTMLElement>('[data-server-time-cancel]');
		if (!cancel) return;
		event.preventDefault();
		cancel.focus();
	}
	// The field is disabled while the save runs: the focus waits for its end.
	let focusAfterSave = false;
	$effect(() => {
		// Read first: the effect must follow `saving` even while nothing waits.
		const saving = pending.saving;
		if (!focusAfterSave || saving) return;
		focusAfterSave = false;
		focusField();
	});

	async function save() {
		if (!settings || !available || (draft === settings.timeZone && !keep)) return;
		// Keeping the current time saves the choice, not a change: no window,
		// and the notice goes with it, so the focus goes to the field.
		if (draft === settings.timeZone) focusAfterSave = true;
		else {
			// What the automatic backup would do in the new zone, asked of the server (nothing is saved).
			try {
				const backup = await api.serverBackup.state({ zone: draft });
				if (backup.schedule.enabled) {
					const zone = zoneOfChoice(draft, settings.timeZoneMachine!, browser);
					dialogTime = backup.schedule.time;
					dialogZone = zonePhrase(zone.text);
					dialogNext = backup.schedule.next_at
						? formatNextBackup(backup.schedule.next_at, formatZoneOf(zone), locale)
						: '';
					if (!(await ask())) return;
				}
			} catch (error) {
				if (isCancelled(error)) return;
				if (error instanceof ApiError && error.status === 401) await onexpired();
				else toast.error(m.serverzone_preview_failed());
				throw error;
			}
		}
		try {
			load({ ...settings, ...(await api.updateAdminSettings({ timeZone: draft })) });
			toast.success(m.serverzone_saved());
		} catch (error) {
			if (isCancelled(error)) return;
			if (error instanceof ApiError && error.status === 401) await onexpired();
			else toast.error(m.serverzone_save_failed());
			throw error;
		}
	}

	function discard() {
		keep = false;
		if (settings) draft = settings.timeZone ?? FOLLOW_MACHINE;
	}

	$effect(() => {
		const source = {
			get count() {
				return count;
			},
			save,
			discard
		};
		return group ? group.add(source) : pending.register(source);
	});
</script>

<div id="server-time" class="mt-8 scroll-mt-4">
	{#if failed}
		<div class="flex flex-wrap items-center gap-3">
			<p role="alert" class="text-sm text-destructive">{m.serverzone_load_failed()}</p>
			<Button variant="secondary" size="sm" onclick={retry} data-server-time-retry>
				{m.action_retry()}
			</Button>
		</div>
	{:else if !settings}
		<Skeleton class="h-32 w-full" />
	{:else if available}
		<section class="flex flex-col gap-4" aria-labelledby="server-time-title" data-server-time>
			<div>
				<h3 id="server-time-title" class="text-lg font-semibold">{m.serverzone_title()}</h3>
				<p class="text-sm text-muted-foreground">{m.serverzone_intro()}</p>
			</div>

			{#if notice}
				<ServerZoneNotice
					{notice}
					chosen={keep || draft === notice.browser}
					onuse={() => {
						keep = false;
						draft = notice.browser;
					}}
					onkeep={keepCurrent}
				/>
			{/if}

			<div class="flex flex-col gap-2 rounded-lg border border-border p-4">
				<ServerZoneSelect
					id="server-time-field"
					label={m.serverzone_field()}
					{choices}
					bind:value={draft}
					onchoose={() => (keep = false)}
					describedby="server-time-help"
					disabled={pending.saving}
				/>
				<p id="server-time-help" class="text-sm text-muted-foreground">
					{m.serverzone_help()}
				</p>
			</div>
		</section>
	{/if}
</div>

<Dialog.Root bind:open={dialogOpen} {onOpenChange}>
	<Dialog.Content
		data-slot="server-time-confirm"
		onOpenAutoFocus={openFocus}
		onCloseAutoFocus={closeFocus}
	>
		<Dialog.Header>
			<Dialog.Title>{m.serverzone_confirm_title()}</Dialog.Title>
			<Dialog.Description data-server-time-text>
				{m.serverzone_confirm_text({ time: dialogTime, zone: dialogZone })}
			</Dialog.Description>
		</Dialog.Header>
		{#if dialogNext}
			<p class="text-sm font-medium" data-server-time-next>
				{m.serverzone_confirm_next({ date: dialogNext, zone: dialogZone })}
			</p>
		{/if}
		<Dialog.Footer>
			<Dialog.Close class={buttonVariants({ variant: 'ghost' })} data-server-time-cancel>
				{m.action_cancel()}
			</Dialog.Close>
			<Button variant="primary" onclick={() => settle(true)}>
				{m.serverzone_confirm_yes()}
			</Button>
		</Dialog.Footer>
	</Dialog.Content>
</Dialog.Root>
