<script lang="ts">
	import CopyIcon from '@lucide/svelte/icons/copy';
	import FileIcon from '@lucide/svelte/icons/file';
	import FolderIcon from '@lucide/svelte/icons/folder';
	import InboxIcon from '@lucide/svelte/icons/inbox';
	import LinkIcon from '@lucide/svelte/icons/link';
	import LockIcon from '@lucide/svelte/icons/lock';
	import PencilIcon from '@lucide/svelte/icons/pencil';
	import PowerOffIcon from '@lucide/svelte/icons/power-off';
	import RotateCcwIcon from '@lucide/svelte/icons/rotate-ccw';
	import { tick, type Component } from 'svelte';
	import { toast } from 'svelte-sonner';
	import { copyText } from '#lib/clipboard.ts';
	import { api } from '#lib/api/index.ts';
	import type { ShareLink } from '#lib/api/types.ts';
	import ConfirmDialog from '#lib/components/app/ConfirmDialog.svelte';
	import { Button } from '#lib/components/ui/button/index.ts';
	import { Skeleton } from '#lib/components/ui/skeleton/index.ts';
	import * as Tooltip from '#lib/components/ui/tooltip/index.ts';
	import { formatExactDate } from '#lib/i18n/format.ts';
	import { getLocale } from '#lib/i18n/locale.ts';
	import * as m from '#lib/paraglide/messages.js';
	import {
		copyErrorMessage,
		linkErrorMessage,
		stateHint,
		stateLabel
	} from '#lib/sharing/messages.ts';
	import { sharing, startEditLink } from '#lib/sharing/state.svelte.ts';
	import { cn } from '#lib/utils.ts';

	/*
	 * "Shared" (v0.5, #245): the links the person made, newest first, with
	 * what each one points to, when it ends, how often it was used and whether
	 * it has a password. Copy, edit and disable (after a question). A link that
	 * stopped says why in one phrase; nothing is hidden or deleted.
	 */
	const locale = getLocale();

	let status = $state<'loading' | 'ready' | 'error'>('loading');
	let links = $state<ShareLink[]>([]);
	let cursor = $state<string | null>(null);
	let more = $state(false);
	let disabling = $state<ShareLink | null>(null);
	let confirmOpen = $state(false);
	let receiving = $state<ShareLink | null>(null);
	let receivedOpen = $state(false);

	async function load() {
		status = 'loading';
		try {
			const page = await api.listLinks();
			links = page.links;
			cursor = page.cursor;
			status = 'ready';
			await tick();
			reveal();
		} catch {
			status = 'error';
		}
	}

	// Account lists the recent links after a password change, each one
	// leading here with #link-<id>: its row is brought into view once.
	let revealed = false;
	function reveal() {
		if (revealed || !location.hash.startsWith('#link-')) return;
		revealed = true;
		document.getElementById(location.hash.slice(1))?.scrollIntoView({ block: 'center' });
	}

	async function loadMore() {
		if (!cursor || more) return;
		more = true;
		try {
			const page = await api.listLinks({ cursor });
			links = [...links, ...page.links];
			cursor = page.cursor;
		} catch (error) {
			toast.error(linkErrorMessage(error));
		} finally {
			more = false;
		}
	}

	// Once on opening, and again whenever the Share dialog made or changed a link.
	$effect(() => {
		void sharing.changes;
		void load();
	});

	async function copy(link: ShareLink) {
		try {
			const { url } = await api.linkUrl(link.id);
			if (await copyText(url)) toast(m.share_copied());
			else toast.error(m.share_copy_failed());
		} catch (error) {
			toast.error(copyErrorMessage(error));
		}
	}

	// The list of what a drop link received is fetched with the first click on it.
	let ReceivedFiles = $state<typeof import('./ReceivedFilesDialog.svelte').default | null>(null);

	async function showReceived(link: ShareLink) {
		try {
			ReceivedFiles ??= (await import('./ReceivedFilesDialog.svelte')).default;
		} catch {
			toast.error(m.shared_received_error());
			return;
		}
		// Mounted closed first, so the dialog records the button that opens it.
		await tick();
		receiving = link;
		receivedOpen = true;
	}

	function ask(link: ShareLink) {
		disabling = link;
		confirmOpen = true;
	}

	// The dialog of a link whose options are locked offers "Disable": the same
	// question as the row's button, then the same call.
	$effect(() => {
		const link = sharing.disableRequest;
		if (!link) return;
		sharing.disableRequest = null;
		void tick().then(() => ask(link));
	});

	async function disable() {
		const link = disabling;
		if (!link) return;
		try {
			await api.disableLink(link.id);
			toast(m.shared_disabled_done());
			await load();
		} catch (error) {
			toast.error(linkErrorMessage(error));
		}
	}

	const isOver = (link: ShareLink) => link.state !== 'active';
	const itemName = (link: ShareLink) => link.item?.name ?? m.shared_item_gone();

	function whenText(link: ShareLink): string {
		if (link.expiresAt === null) return m.shared_expires_never();
		const text = formatExactDate(new Date(link.expiresAt), locale);
		return link.state === 'expired'
			? m.shared_expired_on({ date: text })
			: m.shared_expires_on({ date: text });
	}

	function useText(link: ShareLink): string {
		if (link.kind === 'share') {
			return link.maxDownloads === null
				? m.shared_downloads({ count: link.downloads })
				: m.shared_downloads_of({ count: link.downloads, max: link.maxDownloads });
		}
		return link.maxFiles === null
			? m.shared_received({ count: link.filesReceived })
			: m.shared_received_of({ count: link.filesReceived, max: link.maxFiles });
	}
