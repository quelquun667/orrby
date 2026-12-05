<script lang="ts">
	import DownloadIcon from '@lucide/svelte/icons/download';
	import EyeIcon from '@lucide/svelte/icons/eye';
	import FileIcon from '@lucide/svelte/icons/file';
	import { api } from '#lib/api/index.ts';
	import type { PublicItem } from '#lib/api/types.ts';
	import { Button } from '#lib/components/ui/button/index.ts';
	import * as m from '#lib/paraglide/messages.js';
	import ModelView from '#lib/components/preview/ModelView.svelte';
	import { deviceViewLimits } from '#lib/preview/model3d/limits.ts';
	import { previewKindOf } from '#lib/sharing/public.ts';

	/*
	 * The preview of one shared file for a visitor, with the browser's own
	 * players: a picture, a video or a sound, a PDF in its viewer, a short text.
	 * Nothing here reads the visitor's account or the app's viewer. Anything
	 * else, or a file the browser cannot show, offers the download.
	 */
	let {
		token,
		item,
		node,
		limited = false
	}: {
		token: string;
		item: PublicItem;
		/** `undefined` for the shared file itself, else the file inside a shared folder. */
		node?: string;
		/**
		 * The link has a limit of downloads, and opening a preview counts as one:
		 * nothing is fetched until the visitor asks (the thumbnail excepted).
		 */
		limited?: boolean;
	} = $props();

	const kind = $derived(previewKindOf(item.mime, item.name, item.size, deviceViewLimits()));
	const content = $derived(api.publicContentUrl(token, node ?? item.id));
	const download = $derived(api.publicDownloadUrl(token, node));
	let askedFor = $state<string | null>(null);
	const revealed = $derived(!limited || askedFor === (node ?? item.id));
	const thumbnail = $derived(
		item.thumbnail === 'ready' ? api.publicThumbnailUrl(token, node ?? item.id, 256) : null
	);

	let failed = $state(false);
	let text = $state<string | null>(null);

	$effect(() => {
		failed = false;
		text = null;
		if (kind !== 'text' || !revealed) return;
		const controller = new AbortController();
		fetch(content, { signal: controller.signal })
			.then((response) => (response.ok ? response.text() : Promise.reject(new Error('text'))))
			.then((body) => (text = body))
			.catch((error: unknown) => {
				if (!(error instanceof DOMException && error.name === 'AbortError')) failed = true;
			});
		return () => controller.abort();
	});
</script>

<div
	class="grid min-h-48 place-items-center overflow-hidden rounded-lg border border-border bg-secondary/40"
>
	{#if !revealed && kind !== 'none'}
		<div
			class="flex flex-col items-center gap-3 p-8 text-center"
			data-testid="public-preview-gate"
		>
			{#if thumbnail}
				<img
					src={thumbnail}
					alt={item.name}
					class="max-h-48 max-w-full rounded-md object-contain"
				/>
			{:else}
				<span
					class="grid size-14 place-items-center rounded-full bg-secondary text-muted-foreground"
				>
					<FileIcon class="size-6" aria-hidden="true" />
				</span>
			{/if}
			<p class="max-w-sm text-muted-foreground">{m.public_preview_counts()}</p>
			<Button type="button" variant="secondary" onclick={() => (askedFor = node ?? item.id)}>
				<EyeIcon aria-hidden="true" />
				{m.public_preview_show()}
			</Button>
		</div>
	{:else if failed || kind === 'none'}
		<div class="flex flex-col items-center gap-3 p-8 text-center">
			<span
				class="grid size-14 place-items-center rounded-full bg-secondary text-muted-foreground"
			>
				<FileIcon class="size-6" aria-hidden="true" />
			</span>
			<p class="text-muted-foreground">{m.public_no_preview()}</p>
			<Button href={download} download>
				<DownloadIcon aria-hidden="true" />
				{m.action_download()}
			</Button>
		</div>
	{:else if kind === 'image'}
		<img
			src={content}
			alt={item.name}
			class="max-h-[70dvh] max-w-full object-contain"
			onerror={() => (failed = true)}
		/>
	{:else if kind === 'video'}
		<!-- svelte-ignore a11y_media_has_caption -->
		<video
			src={content}
			controls
			preload="metadata"
			class="max-h-[70dvh] max-w-full"
			onerror={() => (failed = true)}
		></video>
	{:else if kind === 'audio'}
		<audio
			src={content}
			controls
			preload="metadata"
			class="m-6 w-full max-w-md"
			onerror={() => (failed = true)}
		></audio>
	{:else if kind === 'model'}
		<div class="relative h-[70dvh] w-full">
			<ModelView
				name={item.name}
				mime={item.mime}
				size={item.size}
				contentUrl={content}
				relatedUrl={(path) => api.publicRelatedUrl(token, node ?? item.id, path)}
				downloadUrl={download}
			/>
		</div>
	{:else if text !== null}
		<pre
			class="max-h-[70dvh] w-full overflow-auto p-4 text-sm leading-relaxed [overflow-wrap:anywhere] whitespace-pre-wrap">{text}</pre>
	{:else}
		<p class="p-8 text-muted-foreground" role="status">{m.viewer_loading()}</p>
	{/if}
</div>
