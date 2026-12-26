<script lang="ts">
	import ArrowLeftRightIcon from '@lucide/svelte/icons/arrow-left-right';
	import CalendarDaysIcon from '@lucide/svelte/icons/calendar-days';
	import ChevronRightIcon from '@lucide/svelte/icons/chevron-right';
	import CheckIcon from '@lucide/svelte/icons/check';
	import CircleAlertIcon from '@lucide/svelte/icons/circle-alert';
	import CloudIcon from '@lucide/svelte/icons/cloud';
	import CopyIcon from '@lucide/svelte/icons/copy';
	import FileClockIcon from '@lucide/svelte/icons/file-clock';
	import FilmIcon from '@lucide/svelte/icons/film';
	import FolderLockIcon from '@lucide/svelte/icons/folder-lock';
	import HardDriveIcon from '@lucide/svelte/icons/hard-drive';
	import HourglassIcon from '@lucide/svelte/icons/hourglass';
	import InfoIcon from '@lucide/svelte/icons/info';
	import KeyRoundIcon from '@lucide/svelte/icons/key-round';
	import ListChecksIcon from '@lucide/svelte/icons/list-checks';
	import NotebookPenIcon from '@lucide/svelte/icons/notebook-pen';
	import PlusIcon from '@lucide/svelte/icons/plus';
	import PuzzleIcon from '@lucide/svelte/icons/puzzle';
	import RefreshCwIcon from '@lucide/svelte/icons/refresh-cw';
	import SmartphoneIcon from '@lucide/svelte/icons/smartphone';
	import TriangleAlertIcon from '@lucide/svelte/icons/triangle-alert';
	import UsersIcon from '@lucide/svelte/icons/users';
	import { resolve } from '$app/paths';
	import { toast } from 'svelte-sonner';
	import { copyText } from '#lib/clipboard.ts';
	import type { AdminAddon } from '#lib/api/types.ts';
	import { Button } from '#lib/components/ui/button/index.ts';
	import { categoryKey, categoryOf, type SearchHit } from '#lib/addons/catalog.ts';
	import { highlightParts } from '#lib/addons/highlight.ts';
	import { isAdded, TOOLS_COMMAND, type CardStatus } from '#lib/addons/model.ts';
	import { textOf } from '#lib/addons/text.ts';
	import * as m from '#lib/paraglide/messages.js';
	import { cn } from '#lib/utils.ts';

	/*
	 * One component of the catalogue (Administration > Components): its icon,
	 * name and state, what it does (two lines, whole and marked when the
	 * search found it there), its category, and on the right the one thing
	 * to do: "Settings" (a link to its page) for a component that is added,
	 * "Add" / "Cancel" (one button, so the focus stays on it) for one that is
	 * not. Its settings, access and removal live on its page. A component in
	 * error shows the reason the server gave; one waiting for the Tools
	 * service shows the command that starts it, with a copy button.
	 * On a phone the link of an added component covers the whole card.
	 */
	let {
		addon,
		status,
		onadd,
		onundo,
		busy = false,
		toolsChecking = false,
		toolsStalled = false,
		query = '',
		hit = null,
		blocked = null,
		needsSso = false,
		secret = null
	}: {
		addon: AdminAddon;
		status: CardStatus;
		onadd: () => void;
		onundo: () => void;
		/** A save is running: the request is sent, so the choices cannot change any more. */
		busy?: boolean;
		/** The server is still checking the Tools service: a card waiting for it says so instead of its command (#344). */
		toolsChecking?: boolean;
		/** The page stopped reading the list again and the check never answered: the card says to reload. */
		toolsStalled?: boolean;
		/** What the person searched for: the words found are marked. */
		query?: string;
		/** Why the search found this component. */
		hit?: SearchHit | null;
		/** The other directory component, added or being added: "Add" is greyed, with the reason. */
		blocked?: 'ldap' | 'entra' | null;
		/** Entra ID asks for the single sign-on, which is neither added nor being added. */
		needsSso?: boolean;
		/** The Entra ID client secret is about to expire, or has expired. */
		secret?: { kind: 'soon' | 'expired'; date: string } | null;
	} = $props();

	const ICONS = {
		notes: NotebookPenIcon,
		calendar: CalendarDaysIcon,
		reminders: ListChecksIcon,
		caldav: RefreshCwIcon,
		history: FileClockIcon,
		devices: SmartphoneIcon,
		webdav: HardDriveIcon,
		sso: KeyRoundIcon,
		entra: CloudIcon,
		ldap: UsersIcon,
		ntfsimport: FolderLockIcon,
		videopreviews: FilmIcon,
		convert: ArrowLeftRightIcon
	} as const;

	const name = $derived(textOf(addon.nameKey, addon.id));
	const description = $derived(textOf(addon.descriptionKey, ''));
	const category = $derived.by(() => {
		const value = categoryOf(addon.id);
		return value === null ? '' : textOf(categoryKey(value), '');
	});
	const Icon = $derived(
		Object.hasOwn(ICONS, addon.id) ? ICONS[addon.id as keyof typeof ICONS] : PuzzleIcon
	);
	const changing = $derived(status === 'will_add');
	const added = $derived(isAdded(addon));
	const nameParts = $derived(hit?.by === 'name' ? highlightParts(name, query) : null);
	const descriptionParts = $derived(
		hit?.by === 'description' ? highlightParts(description, query) : null
	);
	const keywordParts = $derived(
		hit?.by === 'keyword' ? highlightParts(hit.keyword, query) : null
	);

	/** "Found by the keyword « … »": the text around the keyword, which is put in between marked. */
	const SLOT = '\u0000';
	const keywordSentence = $derived(
		m.addons_catalog_found_by_keyword({ keyword: SLOT }).split(SLOT)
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
			label: m.addons_state_will_erase,
			tone: 'bg-destructive-soft text-destructive'
		}
	};
	const checking = $derived(status === 'waiting_tools' && toolsChecking);
	const badge = $derived(
		checking
			? { label: m.addons_state_checking_tools, tone: 'bg-secondary text-muted-foreground' }
			: secret && status === 'running'
				? { label: m.addons_catalog_secret_badge, tone: 'bg-warning-soft text-warning' }
				: BADGES[status]
	);

	const reason = $derived(
		blocked === 'entra'
			? m.addons_catalog_not_with_entra()
			: blocked === 'ldap'
				? m.addons_catalog_not_with_ldap()
				: ''
	);
	const reasonId = $derived(`addon-blocked-${addon.id}`);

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

