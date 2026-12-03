<script lang="ts">
	import type { PageProps } from './$types';

	/* The root component of the component's screens, chosen by the registry (web/src/lib/addons). */
	let { data }: PageProps = $props();
	const Screen = $derived(data.screen);
</script>

<Screen rest={data.rest} />
