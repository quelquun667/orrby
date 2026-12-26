<script lang="ts">
	import CheckIcon from '@lucide/svelte/icons/check';
	import InboxIcon from '@lucide/svelte/icons/inbox';
	import RotateCcwIcon from '@lucide/svelte/icons/rotate-ccw';
	import UploadIcon from '@lucide/svelte/icons/upload';
	import XIcon from '@lucide/svelte/icons/x';
	import { MOCK_API, api } from '#lib/api/index.ts';
	import FileIcon from '#lib/components/app/FileIcon.svelte';
	import { Button } from '#lib/components/ui/button/index.ts';
	import { Input } from '#lib/components/ui/input/index.ts';
	import { Progress } from '#lib/components/ui/progress/index.ts';
	import { kindOf } from '#lib/files/model.ts';
	import { formatBytes } from '#lib/i18n/format.ts';
	import { getLocale } from '#lib/i18n/locale.ts';
	import * as m from '#lib/paraglide/messages.js';
	import type { UploadEngine } from '#lib/upload/engine.ts';
	import { lazyEngine } from '#lib/upload/lazy-engine.ts';
	import { createMockEngine } from '#lib/upload/mock-engine.ts';
	import {
		canRetryDrop,
		DropQueueState,
		type DropItem,
		type DropReason
	} from '#lib/upload/drop-queue.svelte.ts';
	import { cn } from '#lib/utils.ts';

	/*
	 * The visitor's page of a drop link (v0.5, #246): the folder's name and
	 * nothing of what is in it, a place to drop files, an optional name, and
	 * the progress of the visitor's own files. The bytes go by tus to the
	 * link's endpoint, resumed after a cut like the app's uploads; the tus
	 * client is fetched when the first file is chosen, not with the page.
	 */
	let {
		token,
		folderName,
		maxFileBytes,
		filesLeft,
		engine
	}: {
		token: string;
		folderName: string;
		maxFileBytes: number | null;
		filesLeft: number | null;
		/** Tests give their own; the page uses tus (or the simulation under `dev:mock`). */
		engine?: UploadEngine;
	} = $props();

	const locale = getLocale();
	/** The longest name the server keeps (types.ts, `ReceivedFile.uploaderName`). */
	const NAME_MAX = 80;

	const tusEngine = lazyEngine(() =>
		import('#lib/upload/tus-engine.ts').then((module) => module.createTusEngine())
	);

	// svelte-ignore state_referenced_locally
	const queue = new DropQueueState({
		engine: engine ?? (MOCK_API ? createMockEngine() : tusEngine),
		endpoint: api.publicUploadEndpoint(token),
		maxFileBytes,
		filesLeft
	});

	let uploaderName = $state('');
	let dragging = $state(false);
	let picker = $state<HTMLInputElement | null>(null);

	const closed = $derived(queue.gone || queue.left === 0);

	/** At most `NAME_MAX` characters, cut by code points: a pair of UTF-16 units (an emoji) is never split. */
	function limited(value: string): string {
		const points = Array.from(value);
		return points.length > NAME_MAX ? points.slice(0, NAME_MAX).join('') : value;
	}

	function choose(files: readonly File[]) {
		if (files.length === 0) return;
		queue.add(files, limited(uploaderName.trim()).trim());
	}

	function picked() {
		if (!picker) return;
		choose([...(picker.files ?? [])]);
		// The same file chosen twice must still raise `change`.
		picker.value = '';
	}

	/** The files of a drop; a dropped folder is not a file and is left out. */
	function droppedFiles(transfer: DataTransfer): File[] {
		const files: File[] = [];
		for (const entry of transfer.items) {
			if (entry.kind !== 'file') continue;
			if (entry.webkitGetAsEntry?.()?.isDirectory) continue;
			const file = entry.getAsFile();
			if (file) files.push(file);
		}
		return files;
	}

	function dropped(event: DragEvent) {
		event.preventDefault();
		dragging = false;
		if (closed || !event.dataTransfer) return;
		choose(droppedFiles(event.dataTransfer));
	}

	const REASONS: Record<DropReason, () => string> = {
		too_large: () => m.public_drop_err_too_large(),
		quota: () => m.public_drop_err_quota(),
		gone: () => m.public_drop_err_gone(),
		limit: () => m.public_drop_err_limit(),
		expired: () => m.public_drop_err_expired(),
		busy: () => m.public_drop_err_busy(),
		network: () => m.public_drop_err_network(),
		other: () => m.public_drop_err_other()
	};

	const percentOf = (item: DropItem) =>
		item.size === 0 ? 100 : Math.min(100, Math.floor((item.loaded / item.size) * 100));

	function statusOf(item: DropItem): string {
		if (item.status === 'done') return m.public_drop_done();
		if (item.status === 'failed') return REASONS[item.reason ?? 'other']();
		if (item.status === 'queued') return m.public_drop_waiting();
		if (item.retrying) return m.public_drop_retrying();
		if (item.finalizing) return m.public_drop_finishing();
		return m.public_drop_sending({ percent: percentOf(item) });
	}
</script>

<svelte:window
	onbeforeunload={(event) => {
		// Closing the page now would stop the files that are on their way.
		if (queue.active) event.preventDefault();
	}}
/>