{#snippet marked(parts: { text: string; hit: boolean }[])}
	{#each parts as part, index (index)}
		{#if part.hit}<mark class="rounded-sm bg-primary-soft px-0.5 text-inherit">
				{part.text}
			</mark>{:else}{part.text}{/if}
	{/each}
{/snippet}

<li
	data-addon={addon.id}
	data-status={status}
	class={cn(
		'relative flex flex-col gap-3 rounded-lg border bg-card p-4',
		secret ? 'border-warning/50' : 'border-border'
	)}
>
	<div class="flex items-start gap-3">
		<span
			class="grid size-10 shrink-0 place-items-center rounded-md bg-primary-soft text-primary-ink"
			aria-hidden="true"
		>
			<Icon class="size-5" />
		</span>
		<div class="min-w-0 flex-1">
			<div class="flex flex-wrap items-center gap-x-2 gap-y-1">
				<h3 class="leading-tight font-bold" data-addon-name>
					{#if nameParts}{@render marked(nameParts)}{:else}{name}{/if}
				</h3>
				{#if badge}
					<span
						class={cn(
							'max-w-full rounded-full px-2 py-0.5 text-xs leading-tight font-semibold',
							badge.tone
						)}
					>
						{badge.label()}
					</span>
				{/if}
			</div>
			{#if description}
				<p
					class={cn(
						'mt-1 text-sm text-muted-foreground',
						!descriptionParts && 'line-clamp-2'
					)}
					data-addon-description
				>
					{#if descriptionParts}{@render marked(
							descriptionParts
						)}{:else}{description}{/if}
				</p>
			{/if}
			{#if keywordParts && hit?.by === 'keyword'}
				<p class="mt-1 text-sm text-muted-foreground" data-found-by-keyword>
					{keywordSentence[0]}<span class="font-medium text-foreground">
						{@render marked(keywordParts)}
					</span>{keywordSentence[1]}
				</p>
			{/if}
		</div>
	</div>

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

	{#if secret}
		<p
			data-secret-warning={secret.kind}
			class="flex items-center gap-2 rounded-md bg-warning-soft px-3 py-2 text-sm text-warning"
		>
			<TriangleAlertIcon class="size-4 shrink-0" aria-hidden="true" />
			{secret.kind === 'expired'
				? m.addons_catalog_secret_expired({ date: secret.date })
				: m.addons_catalog_secret_soon({ date: secret.date })}
		</p>
	{/if}
	{#if reason}
		<p
			id={reasonId}
			data-blocked={blocked}
			class="flex items-start gap-2 text-sm text-muted-foreground"
		>
			<InfoIcon class="mt-0.5 size-4 shrink-0" aria-hidden="true" />
			{reason}
		</p>
	{/if}
	{#if needsSso && !added}
		<p data-needs-sso class="flex items-start gap-2 text-sm text-muted-foreground">
			<InfoIcon class="mt-0.5 size-4 shrink-0" aria-hidden="true" />
			{m.addons_catalog_entra_needs_sso()}
		</p>
	{/if}

	<div class="mt-auto flex items-center justify-between gap-2">
		<span class="text-sm text-muted-foreground" data-addon-category>{category}</span>
		{#if added}
			<!-- One link: a phone gets it stretched over the whole card, with only its chevron showing. -->
			<a
				href={resolve('/(app)/admin/components/[id]', { id: addon.id })}
				aria-label={m.addons_catalog_settings_named({ name })}
				data-addon-settings
				class="inline-flex min-h-9 items-center gap-1 rounded-md bg-secondary px-3 text-sm font-semibold text-foreground hover:bg-accent focus-visible:ring-2 focus-visible:ring-ring max-md:bg-transparent max-md:px-0 max-md:after:absolute max-md:after:inset-0 max-md:after:rounded-lg max-md:focus-visible:ring-0 max-md:after:focus-visible:ring-2 max-md:after:focus-visible:ring-ring"
			>
				<span class="max-md:sr-only">{m.addons_catalog_settings()}</span>
				<ChevronRightIcon class="size-4" aria-hidden="true" />
			</a>
		{:else}
			<!-- One button for Add and Cancel: the focus stays on it when the choice changes. -->
			<Button
				variant={changing ? 'secondary' : 'ghost'}
				class={changing
					? ''
					: 'border border-primary-ink/60 bg-card text-primary-ink hover:bg-primary-soft'}
				aria-label={changing
					? m.addons_action_undo_named({ name })
					: m.addons_action_add_named({ name })}
				aria-describedby={blocked && !changing ? reasonId : undefined}
				disabled={busy || (blocked !== null && !changing)}
				onclick={changing ? onundo : onadd}
			>
				{#if !changing}<PlusIcon aria-hidden="true" />{/if}
				{changing ? m.addons_action_undo() : m.addons_action_add()}
			</Button>
		{/if}
	</div>
</li>
