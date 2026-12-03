<script lang="ts" module>
	import {
		notes_preview_empty,
		viewer_markdown_image,
		viewer_markdown_remote_image,
		viewer_markdown_too_heavy
	} from '#lib/paraglide/messages.js';

	/*
	 * The rendered view of a note: the text goes through the same safe
	 * Markdown engine as the preview of a .md file (`#lib/markdown`): no
	 * script, no raw HTML, no `javascript:` link, no remote image. It is
	 * loaded when the view opens and runs in a worker that is stopped past a
	 * time and size limit.
	 */
	export type Render = (source: string, signal: AbortSignal) => Promise<DocumentFragment>;

	/** The engine of the app, imported only when a note is previewed. */
	export const renderNote: Render = async (source, signal) => {
		const { renderMarkdownOffThread } = await import('#lib/markdown/render.ts');
		return renderMarkdownOffThread(
			source,
			{
				resolveImage: () => null,
				imageLabel: (alt) => viewer_markdown_image({ alt }),
				remoteImageTitle: viewer_markdown_remote_image()
			},
			signal
		);
	};
</script>

<script lang="ts">
	import '#lib/markdown/markdown-body.css';
	let { source, render = renderNote }: { source: string; render?: Render } = $props();

	let fragment = $state.raw<DocumentFragment | null>(null);
	let heavy = $state(false);
	let failed = $state(false);

	$effect(() => {
		const text = source;
		const controller = new AbortController();
		// A short wait: typing in the other view does not render each letter.
		const timer = setTimeout(async () => {
			try {
				const result = await render(text, controller.signal);
				if (controller.signal.aborted) return;
				fragment = result;
				heavy = false;
				failed = false;
			} catch (error) {
				if (controller.signal.aborted) return;
				heavy = error instanceof Error && error.name === 'MarkdownTooHeavyError';
				failed = !heavy;
			}
		}, 150);
		return () => {
			clearTimeout(timer);
			controller.abort();
		};
	});
</script>

{#if heavy || failed}
	<p
		role="status"
		class="mb-3 rounded-md bg-warning-soft px-3 py-2 text-sm font-medium text-warning"
	>
		{viewer_markdown_too_heavy()}
	</p>
	<pre class="font-mono text-sm break-words whitespace-pre-wrap">{source}</pre>
{:else if source.trim() === ''}
	<p class="text-muted-foreground">{notes_preview_empty()}</p>
{:else}
	<div
		class="markdown-body"
		data-slot="note-rendered"
		{@attach (node) => {
			node.replaceChildren(fragment?.cloneNode(true) ?? '');
		}}
	></div>
{/if}
