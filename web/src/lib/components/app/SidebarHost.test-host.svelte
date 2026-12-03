<script lang="ts">
	import * as Tooltip from '#lib/components/ui/tooltip/index.ts';
	import Sidebar from './Sidebar.svelte';

	// The sidebar needs the tooltip provider the layout puts above it.
	let { collapsed = false, drawer = false }: { collapsed?: boolean; drawer?: boolean } = $props();
</script>

<Tooltip.Provider>
	<Sidebar {collapsed} {drawer} />
</Tooltip.Provider>
