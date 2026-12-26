<script lang="ts">
	import { changedText, type ChangedField } from '#lib/forms/changed-fields.ts';

	/*
	 * Under a changed field of a settings form: "Modified: 60 before. Applied
	 * when you save." A secret says "Modified" alone (no `before`).
	 */
	let { field, name }: { field: ChangedField | undefined; name: string } = $props();
</script>

{#if field}
	<p class="text-sm font-medium text-primary-ink" data-changed={name}>
		{changedText(field)}
	</p>
{/if}
