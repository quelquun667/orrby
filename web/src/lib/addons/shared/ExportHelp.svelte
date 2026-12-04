<script lang="ts">
	import { resolve } from '$app/paths';
	import { session } from '#lib/auth/session.svelte.ts';
	import * as m from '#lib/paraglide/messages.js';

	/** The short help under an "Export" button: the import is in My account, and links to files are not exported. */
	let { id, class: className = '' }: { id: string; class?: string } = $props();
</script>

{#if session.canExport}
	<p {id} class="text-xs text-muted-foreground {className}">
		{m.addon_export_help_before()}<a
			class="underline underline-offset-2 hover:text-foreground"
			href={resolve('/(app)/account')}
		>
			{m.addon_export_help_link()}
		</a>{m.addon_export_help_after()}
	</p>
{/if}
