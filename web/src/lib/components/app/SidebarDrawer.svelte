<script lang="ts">
	import * as Sheet from '#lib/components/ui/sheet/index.ts';
	import { nav_main_label } from '#lib/paraglide/messages.js';
	import { shell } from '#lib/shell/shell.svelte.ts';
	import Sidebar from './Sidebar.svelte';

	/*
	 * The phone's navigation drawer: the sidebar in a sheet. Its code (the
	 * dialog machinery of bits-ui) is not needed for the first screen, so the
	 * shell fetches it once the page is drawn (see Deferred). It reads its
	 * open state from `shell.drawerOpen`, so a press on the menu button that
	 * comes before the code arrives opens it on arrival.
	 */
</script>

<Sheet.Root bind:open={shell.drawerOpen}>
	<Sheet.Content side="left" class="px-0">
		<Sheet.Title class="sr-only">{nav_main_label()}</Sheet.Title>
		<Sheet.Description class="sr-only">{nav_main_label()}</Sheet.Description>
		<Sidebar drawer onnavigate={() => (shell.drawerOpen = false)} />
	</Sheet.Content>
</Sheet.Root>
