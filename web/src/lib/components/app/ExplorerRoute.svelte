<script lang="ts">
	import { page } from '$app/state';
	import { explorerPlace } from '#lib/files/place.ts';
	import ExplorerPage from './ExplorerPage.svelte';

	/*
	 * The explorer of the route on screen, drawn by the app layout for all the
	 * explorer routes (#199). The place is read here, in the routes' chunk,
	 * not in the layout, which the opening loads. ExplorerPage compares it
	 * field by field, so another page of the same place does not open it again.
	 */
	const place = $derived(explorerPlace(page.route.id, page.params));
</script>

{#if place}<ExplorerPage {...place} />{/if}
