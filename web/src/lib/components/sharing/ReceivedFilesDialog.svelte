<script lang="ts">
	import RotateCcwIcon from '@lucide/svelte/icons/rotate-ccw';
	import { api } from '#lib/api/index.ts';
	import type { ReceivedFile, ShareLink } from '#lib/api/types.ts';
	import FileIcon from '#lib/components/app/FileIcon.svelte';
	import { Button, buttonVariants } from '#lib/components/ui/button/index.ts';
	import * as Dialog from '#lib/components/ui/dialog/index.ts';
	import { Skeleton } from '#lib/components/ui/skeleton/index.ts';
	import { kindOf } from '#lib/files/model.ts';
	import { openFileHref } from '#lib/files/nav.ts';
	import { spaces } from '#lib/files/spaces.svelte.ts';
	import { formatBytes, formatExactDate } from '#lib/i18n/format.ts';
	import { getLocale } from '#lib/i18n/locale.ts';
	import * as m from '#lib/paraglide/messages.js';

	/*
	 * The files a drop link received (v0.5, #246), newest first, 100 at a
	 * time: the name, who sent it (what the visitor typed, if anything), when,
	 * how big, and a link to the file in its folder. A file deleted for good or
	 * out of the owner's sight is still a line, without a link.
	 */
	let { link = null, open = $bindable(false) }: { link?: ShareLink | null; open?: boolean } =
		$props();

	const locale = getLocale();

	let status = $state<'loading' | 'ready' | 'error'>('loading');
	let files = $state<ReceivedFile[]>([]);
	let cursor = $state<string | null>(null);
	let more = $state(false);
	let moreFailed = $state(false);
	/** Answers can come back out of order: only the last asked one is shown. */
	let turn = 0;

	async function load(id: number) {
		const mine = ++turn;
		status = 'loading';
		files = [];
		cursor = null;
		moreFailed = false;
		try {
			const page = await api.linkReceived(id);
			if (mine !== turn) return;
			files = page.files;
			cursor = page.cursor;
			status = 'ready';
		} catch {
			if (mine === turn) status = 'error';
		}
	}

	async function loadMore() {
		if (!link || !cursor || more) return;
		const mine = turn;
		more = true;
		moreFailed = false;
		try {
			const page = await api.linkReceived(link.id, cursor);
			if (mine !== turn) return;
			files = [...files, ...page.files];
			cursor = page.cursor;
		} catch {
			if (mine === turn) moreFailed = true;
		} finally {
			more = false;
		}
	}

	$effect(() => {
		if (open && link) void load(link.id);
		else turn++;
	});

	function hrefOf(file: ReceivedFile): string | null {
		const node = file.node;
		if (!node) return null;
		const space = spaces.list.find((s) => s.id === node.spaceId);
		return openFileHref({ id: node.spaceId, kind: space?.kind ?? 'shared' }, node);
	}

	let closeButton = $state<HTMLButtonElement | null>(null);

	// The files are not there yet when the dialog opens: focus goes to the one control
	// that always is, Close, once bits-ui has recorded the opener to give focus back to.
	function focusClose(event: Event) {
		event.preventDefault();
		closeButton?.focus();
	}

	const folder = $derived(link?.item?.name ?? m.shared_item_gone());
</script>

<Dialog.Root bind:open>
	<Dialog.Content
		class="max-h-[calc(100dvh-2rem)] overflow-y-auto sm:max-w-2xl"
		onOpenAutoFocus={focusClose}
	>
		<Dialog.Header>
			<Dialog.Title class="[overflow-wrap:anywhere]">
				{m.shared_received_title({ name: folder })}
			</Dialog.Title>
		</Dialog.Header>

		{#if status === 'loading'}
			<div class="grid gap-2" aria-busy="true" aria-label={m.state_loading()}>
				{#each [0, 1, 2] as row (row)}
					<Skeleton class="h-14 w-full" />
				{/each}
			</div>
		{:else if status === 'error'}
			<div
				role="alert"
				class="flex flex-wrap items-center gap-3 rounded-lg border border-border-strong p-4"
			>
				<p class="flex-1">{m.shared_received_error()}</p>
				<Button variant="secondary" onclick={() => link && void load(link.id)}>
					<RotateCcwIcon aria-hidden="true" />
					{m.action_retry()}
				</Button>
			</div>
		{:else if files.length === 0}
			<p role="status" class="py-8 text-center text-muted-foreground">
				{m.shared_received_empty()}
			</p>
		{:else}
			<ul
				class="grid overflow-hidden rounded-lg border border-border"
				aria-label={m.shared_received_list_label()}
			>
				{#each files as file, index (index)}
					{const href = $derived(hrefOf(file))}
					{const name = $derived(file.node?.name ?? m.shared_received_unavailable())}
					<li
						class="flex items-center gap-3 border-b border-border px-3 py-2.5 last:border-b-0"
						data-testid="received-row"
					>
						<FileIcon
							kind={file.node ? kindOf(file.node.name, file.node.mime) : 'doc'}
							class="size-10"
						/>
						<div class="min-w-0 flex-1">
							{#if href}
								<!-- openFileHref resolves the address itself. -->
								<!-- eslint-disable svelte/no-navigation-without-resolve -->
								<a
									{href}
									aria-label={m.shared_received_open({ name })}
									class="block truncate font-semibold hover:underline focus-visible:ring-[3px] focus-visible:ring-ring/40 focus-visible:outline-none"
								>
									{name}
								</a>
								<!-- eslint-enable svelte/no-navigation-without-resolve -->
							{:else}
								<p class="truncate font-semibold text-muted-foreground">{name}</p>
							{/if}
							<p class="text-sm text-muted-foreground">
								{file.uploaderName
									? m.shared_received_from({ name: file.uploaderName })
									: m.shared_received_nameless()} · {formatBytes(
									file.size,
									locale
								)}
								· {formatExactDate(new Date(file.receivedAt), locale)}
							</p>
						</div>
					</li>
				{/each}
			</ul>
			{#if moreFailed}
				<p role="alert" class="text-sm text-destructive">{m.shared_received_error()}</p>
			{/if}
			{#if cursor}
				<div class="flex justify-center">
					<Button variant="secondary" disabled={more} onclick={loadMore}>
						{m.shared_more()}
					</Button>
				</div>
			{/if}
		{/if}

		<Dialog.Footer>
			<Dialog.Close
				type="button"
				class={buttonVariants({ variant: 'ghost' })}
				bind:ref={closeButton}
			>
				{m.action_close()}
			</Dialog.Close>
		</Dialog.Footer>
	</Dialog.Content>
</Dialog.Root>
