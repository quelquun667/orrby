<script lang="ts">
	import * as Tooltip from '#lib/components/ui/tooltip/index.ts';
	import SharedPage from './SharedPage.svelte';

	// The page's icon buttons need the tooltip provider the app layout puts above it.
</script>

<Tooltip.Provider>
	<SharedPage />
</Tooltip.Provider>
