<script lang="ts">
	import { renderMarkdown } from '#lib/markdown/render.ts';
	import type { Render } from './NoteRender.svelte';
	import type { NotesFiles } from './files-port.ts';
	import NotesScreen from './NotesScreen.svelte';
	import type { NotesApi } from './types';

	/*
	 * The Notes screens as the route mounts them: the open note is the
	 * address, so a click on a row changes `rest`, as the router would.
	 * jsdom has no Worker, so the safe renderer runs on this thread: same
	 * parser, same sanitiser.
	 */
	let {
		api,
		files,
		initial = '',
		onnavigate
	}: {
		api: NotesApi;
		files?: NotesFiles;
		initial?: string;
		onnavigate?: (to: string) => void;
	} = $props();

	let rest = $derived(initial);

	const render: Render = async (source) =>
		renderMarkdown(source, {
			resolveImage: () => null,
			imageLabel: (alt) => `Image: ${alt}`,
			remoteImageTitle: 'remote'
		});
</script>

<NotesScreen
	{rest}
	{api}
	{files}
	{render}
	navigate={(to) => {
		rest = to;
		onnavigate?.(to);
	}}
/>
