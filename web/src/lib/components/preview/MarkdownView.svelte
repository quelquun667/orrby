<script lang="ts">
	import '#lib/markdown/markdown-body.css';
	import { explorer, files } from '#lib/files/explorer.svelte.ts';
	import type { FileEntry } from '#lib/files/model.ts';
	import { formatBytes } from '#lib/i18n/format.ts';
	import { getLocale } from '#lib/i18n/locale.ts';
	import {
		viewer_loading,
		viewer_markdown_image,
		viewer_markdown_label,
		viewer_markdown_mode,
		viewer_markdown_remote_image,
		viewer_markdown_rendered,
		viewer_markdown_source,
		viewer_markdown_too_heavy,
		viewer_text_empty,
		viewer_text_truncated
	} from '#lib/paraglide/messages.js';
	import { readerFor } from '#lib/preview/reader.ts';
	import { MAX_TEXT_BYTES, rangeHeader, readLimited } from '#lib/preview/text.ts';
	import Fallback from './Fallback.svelte';
	import TextView from './TextView.svelte';

	/*
	 * A Markdown file, rendered: the first MiB, read with a Range, turned into
	 * HTML by `#lib/markdown/render.ts`, which is loaded only now and lets no
	 * script, no raw HTML and no remote image through. "Source" shows the same
	 * file as coloured text.
	 */
	let { entry }: { entry: FileEntry } = $props();

	let mode = $state<'rendered' | 'source'>('rendered');
	let phase = $state<'loading' | 'ready' | 'failed'>('loading');
	/** The rendered nodes; cloned into the page, so that it can be shown again after "Source". */
	let rendered = $state.raw<DocumentFragment | null>(null);
	let empty = $state(false);
	let truncated = $state(false);
	/** Too long or too complex to render in time: its source is shown instead. */
	let heavy = $state(false);
	let attempt = $state(0);

	/**
	 * The address of the image called `name` in the folder of the Markdown
	 * file, when the list on screen has it (so the person may read it) and
	 * the viewer would show it as an image.
	 */
	function resolveImage(name: string): string | null {
		const sibling = files.entries.find(
			(other) =>
				other.name === name &&
				other.kind !== 'folder' &&
				other.spaceId === entry.spaceId &&
				other.parentId === entry.parentId
		);
		if (!sibling || readerFor(sibling.name, sibling.mime) !== 'image') return null;
		return explorer.api.contentUrl(sibling.id);
	}

	$effect(() => {
		void attempt;
		const controller = new AbortController();
		phase = 'loading';
		heavy = false;
		const url = explorer.api.contentUrl(entry.id);
		const bytes = entry.bytes;
		(async () => {
			try {
				const [response, { renderMarkdownOffThread }] = await Promise.all([
					fetch(url, {
						credentials: 'same-origin',
						headers: { Range: rangeHeader(MAX_TEXT_BYTES) },
						signal: controller.signal
					}),
					import('#lib/markdown/render.ts')
				]);
				if (!response.ok) throw new Error(String(response.status));
				const read = await readLimited(response, MAX_TEXT_BYTES, bytes);
				if (controller.signal.aborted) return;
				empty = read.text.trim() === '';
				truncated = read.truncated;
				// micromark runs in a worker that is stopped past a time and size
				// limit: a file built to freeze the parser never freezes the tab.
				rendered = await renderMarkdownOffThread(
					read.text,
					{
						resolveImage,
						imageLabel: (alt) => viewer_markdown_image({ alt }),
						remoteImageTitle: viewer_markdown_remote_image()
					},
					controller.signal
				);
				if (controller.signal.aborted) return;
				phase = 'ready';
			} catch (error) {
				if (controller.signal.aborted) return;
				if (error instanceof Error && error.name === 'MarkdownTooHeavyError') {
					heavy = true;
					mode = 'source';
					phase = 'ready';
				} else {
					phase = 'failed';
				}
			}
		})();
		return () => controller.abort();
	});

	const MODES = [
		{ value: 'rendered', label: viewer_markdown_rendered },
		{ value: 'source', label: viewer_markdown_source }
	] as const;
</script>

<div class="flex size-full flex-col">
	<div
		role="group"
		aria-label={viewer_markdown_mode()}
		class="mx-auto mt-3 flex shrink-0 gap-1 rounded-lg bg-white/10 p-1 max-md:mt-2"
	>
		{#each MODES as option (option.value)}
			<button
				type="button"
				class="cursor-pointer rounded-md px-3 py-1 text-sm font-medium text-white/85 outline-none hover:bg-white/15 focus-visible:ring-2 focus-visible:ring-white aria-pressed:bg-white aria-pressed:text-black pointer-coarse:py-2"
				aria-pressed={mode === option.value}
				onclick={() => (mode = option.value)}
			>
				{option.label()}
			</button>
		{/each}
	</div>

	{#if heavy}
		<p
			role="status"
			class="mx-auto mt-2 shrink-0 rounded-md bg-warning-soft px-3 py-1 text-sm font-medium text-warning"
		>
			{viewer_markdown_too_heavy()}
		</p>
	{/if}

	<div class="relative min-h-0 flex-1">
		{#if mode === 'source' || heavy}
			<TextView {entry} />
		{:else if phase === 'failed'}
			<Fallback {entry} failed onretry={() => attempt++} />
		{:else if phase === 'loading'}
			<p role="status" class="grid size-full place-items-center text-sm text-white/80">
				{viewer_loading()}
			</p>
		{:else}
			<div class="mx-auto flex size-full max-w-5xl flex-col p-4 max-md:p-0">
				<div
					class="flex min-h-0 flex-1 flex-col overflow-hidden rounded-lg bg-card text-card-foreground shadow-overlay max-md:rounded-none"
				>
					{#if truncated}
						<p
							role="status"
							class="shrink-0 border-b bg-warning-soft px-4 py-2 text-sm font-medium text-warning"
						>
							{viewer_text_truncated({
								size: formatBytes(MAX_TEXT_BYTES, getLocale())
							})}
						</p>
					{/if}
					{#if empty}
						<p class="p-6 text-muted-foreground">{viewer_text_empty()}</p>
					{:else}
						<!-- A scroll area the keyboard can reach: arrows, Page Up/Down, Home/End. -->
						<!-- svelte-ignore a11y_no_noninteractive_tabindex -->
						<div
							class="min-h-0 flex-1 overflow-auto"
							role="region"
							aria-label={viewer_markdown_label({ name: entry.name })}
							tabindex="0"
						>
							<div
								class="markdown-body mx-auto max-w-3xl px-8 py-6 max-md:px-4"
								{@attach (node) => {
									node.replaceChildren(rendered?.cloneNode(true) ?? '');
								}}
							></div>
						</div>
					{/if}
				</div>
			</div>
		{/if}
	</div>
</div>
