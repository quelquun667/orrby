<script lang="ts">
	import FileIcon from '#lib/components/app/FileIcon.svelte';
	import { viewer_loading, viewer_media_label } from '#lib/paraglide/messages.js';
	import { isSoundOnly, mediaFailure } from '#lib/preview/media.ts';
	import type { FileEntry } from '#lib/files/model.ts';

	/*
	 * A video or a sound, in the browser's own player with its native controls.
	 * The file is streamed from the content route (which answers Range, so a
	 * seek asks only for the part it needs). When the browser cannot play it
	 * (a codec it does not have, a video track it cannot decode) `onfail` says
	 * why and the viewer shows the download card in its place. A "video" with
	 * no picture but a duration (a voice note in WebM or MP4: the server cannot
	 * tell from the header) plays in the sound card instead. The arrows belong
	 * to the player while it has the focus (seek, volume): the viewer moves to
	 * the neighbour with them otherwise, and with Page Up and Page Down.
	 */
	let {
		entry,
		kind,
		src,
		poster = null,
		onfail
	}: {
		entry: FileEntry;
		kind: 'video' | 'audio';
		src: string;
		poster?: string | null;
		onfail: (reason: 'unsupported' | 'network') => void;
	} = $props();

	let player = $state<HTMLVideoElement | HTMLAudioElement | null>(null);
	let ready = $state(false);
	// A file served as a video that holds only sound: shown as a sound.
	let soundOnly = $state(false);
	const shown = $derived(soundOnly ? 'audio' : kind);

	$effect(() => {
		const element = player;
		if (!element) return;
		// Leaving the file (the next one, the close) stops the sound and the
		// download of the rest at once, not when the page is cleaned up.
		return () => {
			element.pause();
			element.removeAttribute('src');
			element.load();
		};
	});

	function onerror() {
		onfail(mediaFailure(player?.error?.code ?? 0));
	}

	function onloadedmetadata() {
		ready = true;
		if (shown !== 'video' || !(player instanceof HTMLVideoElement)) return;
		// No picture: either there is none (a recording in WebM or MP4, which
		// plays as sound), or the browser cannot decode it (HEVC in a build
		// without it) and nothing is left to play, so the download is offered.
		if (player.videoWidth === 0) {
			if (isSoundOnly(player.videoWidth, player.duration)) {
				ready = false;
				soundOnly = true;
			} else {
				onfail('unsupported');
			}
		}
	}
</script>

{#if shown === 'video'}
	<div class="grid size-full place-items-center p-0 md:p-4">
		<!-- A video has no captions to give: the file is the user's own, and subtitles are out of scope. -->
		<!-- svelte-ignore a11y_media_has_caption -->
		<video
			bind:this={player}
			class="max-h-full max-w-full bg-black outline-none"
			controls
			playsinline
			preload="metadata"
			{src}
			poster={poster ?? undefined}
			aria-label={viewer_media_label({ name: entry.name })}
			{onerror}
			{onloadedmetadata}
		></video>
	</div>
{:else}
	<div class="grid size-full place-items-center p-6">
		<div
			class="flex w-full max-w-md flex-col items-center gap-5 rounded-xl bg-card p-8 text-card-foreground shadow-overlay"
		>
			<FileIcon kind={entry.kind} class="rounded-2xl size-24" iconClass="size-10" />
			<p class="max-w-full text-center text-lg font-bold break-all">{entry.name}</p>
			<audio
				bind:this={player}
				class="w-full"
				controls
				preload="metadata"
				{src}
				aria-label={viewer_media_label({ name: entry.name })}
				{onerror}
				{onloadedmetadata}
			></audio>
			{#if !ready}
				<p class="text-sm text-muted-foreground" role="status">{viewer_loading()}</p>
			{/if}
		</div>
	</div>
{/if}
