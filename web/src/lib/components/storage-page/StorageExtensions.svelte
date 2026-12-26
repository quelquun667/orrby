<script lang="ts">
	import type { ExtensionUsage } from '#lib/api/types.ts';
	import { Button } from '#lib/components/ui/button/index.ts';
	import { formatBytes } from '#lib/i18n/format.ts';
	import { getLocale } from '#lib/i18n/locale.ts';
	import * as m from '#lib/paraglide/messages.js';
	import { extensionTotals, formatShare, share } from '#lib/storage/page-model.ts';

	/*
	 * The room each file extension takes, most first, with its share of what
	 * the files hold. An extension filters the biggest files on it (a
	 * second click, or the filter's own button, lifts it).
	 */
	let {
		extensions,
		selected,
		onselect
	}: {
		extensions: ExtensionUsage[];
		selected: string | null;
		onselect: (extension: string | null) => void;
	} = $props();

	const LIMIT = 8;
	let expanded = $state(false);
	const locale = $derived(getLocale());
	const totals = $derived(extensionTotals(extensions));
	const shown = $derived(expanded ? extensions : extensions.slice(0, LIMIT));
	const percent = (part: number) => formatShare(part, totals.bytes, locale, 1);
	const label = (extension: string) => (extension === '' ? m.stp_ext_none() : `.${extension}`);
</script>

<table aria-label={m.stp_ext_list()} class="w-full border-separate border-spacing-y-0.5">
	<thead class="max-md:sr-only">
		<tr class="h-8 text-sm text-muted-foreground">
			<th scope="col" class="px-2.5 text-start font-medium">{m.stp_col_ext()}</th>
			<th scope="col" class="px-2 text-end font-medium">{m.stp_col_files()}</th>
			<th scope="col" class="px-2 text-end font-medium">{m.col_size()}</th>
			<th scope="col" class="px-2 text-start font-medium max-sm:hidden">
				{m.stp_col_share()}
			</th>
		</tr>
	</thead>
	<tbody>
		{#each shown as row (row.extension)}
			{const active = $derived(selected === row.extension)}
			<tr
				class={['h-11 hover:bg-accent', active && 'bg-primary-soft hover:bg-primary-soft']}
				data-extension={row.extension}
			>
				<th scope="row" class="rounded-s-md px-2.5 text-start font-medium">
					<button
						type="button"
						class="cursor-pointer font-medium"
						aria-pressed={active}
						onclick={() => onselect(active ? null : row.extension)}
					>
						{label(row.extension)}
					</button>
				</th>
				<td class="px-2 text-end text-sm tabular-nums">
					{row.files.toLocaleString(locale)}
				</td>
				<td class="px-2 text-end text-sm whitespace-nowrap tabular-nums">
					{formatBytes(row.bytes, locale)}
				</td>
				<td class="rounded-e-md px-2 max-sm:hidden">
					<span class="flex items-center gap-3">
						<span
							class="h-1.5 w-full max-w-40 overflow-hidden rounded-full bg-border-strong"
						>
							<span
								class="block h-full rounded-full bg-primary"
								style:width={`${share(row.bytes, totals.bytes) * 100}%`}
							></span>
						</span>
						<span class="w-14 text-end text-sm text-muted-foreground tabular-nums">
							{percent(row.bytes)}
						</span>
					</span>
				</td>
			</tr>
		{/each}
	</tbody>
	<tfoot>
		<tr class="h-11 text-sm font-semibold">
			<th scope="row" class="px-2.5 text-start font-semibold">{m.stp_total()}</th>
			<td class="px-2 text-end tabular-nums">{totals.files.toLocaleString(locale)}</td>
			<td class="px-2 text-end whitespace-nowrap tabular-nums">
				{formatBytes(totals.bytes, locale)}
			</td>
			<td class="max-sm:hidden"></td>
		</tr>
	</tfoot>
</table>
{#if extensions.length > LIMIT}
	<div class="mt-1 flex md:px-2.5">
		<Button variant="link" class="px-0" onclick={() => (expanded = !expanded)}>
			{expanded ? m.stp_show_less() : m.stp_show_more({ count: extensions.length - LIMIT })}
		</Button>
	</div>
{/if}
