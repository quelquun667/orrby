<script lang="ts" module>
	import type { AdminAddon } from '#lib/api/types.ts';
	import { isAdded } from '#lib/addons/model.ts';

	/** Entra ID's secret is read only when Entra ID is added: the call would fail otherwise. */
	export function readsSecret(addon: Pick<AdminAddon, 'id' | 'state'>): boolean {
		return addon.id === 'entra' && isAdded(addon);
	}
</script>

<script lang="ts">
	import ChevronLeftIcon from '@lucide/svelte/icons/chevron-left';
	import ChevronRightIcon from '@lucide/svelte/icons/chevron-right';
	import TriangleAlertIcon from '@lucide/svelte/icons/triangle-alert';
	import { onMount } from 'svelte';
	import { resolve } from '$app/paths';
	import { api, type EntraStatus } from '#lib/api/index.ts';
	import { session } from '#lib/auth/session.svelte.ts';
	import { categoryKey, categoryOf, iconOf } from '#lib/addons/catalog.ts';
	import { idleMemory, type CardStatus } from '#lib/addons/model.ts';
	import { textOf } from '#lib/addons/text.ts';
	import { formatBytes } from '#lib/i18n/format.ts';
	import { getLocale } from '#lib/i18n/locale.ts';
	import * as m from '#lib/paraglide/messages.js';
	import { cn } from '#lib/utils.ts';

	/*
	 * The top of a component's page: the breadcrumb back to the catalogue
	 * (hidden on a phone, where the page's bar leads back), its icon and name
	 * (the page's title, focused on arrival), its state, "Secret to renew"
	 * for Entra ID, its version, the day it was added, its category, its whole
	 * description and what it costs while idle.
	 */
	let {
		addon,
		status,
		toolsChecking = false,
		toolsAnswered = false
	}: {
		addon: AdminAddon;
		status: CardStatus;
		/** The server is still checking the Tools service: the state says so instead of "Waiting for Tools". */
		toolsChecking?: boolean;
		/** An answer of the Tools service is known: during a later check the state shows it (#160). */
		toolsAnswered?: boolean;
	} = $props();

	const locale = getLocale();
	const Icon = $derived(iconOf(addon.id));
	const name = $derived(textOf(addon.nameKey, addon.id));
	const description = $derived(textOf(addon.descriptionKey, ''));
	const category = $derived(categoryOf(addon.id));
	const addedOn = $derived(
		addon.addedAt && isAdded(addon)
			? new Intl.DateTimeFormat(locale, { dateStyle: 'long' }).format(new Date(addon.addedAt))
			: null
	);
	const tasks = $derived(
		addon.idleCost.tasks === 0
			? m.addons_cost_no_tasks()
			: m.addons_cost_tasks({ count: addon.idleCost.tasks })
	);
	const memory = $derived(idleMemory(addon.idleCost));

	const BADGES: Record<CardStatus, { label: () => string; tone: string }> = {
		running: { label: m.addons_state_running, tone: 'bg-success-soft text-success' },
		error: { label: m.addons_state_error, tone: 'bg-destructive-soft text-destructive' },
		waiting_tools: {
			label: m.addons_state_waiting_tools,
			tone: 'bg-warning-soft text-warning'
		},
		removed: { label: m.addons_state_removed, tone: 'bg-secondary text-muted-foreground' },
		available: {
			label: m.addon_page_status_available,
			tone: 'bg-secondary text-muted-foreground'
		},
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
	const badge = $derived(
		status === 'waiting_tools' && toolsChecking && !toolsAnswered
			? { label: m.addons_state_checking_tools, tone: 'bg-secondary text-muted-foreground' }
			: BADGES[status]
	);

	// "Secret to renew", read as the Administration banner reads it; no answer, no badge.
	let secret = $state.raw<EntraStatus | null>(null);
	onMount(() => {
		if (!readsSecret(addon) || session.user?.isAdmin !== true) return;
		void api.directory
			.entraStatus()
			.then((next) => (secret = next))
			.catch(() => (secret = null));
	});
	const secretDate = $derived(
		secret?.secretExpiresOn
			? new Intl.DateTimeFormat(locale, { dateStyle: 'long', timeZone: 'UTC' }).format(
					new Date(`${secret.secretExpiresOn}T00:00:00Z`)
				)
			: ''
	);
	const secretKind = $derived(readsSecret(addon) ? (secret?.secretExpiry ?? null) : null);
</script>

<nav aria-label={m.addon_page_breadcrumb()} class="mb-4 hidden md:block" data-breadcrumb>
	<ol class="flex items-center gap-1.5 text-sm">
		<li>
			<a
				href={resolve('/(app)/admin/components')}
				class="inline-flex items-center gap-1 font-semibold text-primary-ink hover:underline"
			>
				<ChevronLeftIcon class="size-4" aria-hidden="true" />
				{m.addons_title()}
			</a>
		</li>
		<li aria-hidden="true"><ChevronRightIcon class="size-4 text-muted-foreground" /></li>
		<li aria-current="page" class="text-muted-foreground">{name}</li>
	</ol>
</nav>

<div class="flex items-start gap-4" data-addon-header>
	<span
		class="grid size-13 shrink-0 place-items-center rounded-lg bg-primary-soft text-primary-ink"
		aria-hidden="true"
	>
		<Icon class="size-6" />
	</span>
	<div class="min-w-0 flex-1">
		<div class="flex flex-wrap items-center gap-x-3 gap-y-1">
			<h2
				id="addon-page-title"
				tabindex="-1"
				class="text-xl leading-tight font-bold outline-none"
			>
				{name}
			</h2>
			<span
				class={cn(
					'max-w-full rounded-full px-2.5 py-0.5 text-sm leading-tight font-semibold',
					badge.tone
				)}
				data-status-badge
			>
				{badge.label()}
			</span>
			{#if secretKind}
				<span
					class="inline-flex items-center gap-1 rounded-full bg-warning-soft px-2.5 py-0.5 text-sm leading-tight font-semibold text-warning"
					data-secret-badge={secretKind}
				>
					<TriangleAlertIcon class="size-3.5" aria-hidden="true" />
					{m.addons_catalog_secret_badge()}
					<span class="sr-only">
						{secretKind === 'expired'
							? m.addons_catalog_secret_expired({ date: secretDate })
							: m.addons_catalog_secret_soon({ date: secretDate })}
					</span>
				</span>
			{/if}
		</div>
		<p class="mt-1 text-sm text-muted-foreground tabular-nums" data-addon-meta>
			{m.addon_page_version({ version: addon.version })}
			{#if addedOn}· {m.addon_page_added_on({ date: addedOn })}{/if}
			{#if category}· {textOf(categoryKey(category), category)}{/if}
		</p>
		{#if description}
			<p class="mt-2 max-w-prose">{description}</p>
		{/if}
		<p class="mt-1 text-sm text-muted-foreground" data-idle-cost>
			{#if memory === null}
				{m.addons_cost_tasks_only({ tasks })}
			{:else}
				{m.addons_cost({ memory: formatBytes(memory, locale), tasks })}
			{/if}
			{#if addon.needsTools}
				<span class="font-semibold">· {m.addons_needs_tools()}</span>
			{/if}
		</p>
	</div>
</div>
