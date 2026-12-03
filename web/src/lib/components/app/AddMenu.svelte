<script lang="ts">
	import PlusIcon from '@lucide/svelte/icons/plus';
	import { action_add } from '#lib/paraglide/messages.js';
	import Deferred from './Deferred.svelte';
	import { openOnArrows } from './menu-keys.ts';

	/*
	 * The round "+" button of the phone explorer (files, folder, new folder).
	 * The menu behind it (bits-ui's dropdown) is fetched once the first screen is
	 * drawn: until then this is a plain button, and pressing it fetches the menu
	 * now and opens it on arrival.
	 */
</script>

<Deferred load={() => import('./AddMenuFull.svelte')}>
	{#snippet fallback(ask)}
		<button
			type="button"
			aria-haspopup="menu"
			aria-expanded="false"
			aria-label={action_add()}
			class="fixed right-4 bottom-5 z-30 grid size-14 cursor-pointer place-items-center rounded-xl bg-primary text-primary-foreground shadow-overlay transition-transform duration-(--duration-base) ease-spring active:scale-[0.94] motion-reduce:transition-none"
			onclick={ask}
			onkeydown={openOnArrows(ask)}
		>
			<PlusIcon
				class="size-[26px] transition-transform duration-(--duration-base) ease-out motion-reduce:transition-none"
				strokeWidth={2}
				aria-hidden="true"
			/>
		</button>
	{/snippet}
</Deferred>
