<script lang="ts">
	import ChevronDownIcon from '@lucide/svelte/icons/chevron-down';
	import { buttonVariants } from '#lib/components/ui/button/index.ts';
	import { action_send_more } from '#lib/paraglide/messages.js';
	import type { UploadTarget } from '#lib/upload/index.ts';
	import Deferred from './Deferred.svelte';
	import { openOnArrows } from './menu-keys.ts';

	/*
	 * Next to the "Upload" button: the other ways to upload, files or a whole
	 * folder (recreated with everything under it). `target` is where they go:
	 * the folder on screen when it is left out. The menu (bits-ui's dropdown) is
	 * fetched once the first screen is drawn: until then this is a plain button,
	 * and pressing it fetches the menu now and opens it on arrival.
	 */
	let {
		target,
		disabled = false,
		describedby,
		class: className = ''
	}: {
		target?: UploadTarget | null;
		disabled?: boolean;
		describedby?: string;
		class?: string;
	} = $props();
</script>

<Deferred
	load={() => import('./SendMenuFull.svelte')}
	props={{ target, disabled, describedby, class: className }}
>
	{#snippet fallback(ask)}
		<button
			type="button"
			{disabled}
			aria-haspopup="menu"
			aria-expanded="false"
			aria-label={action_send_more()}
			aria-describedby={disabled ? describedby : undefined}
			class={buttonVariants({ variant: 'secondary', size: 'icon' }) + ' ' + className}
			onclick={ask}
			onkeydown={openOnArrows(ask)}
		>
			<ChevronDownIcon class="size-[18px]" aria-hidden="true" />
		</button>
	{/snippet}
</Deferred>
