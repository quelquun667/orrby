<script module lang="ts">
	import ExplorerRoute from '#lib/components/app/ExplorerRoute.svelte';
	import { explorerHost } from '#lib/files/explorer-host.svelte.ts';

	// The app layout draws the explorer for every explorer route, so it stays on screen from one folder to the next (#199).
	explorerHost.page = ExplorerRoute;
</script>
