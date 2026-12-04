<script lang="ts">
	import DownloadIcon from '@lucide/svelte/icons/download';
	import { API_BASE } from '#lib/api/client.ts';
	import { session } from '#lib/auth/session.svelte.ts';
	import { Button } from '#lib/components/ui/button/index.ts';
	import * as m from '#lib/paraglide/messages.js';

	/*
	 * "Export" of a component (1.3): a direct link to GET /addons/<id>/export.
	 * The browser downloads the file and keeps the name the server gives it
	 * (`Content-Disposition`); nothing is asked. Hidden when the server turned
	 * the exports off (`session.canExport`, from GET /auth/me). The short help
	 * is `ExportHelp`, which the screen puts under its toolbar.
	 */
	let {
		addon,
		helpId,
		iconOnly = false
	}: {
		addon: 'notes' | 'calendar' | 'reminders';
		helpId?: string;
		iconOnly?: boolean;
	} = $props();
</script>

{#if session.canExport}
	<Button
		variant="ghost"
		size={iconOnly ? 'icon' : 'sm'}
		aria-label={iconOnly ? m.addon_export_button() : undefined}
		title={iconOnly ? m.addon_export_button() : undefined}
		href={`${API_BASE}/addons/${addon}/export`}
		download
		data-sveltekit-reload
		aria-describedby={helpId}
		data-export={addon}
	>
		<DownloadIcon aria-hidden="true" />
		{#if !iconOnly}<span class="max-sm:sr-only">{m.addon_export_button()}</span>{/if}
	</Button>
{/if}