</script>

<svelte:head>
	<title>{m.nav_shared()} · Orrby</title>
</svelte:head>

{#snippet iconButton(icon: Component, label: string, onclick: () => void, disabled = false)}
	{const Icon = $derived(icon)}
	<Tooltip.Root>
		<Tooltip.Trigger>
			{#snippet child({ props })}
				<button
					{...props}
					type="button"
					aria-label={label}
					{disabled}
					{onclick}
					class="grid size-9 shrink-0 cursor-pointer place-items-center rounded-md text-muted-foreground transition-colors duration-(--duration-fast) outline-none hover:bg-accent hover:text-foreground focus-visible:ring-[3px] focus-visible:ring-ring/40 disabled:cursor-not-allowed disabled:opacity-40 pointer-coarse:size-11"
				>
					<Icon class="size-4.5" aria-hidden="true" />
				</button>
			{/snippet}
		</Tooltip.Trigger>
		<Tooltip.Content>{label}</Tooltip.Content>
	</Tooltip.Root>
{/snippet}

{#snippet badge(text: string, tone: 'ok' | 'off')}
	<span
		class={cn(
			'inline-flex h-6 items-center rounded-full px-2 text-xs font-semibold whitespace-nowrap',
			tone === 'ok' ? 'bg-primary-soft text-primary-ink' : 'bg-warning-soft text-foreground'
		)}
	>
		{text}
	</span>
{/snippet}

{#snippet row(link: ShareLink)}
	{const Icon = $derived(link.item?.isDir ? FolderIcon : FileIcon)}
	{const hint = $derived(stateHint(link.state))}
	<li
		class={cn(
			'flex flex-col gap-3 rounded-lg border border-border bg-card p-4 sm:flex-row sm:items-center',
			isOver(link) && 'bg-secondary/50',
			'target:ring-[3px] target:ring-ring/40'
		)}
		id="link-{link.id}"
		data-link-id={link.id}
	>
		<div class="flex min-w-0 flex-1 items-start gap-3">
			<span
				class="grid size-10 shrink-0 place-items-center rounded-md bg-primary-soft text-primary-ink"
				aria-hidden="true"
			>
				<Icon class="size-5" />
			</span>
			<div class="min-w-0 flex-1">
				<div class="flex flex-wrap items-center gap-x-2 gap-y-1">
					<span
						class={cn('truncate font-semibold', !link.item && 'text-muted-foreground')}
					>
						{itemName(link)}
					</span>
					<span
						class="inline-flex h-6 items-center gap-1 rounded-full bg-accent px-2 text-xs font-semibold whitespace-nowrap text-muted-foreground"
					>
						{#if link.kind === 'drop'}
							<InboxIcon class="size-3.5" aria-hidden="true" />
							{m.shared_kind_drop()}
						{:else}
							<LinkIcon class="size-3.5" aria-hidden="true" />
							{m.shared_kind_share()}
						{/if}
					</span>
					{#if isOver(link)}
						{@render badge(stateLabel(link.state), 'off')}
					{/if}
				</div>
				<p
					class="mt-1 flex flex-wrap items-center gap-x-3 gap-y-0.5 text-sm text-muted-foreground"
				>
					<span>{whenText(link)}</span>
					<span>{useText(link)}</span>
					{#if link.kind === 'drop' && link.lastReceivedAt}
						<span data-testid="last-received">
							{m.shared_received_last({
								date: formatExactDate(new Date(link.lastReceivedAt), locale)
							})}
						</span>
					{/if}
					{#if link.hasPassword}
						<span class="inline-flex items-center gap-1">
							<LockIcon class="size-3.5" aria-hidden="true" />
							{m.shared_password()}
						</span>
					{/if}
				</p>
				{#if hint}
					<p class="mt-1 text-sm text-muted-foreground">{hint}</p>
				{/if}
				{#if link.optionsLocked && link.state !== 'disabled'}
					<p class="mt-1 text-sm text-muted-foreground" data-testid="locked-hint">
						{m.shared_hint_locked()}
					</p>
				{/if}
			</div>
		</div>
		{#if link.state !== 'disabled' || link.kind === 'drop'}
			<div class="flex items-center justify-end gap-0.5 sm:justify-start">
				{#if link.kind === 'drop'}
					{@render iconButton(
						InboxIcon,
						m.shared_received_view_label({ name: itemName(link) }),
						() => void showReceived(link)
					)}
				{/if}
				{#if link.state !== 'disabled'}
					{@render iconButton(
						CopyIcon,
						m.shared_copy_label({ name: itemName(link) }),
						() => void copy(link)
					)}
					{@render iconButton(
						PencilIcon,
						m.shared_edit_label({ name: itemName(link) }),
						() => startEditLink(link)
					)}
					{@render iconButton(
						PowerOffIcon,
						m.shared_disable_label({ name: itemName(link) }),
						() => ask(link)
					)}
				{/if}
			</div>
		{/if}
	</li>
{/snippet}

<section aria-labelledby="shared-title" class="flex min-w-0 flex-1 flex-col px-4 pt-5 max-md:pt-3">
	<div class="pb-3.5 max-md:pb-3 md:px-2.5">
		<h1 id="shared-title" class="text-xl font-bold tracking-tight max-md:sr-only">
			{m.nav_shared()}
		</h1>
		<p class="text-muted-foreground max-md:text-sm">{m.shared_intro()}</p>
	</div>

	<div class="pb-6 md:px-2.5">
		{#if status === 'loading'}
			<div class="flex flex-col gap-2" aria-busy="true" aria-label={m.state_loading()}>
				{#each [0, 1, 2] as placeholder (placeholder)}
					<Skeleton class="h-20 w-full" />
				{/each}
			</div>
		{:else if status === 'error'}
			<div
				role="alert"
				class="flex flex-wrap items-center gap-3 rounded-lg border border-border-strong p-4"
			>
				<p class="flex-1">{m.shared_error()}</p>
				<Button variant="secondary" onclick={load}>
					<RotateCcwIcon aria-hidden="true" />
					{m.action_retry()}
				</Button>
			</div>
		{:else if links.length === 0}
			<div role="status" class="flex flex-col items-center gap-2.5 px-6 pt-14 text-center">
				<span
					class="grid size-14 place-items-center rounded-full bg-secondary text-muted-foreground"
				>
					<LinkIcon class="size-6" aria-hidden="true" />
				</span>
				<p class="text-lg font-semibold">{m.shared_empty_title()}</p>
				<p class="max-w-md text-muted-foreground">{m.shared_empty_text()}</p>
			</div>
		{:else}
			<ul class="flex flex-col gap-2" aria-label={m.shared_list_label()}>
				{#each links as link (link.id)}
					{@render row(link)}
				{/each}
			</ul>
			{#if cursor}
				<div class="mt-3 flex justify-center">
					<Button variant="secondary" disabled={more} onclick={loadMore}>
						{m.shared_more()}
					</Button>
				</div>
			{/if}
		{/if}
	</div>
</section>

{#if ReceivedFiles}
	<ReceivedFiles link={receiving} bind:open={receivedOpen} />
{/if}

<ConfirmDialog
	bind:open={confirmOpen}
	title={m.shared_disable_title({ name: disabling ? itemName(disabling) : '' })}
	description={m.shared_disable_text()}
	confirmLabel={m.shared_disable_confirm()}
	onconfirm={disable}
/>
