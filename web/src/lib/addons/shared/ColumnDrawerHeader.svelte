<script lang="ts">
	import XIcon from '@lucide/svelte/icons/x';
	import * as Sheet from '#lib/components/ui/sheet/index.ts';
	import * as m from '#lib/paraglide/messages.js';

	/*
	 * The top of the drawer that holds the column of calendars or of lists on a
	 * phone: a visible title and a cross, so the drawer says what it is and
	 * closes without a tap on the greyed backdrop.
	 */
	let { title }: { title: string } = $props();
</script>

<div class="flex items-center gap-2 border-b px-3 py-2" data-slot="drawer-header">
	<Sheet.Title class="flex-1 text-base font-bold">{title}</Sheet.Title>
	<Sheet.Close
		class="grid size-9 shrink-0 cursor-pointer place-items-center rounded-md text-muted-foreground hover:bg-accent hover:text-foreground pointer-coarse:size-11 [&_svg]:pointer-events-none [&_svg]:size-4"
		aria-label={m.action_close()}
	>
		<XIcon aria-hidden="true" />
	</Sheet.Close>
</div>
