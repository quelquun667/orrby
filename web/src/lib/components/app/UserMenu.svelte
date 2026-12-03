<script lang="ts">
	import { session } from '#lib/auth/session.svelte.ts';
	import { user_menu_label } from '#lib/paraglide/messages.js';
	import Deferred from './Deferred.svelte';
	import { openOnArrows } from './menu-keys.ts';
	import UserMenuFace, { triggerClass } from './UserMenuFace.svelte';

	/*
	 * The button at the foot of the sidebar. The menu behind it (bits-ui's
	 * dropdown, about 13 KiB gzip) is fetched once the first screen is drawn:
	 * until then this is a plain button, and pressing it fetches the menu now
	 * and opens it on arrival.
	 */
	let { collapsed = false, tall = false }: { collapsed?: boolean; tall?: boolean } = $props();

	const name = $derived(session.user?.username ?? '');
</script>

<Deferred load={() => import('./UserMenuFull.svelte')} props={{ collapsed, tall }}>
	{#snippet fallback(ask)}
		<button
			type="button"
			aria-haspopup="menu"
			aria-expanded="false"
			aria-label={user_menu_label()}
			class={triggerClass(collapsed, tall)}
			onclick={ask}
			onkeydown={openOnArrows(ask)}
		>
			<UserMenuFace {name} {collapsed} />
		</button>
	{/snippet}
</Deferred>