<section class="grid gap-4" aria-labelledby="public-drop-title" data-testid="public-drop">
	<div class="flex items-center gap-4 rounded-lg border border-border bg-card p-4">
		<span
			class="grid size-12 shrink-0 place-items-center rounded-md bg-primary-soft text-primary-ink"
		>
			<InboxIcon class="size-6" aria-hidden="true" />
		</span>
		<div class="min-w-0 flex-1">
			<h1 id="public-drop-title" class="text-lg font-bold [overflow-wrap:anywhere]">
				{m.public_drop_title({ name: folderName })}
			</h1>
			<p class="text-sm text-muted-foreground">{m.public_drop_intro()}</p>
		</div>
	</div>

	{#if queue.gone}
		<p
			role="alert"
			class="rounded-lg border border-border-strong bg-card p-4"
			data-testid="public-drop-gone"
		>
			{m.public_drop_gone()}
		</p>
	{:else if queue.left === 0}
		<p role="status" class="rounded-lg border border-border bg-card p-4">
			{m.public_drop_none_left()}
		</p>
	{:else}
		<div class="grid gap-1.5">
			<label for="public-drop-name" class="text-sm font-semibold">
				{m.public_drop_name_label()}
			</label>
			<Input
				id="public-drop-name"
				bind:value={uploaderName}
				oninput={() => (uploaderName = limited(uploaderName))}
				autocomplete="name"
				aria-describedby="public-drop-name-hint"
				class="sm:max-w-sm"
			/>
			<p id="public-drop-name-hint" class="text-sm text-muted-foreground">
				{m.public_drop_name_hint()}
			</p>
		</div>

		<!-- The drop target is a convenience: the button below does the same by keyboard and touch. -->
		<div
			role="group"
			aria-label={m.public_drop_zone()}
			class={cn(
				'grid justify-items-center gap-3 rounded-lg border-2 border-dashed border-border-strong bg-card px-4 py-10 text-center transition-colors duration-(--duration-fast)',
				dragging && 'border-primary bg-primary-soft'
			)}
			ondragenter={(event) => {
				event.preventDefault();
				dragging = true;
			}}
			ondragover={(event) => {
				event.preventDefault();
				dragging = true;
			}}
			ondragleave={(event) => {
				if (!event.currentTarget.contains(event.relatedTarget as Node | null)) {
					dragging = false;
				}
			}}
			ondrop={dropped}
			data-testid="public-drop-zone"
		>
			<span
				class="grid size-12 place-items-center rounded-full bg-secondary text-muted-foreground"
			>
				<UploadIcon class="size-6" aria-hidden="true" />
			</span>
			<p class="text-lg font-semibold max-sm:hidden">{m.public_drop_zone()}</p>
			<Button type="button" onclick={() => picker?.click()} class="max-sm:h-12">
				{m.public_drop_choose()}
			</Button>
			<input
				bind:this={picker}
				type="file"
				multiple
				class="sr-only"
				tabindex="-1"
				aria-hidden="true"
				onchange={picked}
				data-testid="public-drop-input"
			/>
			<p class="flex flex-wrap justify-center gap-x-4 text-sm text-muted-foreground">
				{#if maxFileBytes !== null}
					<span>
						{m.public_drop_max_size({ size: formatBytes(maxFileBytes, locale) })}
					</span>
				{/if}
				{#if queue.left !== null}
					<span data-testid="public-drop-left">
						{m.public_drop_left({ count: queue.left })}
					</span>
				{/if}
			</p>
		</div>
	{/if}

	{#if queue.items.length > 0}
		<ul
			class="grid overflow-hidden rounded-lg border border-border bg-card"
			aria-label={m.public_drop_list_label()}
		>
			{#each queue.items as item (item.id)}
				{const failed = $derived(item.status === 'failed')}
				<li
					class="grid gap-1.5 border-b border-border px-3 py-2.5 last:border-b-0"
					data-testid="public-drop-row"
					data-status={item.status}
				>
					<div class="flex items-center gap-3">
						<FileIcon kind={kindOf(item.name, '')} class="size-10" />
						<div class="min-w-0 flex-1">
							<p class="truncate font-semibold">{item.name}</p>
							<p class="text-sm text-muted-foreground">
								{formatBytes(item.size, locale)}
							</p>
						</div>
						{#if failed && canRetryDrop(item.reason) && !queue.gone}
							<button
								type="button"
								aria-label={m.public_drop_retry_file({ name: item.name })}
								disabled={item.cooling}
								onclick={() => queue.retry(item.id)}
								class="grid size-9 shrink-0 cursor-pointer place-items-center rounded-md text-muted-foreground hover:bg-accent hover:text-foreground focus-visible:ring-[3px] focus-visible:ring-ring/40 focus-visible:outline-none disabled:cursor-not-allowed disabled:opacity-40 pointer-coarse:size-11"
							>
								<RotateCcwIcon class="size-4.5" aria-hidden="true" />
							</button>
						{/if}
						{#if item.status === 'done'}
							<CheckIcon class="size-5 shrink-0 text-primary" aria-hidden="true" />
						{:else}
							<button
								type="button"
								aria-label={failed
									? m.public_drop_remove({ name: item.name })
									: m.public_drop_cancel({ name: item.name })}
								onclick={() => queue.remove(item.id)}
								class="grid size-9 shrink-0 cursor-pointer place-items-center rounded-md text-muted-foreground hover:bg-accent hover:text-foreground focus-visible:ring-[3px] focus-visible:ring-ring/40 focus-visible:outline-none pointer-coarse:size-11"
							>
								<XIcon class="size-4.5" aria-hidden="true" />
							</button>
						{/if}
					</div>
					{#if item.status === 'running' && !item.retrying}
						<Progress
							value={item.finalizing ? null : percentOf(item)}
							aria-label={item.name}
						/>
					{/if}
					<p
						class={cn('text-sm', failed ? 'text-destructive' : 'text-muted-foreground')}
						role={failed ? 'alert' : undefined}
					>
						{statusOf(item)}
					</p>
				</li>
			{/each}
		</ul>
	{/if}
</section>
