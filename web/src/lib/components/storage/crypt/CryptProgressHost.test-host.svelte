<script lang="ts">
	import { untrack } from 'svelte';
	import type { FilesEncryption } from '#lib/api/types.ts';
	import CryptProgress from './CryptProgress.svelte';

	/* The pass, and a button that pauses it from outside, as the page does after an answer. */
	let { start, paused }: { start: FilesEncryption; paused: FilesEncryption } = $props();
	let encryption = $state(untrack(() => start));
	const noop = () => {};
</script>

<button data-testid="flip" onclick={() => (encryption = paused)}>Pause from outside</button>
<CryptProgress
	{encryption}
	onupdate={noop}
	onpause={noop}
	onresume={noop}
	onretry={noop}
	ondisable={noop}
	onapprove={noop}
	onagain={noop}
/>
