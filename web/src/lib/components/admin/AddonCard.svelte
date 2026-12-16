<script lang="ts">
	import CheckIcon from '@lucide/svelte/icons/check';
	import CircleAlertIcon from '@lucide/svelte/icons/circle-alert';
	import CopyIcon from '@lucide/svelte/icons/copy';
	import HourglassIcon from '@lucide/svelte/icons/hourglass';
	import PuzzleIcon from '@lucide/svelte/icons/puzzle';
	import type { Snippet } from 'svelte';
	import { toast } from 'svelte-sonner';
	import { copyText } from '#lib/clipboard.ts';
	import type { AdminAddon } from '#lib/api/types.ts';
	import { Button } from '#lib/components/ui/button/index.ts';
	import { formatBytes } from '#lib/i18n/format.ts';
	import { getLocale } from '#lib/i18n/locale.ts';
	import {
		canErase,
		idleMemory,
		isAdded,
		TOOLS_COMMAND,
		type CardStatus
	} from '#lib/addons/model.ts';
	import { textOf } from '#lib/addons/text.ts';
	import * as m from '#lib/paraglide/messages.js';
	import { cn } from '#lib/utils.ts';

	/*
	 * One component of Administration > Components: its name, what it does,
	 * what it costs while idle, its state, and the one action that fits
	 * ("Add", "Remove", or "Undo" while the change is not saved); a component
	 * removed with its data kept also offers "Erase the data" (#173). A component
	 * in error shows the reason the server gave; one waiting for the Tools
	 * service shows the command that starts it, with a copy button.
	 */
	let {
		addon,
		status,
		onadd,
		onremove,
		onundo,
		onerase,
		busy = false,
		toolsChecking = false,
		toolsStalled = false,
		children
	}: {
		addon: AdminAddon;
		status: CardStatus;
		onadd: () => void;
		onremove: () => void;
		onundo: () => void;
		/** "Erase the data" on a removed card: the same dialog as a removal, erase only. */
		onerase: () => void;
		/** A save is running: the request is sent, so the choices cannot change any more. */
		busy?: boolean;
		/** The server is still checking the Tools service: a card waiting for it says so instead of its command (#344). */
		toolsChecking?: boolean;
		/** The page stopped reading the list again and the check never answered: the card says to reload. */
		toolsStalled?: boolean;
		/** Under the status and above the buttons: the settings form of a component that has one. */
		children?: Snippet;
	} = $props();

	const locale = getLocale();
	const name = $derived(textOf(addon.nameKey, addon.id));
	const description = $derived(textOf(addon.descriptionKey, ''));
	const changing = $derived(
		status === 'will_add' || status === 'will_remove' || status === 'will_erase'
	);
	const tasks = $derived(
		addon.idleCost.tasks === 0
			? m.addons_cost_no_tasks()
			: m.addons_cost_tasks({ count: addon.idleCost.tasks })
	);
	const memory = $derived(idleMemory(addon.idleCost));
	const addedOn = $derived(
		addon.addedAt && isAdded(addon)
			? new Intl.DateTimeFormat(locale, { dateStyle: 'long' }).format(new Date(addon.addedAt))
			: null
	);

	const BADGES: Record<CardStatus, { label: () => string; tone: string } | null> = {
		running: { label: m.addons_state_running, tone: 'bg-success-soft text-success' },
		error: { label: m.addons_state_error, tone: 'bg-destructive-soft text-destructive' },
		waiting_tools: {
			label: m.addons_state_waiting_tools,
			tone: 'bg-warning-soft text-warning'
		},
		removed: { label: m.addons_state_removed, tone: 'bg-secondary text-muted-foreground' },
		available: null,
		will_configure: {
			label: m.addons_state_will_configure,
			tone: 'bg-primary-soft text-primary-ink'
		},
		will_add: { label: m.addons_state_will_add, tone: 'bg-primary-soft text-primary-ink' },
		will_remove: {
			label: m.addons_state_will_remove,
			tone: 'bg-primary-soft text-primary-ink'
		},
		will_erase: {
			// Removed already: only its data goes.
			label: () =>
				addon.state === 'removed'
					? m.addons_state_will_erase_data()
					: m.addons_state_will_erase(),
			tone: 'bg-destructive-soft text-destructive'
		}
	};
	const checking = $derived(status === 'waiting_tools' && toolsChecking);
	const badge = $derived(
		checking
			? { label: m.addons_state_checking_tools, tone: 'bg-secondary text-muted-foreground' }
			: BADGES[status]
	);

	const action = $derived(
		changing
			? {
					label: m.addons_action_undo(),
					aria: m.addons_action_undo_named({ name }),
					run: onundo
				}
			: isAdded(addon)
				? {
						label: m.addons_action_remove(),
						aria: m.addons_action_remove_named({ name }),
						run: onremove
					}
				: {
						label: m.addons_action_add(),
						aria: m.addons_action_add_named({ name }),
						run: onadd
					}
	);

	let copied = $state(false);
	async function copyCommand() {
		if (await copyText(TOOLS_COMMAND)) {
			copied = true;
			toast.success(m.addons_tools_copied());
			setTimeout(() => (copied = false), 2000);
		} else {
			toast.error(m.addons_tools_copy_failed());
		}
	}
