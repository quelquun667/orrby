<script lang="ts">
	import { formatBytes } from '#lib/i18n/format.ts';
	import { getLocale } from '#lib/i18n/locale.ts';
	import { explorer } from '#lib/files/explorer.svelte.ts';
	import type { FileEntry } from '#lib/files/model.ts';
	import {
		viewer_loading,
		viewer_text_empty,
		viewer_text_label,
		viewer_text_truncated
	} from '#lib/paraglide/messages.js';
	import { highlightLines, type ThemedToken } from '#lib/preview/highlight.ts';
	import { languageFor } from '#lib/preview/reader.ts';
	import { MAX_TEXT_BYTES, rangeHeader, readLimited } from '#lib/preview/text.ts';
	import Fallback from './Fallback.svelte';

	/*
	 * A text or code file as coloured text: the first MiB, read with a Range,
	 * shown as plain lines at once and coloured as soon as `shiki` is loaded.
	 * Markdown, HTML and the rest are text here: nothing in them is rendered.
	 * Every piece of text goes through Svelte, which escapes it.
	 */
	let { entry }: { entry: FileEntry } = $props();

	/** Past this many lines the colours stop: tokenizing is the slow part. */
	const COLOUR_LINES = 4000;

	let phase = $state<'loading' | 'ready' | 'failed'>('loading');
	let lines = $state.raw<string[]>([]);
	let truncated = $state(false);
	let tokens = $state.raw<ThemedToken[][]>([]);
	let attempt = $state(0);

	$effect(() => {
		void attempt;
		const controller = new AbortController();
		phase = 'loading';
		tokens = [];
		(async () => {
			try {
				const response = await fetch(explorer.api.contentUrl(entry.id), {
					credentials: 'same-origin',
					headers: { Range: rangeHeader(MAX_TEXT_BYTES) },
					signal: controller.signal
				});
				if (!response.ok) throw new Error(String(response.status));
				const read = await readLimited(response, MAX_TEXT_BYTES, entry.bytes);
				lines = read.text.split('\n');
				// A file that ends with a newline has no last, empty line.
				if (lines.length > 1 && lines[lines.length - 1] === '') lines.pop();
				truncated = read.truncated;
				phase = 'ready';
				const coloured = lines.slice(0, COLOUR_LINES).join('\n');
				const result = await highlightLines(coloured, languageFor(entry.name));
				if (!controller.signal.aborted) tokens = result;
			} catch {
				// A failed colouring leaves the plain text; only a failed read is an error.
				if (!controller.signal.aborted && phase !== 'ready') phase = 'failed';
			}
		})();
		return () => controller.abort();
	});

	const empty = $derived(phase === 'ready' && lines.length === 1 && lines[0] === '');
</script>

{#if phase === 'failed'}
	<Fallback {entry} failed onretry={() => attempt++} />
{:else if phase === 'loading'}
	<p role="status" class="grid size-full place-items-center text-sm text-white/80">
		{viewer_loading()}
	</p>
{:else}
	<div class="mx-auto flex size-full max-w-5xl flex-col p-4 max-md:p-0">
		<div
			class="viewer-code flex min-h-0 flex-1 flex-col overflow-hidden rounded-lg bg-card text-card-foreground shadow-overlay max-md:rounded-none"
		>
			{#if truncated}
				<p
					role="status"
					class="shrink-0 border-b bg-warning-soft px-4 py-2 text-sm font-medium text-warning"
				>
					{viewer_text_truncated({ size: formatBytes(MAX_TEXT_BYTES, getLocale()) })}
				</p>
			{/if}
			{#if empty}
				<p class="p-6 text-muted-foreground">{viewer_text_empty()}</p>
			{:else}
				<!-- A scroll area the keyboard can reach: arrows, Page Up/Down, Home/End. -->
				<!-- svelte-ignore a11y_no_noninteractive_tabindex -->
				<div
					class="min-h-0 flex-1 overflow-auto py-3"
					role="region"
					aria-label={viewer_text_label({ name: entry.name })}
					tabindex="0"
				>
					<pre class="viewer-lines w-max min-w-full font-mono text-[13px] leading-5"><code
							>{#each lines as line, index (index)}<span class="viewer-line"
									>{#each tokens[index] ?? [{ content: line, offset: 0 }] as token, at (at)}<span
											style:color={token.color}
											style:font-style={token.fontStyle === 1
												? 'italic'
												: undefined}>{token.content}</span
										>{/each}</span
								>{/each}</code
						></pre>
				</div>
			{/if}
		</div>
	</div>
{/if}
