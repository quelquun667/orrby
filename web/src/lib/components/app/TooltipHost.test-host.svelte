<script lang="ts">
	import * as Tooltip from '#lib/components/ui/tooltip/index.ts';
	import DesktopTopBar from './DesktopTopBar.svelte';

	// The explorer's bar needs the tooltip provider the layout puts above it.
</script>

<Tooltip.Provider>
	<DesktopTopBar />
</Tooltip.Provider>