</script>

<li
	data-addon={addon.id}
	data-status={status}
	class="flex flex-col gap-3 rounded-lg border border-border bg-card p-4"
>
	<div class="flex flex-wrap items-start gap-3">
		<span
			class="grid size-10 shrink-0 place-items-center rounded-md bg-primary-soft text-primary-ink"
			aria-hidden="true"
		>
			<PuzzleIcon class="size-5" />
		</span>
		<div class="min-w-40 flex-1">
			<h3 class="text-lg leading-tight font-bold">{name}</h3>
			<p class="text-sm text-muted-foreground tabular-nums">
				{m.addons_version({ version: addon.version })}
				{#if addedOn}· {m.addons_added_on({ date: addedOn })}{/if}
			</p>
		</div>
		{#if badge}
			<span
				class={cn(
					'max-w-full rounded-full px-2.5 py-1 text-sm leading-tight font-semibold',
					badge.tone
				)}
			>
				{badge.label()}
			</span>
		{/if}
	</div>

	{#if description}
		<p>{description}</p>
	{/if}
	<p class="text-sm text-muted-foreground">
		{#if memory === null}
			{m.addons_cost_tasks_only({ tasks })}
		{:else}
			{m.addons_cost({ memory: formatBytes(memory, locale), tasks })}
		{/if}
		{#if addon.needsTools}
			<span class="font-semibold">· {m.addons_needs_tools()}</span>
		{/if}
	</p>

	{#if status === 'error'}
		<div
			role="alert"
			class="flex flex-col gap-1.5 rounded-md border border-destructive/40 bg-destructive-soft p-3 text-sm"
		>
			<p class="flex items-center gap-2 font-semibold text-destructive">
				<CircleAlertIcon class="size-4 shrink-0" aria-hidden="true" />
				{m.addons_error_title()}
			</p>
			<p>{m.addons_error_text()}</p>
			<p class="rounded bg-card px-2 py-1.5 font-mono text-[0.8125rem] break-words">
				{addon.lastError ?? ''}
			</p>
			<p class="text-muted-foreground">{m.addons_error_hint()}</p>
		</div>
	{:else if checking}
		<div
			data-tools-checking
			class="flex flex-col gap-2 rounded-md border border-border bg-secondary p-3 text-sm"
		>
			<p class="flex items-center gap-2 font-semibold">
				<HourglassIcon class="size-4 shrink-0" aria-hidden="true" />
				{m.addons_tools_checking_title()}
			</p>
			<p>
				{toolsStalled ? m.addons_tools_checking_stalled() : m.addons_tools_checking_text()}
			</p>
		</div>
	{:else if status === 'waiting_tools'}
		<div
			class="flex flex-col gap-2 rounded-md border border-warning/40 bg-warning-soft p-3 text-sm"
		>
			<p class="flex items-center gap-2 font-semibold text-warning">
				<HourglassIcon class="size-4 shrink-0" aria-hidden="true" />
				{m.addons_tools_title()}
			</p>
			<p>{m.addons_tools_text()}</p>
			<div class="flex flex-wrap items-center gap-2">
				<code
					class="rounded min-w-0 bg-card px-2 py-1.5 font-mono text-[0.8125rem] break-all"
				>
					{TOOLS_COMMAND}
				</code>
				<Button variant="secondary" size="sm" onclick={copyCommand}>
					{#if copied}
						<CheckIcon aria-hidden="true" />
					{:else}
						<CopyIcon aria-hidden="true" />
					{/if}
					{m.addons_tools_copy()}
				</Button>
			</div>
		</div>
	{:else if status === 'removed' || (status === 'will_add' && addon.state === 'removed')}
		<p class="text-sm text-muted-foreground">{m.addons_removed_note()}</p>
	{/if}

	{@render children?.()}

	<!--
		One button for the three actions: the focus stays on it when the choice changes.
		A removed card adds "Erase the data" after it; once the erase is chosen, the first
		button reads Undo and the focus goes back to it.
	-->
	<div class="flex flex-wrap justify-end gap-2">
		<Button
			variant={isAdded(addon) || changing ? 'secondary' : 'primary'}
			aria-label={action.aria}
			disabled={busy}
			onclick={action.run}
		>
			{action.label}
		</Button>
		{#if canErase(addon) && !changing}
			<Button
				variant="secondary"
				class="text-destructive"
				data-action="erase"
				aria-label={m.addons_action_erase_named({ name })}
				disabled={busy}
				onclick={onerase}
			>
				{m.addons_action_erase()}
			</Button>
		{/if}
	</div>
</li>
