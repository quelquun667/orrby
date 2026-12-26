<script lang="ts">
	import { textOf } from '#lib/addons/text.ts';

	/*
	 * The page of one component (Administration > Components > <name>):
	 * header, sections and its own Save bar. A skeleton for now: the page
	 * comes with the next change (owner's decision, 2026-12-26: the shared
	 * base first).
	 */
	let { id }: { id: string } = $props();
</script>

<section class="max-w-3xl" aria-labelledby="addon-page-title" data-addon-page={id}>
	<h2 id="addon-page-title" tabindex="-1" class="text-xl font-bold">
		{textOf(`addon_${id}_name`, id)}
	</h2>
</section>
