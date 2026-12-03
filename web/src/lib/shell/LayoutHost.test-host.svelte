<script lang="ts">
	import * as Tooltip from '#lib/components/ui/tooltip/index.ts';
	import Layout from '../../routes/(app)/+layout.svelte';
	import { createRawSnippet } from 'svelte';

	// The app layout needs the tooltip provider the root layout puts above it.
	const children = createRawSnippet(() => ({ render: () => '<div></div>' }));
</script>

<Tooltip.Provider>
	<Layout {children} />
</Tooltip.Provider>
