<script lang="ts">
	import DownloadIcon from '@lucide/svelte/icons/download';
	import ArrowRightLeftIcon from '@lucide/svelte/icons/arrow-right-left';
	import StarIcon from '@lucide/svelte/icons/star';
	import StarOffIcon from '@lucide/svelte/icons/star-off';
	import CopyIcon from '@lucide/svelte/icons/copy';
	import MoveIcon from '@lucide/svelte/icons/folder-input';
	import ScissorsIcon from '@lucide/svelte/icons/scissors';
	import Trash2Icon from '@lucide/svelte/icons/trash-2';
	import XIcon from '@lucide/svelte/icons/x';
	import { canOfferConvert, startConvert } from '#lib/addons/convert/menu.ts';
	import { session } from '#lib/auth/session.svelte.ts';
	import { Button } from '#lib/components/ui/button/index.ts';
	import PasteBar from './PasteBar.svelte';
	import { clipboard } from '#lib/files/clipboard.svelte.ts';
	import { canCopyEntries } from '#lib/files/clipboard.ts';
	import { downloadZip, trashMany } from '#lib/files/actions-gate.ts';
	import { startMove, toggleFavorite } from '#lib/files/quick-actions.ts';
	import { explorer, files } from '#lib/files/explorer.svelte.ts';
	import {
		action_download,
		action_move_to,
		action_trash,
		clip_menu_copy,
		clip_menu_cut,
		convert_action,
		favorites_add,
		favorites_remove,
		selection_bar_label,
		selection_clear,
		selection_count
	} from '#lib/paraglide/messages.js';

	/*
	 * Appears above the list when two or more rows are picked: how many, and
	 * what can be done to all of them (the rows the search hides are not counted): download
	 * them as one zip, star, trash, or let go.
	 */
	const count = $derived(files.targets.length);
	// From the Convert component: every picked row is a picture, a video or a sound of one family.
	const convertible = $derived(canOfferConvert(files.targets, session.addons));
	// Unstar when every picked row is starred already; star them all otherwise.
	const allStarred = $derived(files.targets.every((entry) => entry.starred));
</script>

{#if files.multiple}
	<div
		role="region"
		aria-label={selection_bar_label()}
		class="ui-enter mb-2 flex min-h-12 items-center gap-2 rounded-lg bg-primary-soft px-3 md:mx-2.5"
	>
		<span class="flex-1 truncate font-semibold" role="status">
			{selection_count({ count })}
		</span>
		<Button
			variant="ghost"
			class="max-md:h-11"
			onclick={() => void toggleFavorite(files.targets)}
		>
			{#if allStarred}
				<StarOffIcon aria-hidden="true" />
				<span class="max-md:sr-only">{favorites_remove()}</span>
			{:else}
				<StarIcon aria-hidden="true" />
				<span class="max-md:sr-only">{favorites_add()}</span>
			{/if}
		</Button>
		<Button
			variant="ghost"
			class="max-md:h-11"
			onclick={() => void downloadZip(files.targets.map((entry) => entry.id))}
		>
			<DownloadIcon aria-hidden="true" />
			<span class="max-md:sr-only">{action_download()}</span>
		</Button>
		{#if convertible && explorer.mayChange}
			<Button
				variant="ghost"
				class="max-md:h-11"
				onclick={() => void startConvert(files.targets)}
			>
				<ArrowRightLeftIcon aria-hidden="true" />
				<span class="max-md:sr-only">{convert_action()}</span>
			</Button>
		{/if}
		{#if explorer.mayChange && count > 0}
			<Button
				variant="ghost"
				class="max-md:h-11"
				onclick={() =>
					startMove(
						files.targets[0].id,
						files.targets.map((entry) => entry.id)
					)}
			>
				<MoveIcon aria-hidden="true" />
				<span class="max-md:sr-only">{action_move_to()}</span>
			</Button>
		{/if}
		<Button
			variant="ghost"
			class="max-md:h-11"
			disabled={!canCopyEntries(files.targets, explorer.access)}
			onclick={() => clipboard.copy(files.targets)}
		>
			<CopyIcon aria-hidden="true" />
			<span class="max-md:sr-only">{clip_menu_copy()}</span>
		</Button>
		{#if explorer.mayChange && count > 0}
			<Button
				variant="ghost"
				class="max-md:h-11"
				onclick={() => clipboard.cut(files.targets)}
			>
				<ScissorsIcon aria-hidden="true" />
				<span class="max-md:sr-only">{clip_menu_cut()}</span>
			</Button>
		{/if}
		{#if explorer.mayChange}
			<Button
				variant="ghost"
				class="max-md:h-11"
				onclick={() => void trashMany(files.targets.map((entry) => entry.id))}
			>
				<Trash2Icon aria-hidden="true" />
				{action_trash()}
			</Button>
		{/if}
		<Button
			variant="ghost"
			size="icon"
			class="max-md:size-11"
			aria-label={selection_clear()}
			onclick={() => files.clearChecked()}
		>
			<XIcon aria-hidden="true" />
		</Button>
	</div>
{:else}
	<PasteBar />
{/if}
