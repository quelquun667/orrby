<script lang="ts">
	import * as Dialog from '#lib/components/ui/dialog/index.ts';
	import { focusFirstControl } from '#lib/components/ui/dialog/focus.ts';
	import { searchHint } from '#lib/shell/keys.ts';
	import {
		clip_menu_copy,
		clip_menu_cut,
		clip_key_menu,
		clip_menu_paste,
		shortcut_clear,
		shortcut_details,
		shortcut_filter,
		shortcut_help,
		shortcut_move,
		shortcut_new_folder,
		shortcut_open,
		shortcut_parent,
		shortcut_rename,
		shortcut_search,
		shortcut_select_all,
		shortcut_trash,
		shortcut_upload,
		shortcuts_description,
		shortcuts_title
	} from '#lib/paraglide/messages.js';
	import { shell } from '#lib/shell/shell.svelte.ts';

	/*
	 * The list of shortcuts, opened by "?" or from the user menu. The keys are
	 * drawn as <kbd>; Ctrl is shown as Command on Apple platforms.
	 */
	const mac = $derived(
		typeof navigator !== 'undefined' && /mac|iphone|ipad/i.test(navigator.platform)
	);
	const mod = $derived(mac ? '⌘' : 'Ctrl');

	const rows = $derived([
		{ keys: ['↑', '↓', '←', '→'], label: shortcut_move() },
		{ keys: ['Enter'], label: shortcut_open() },
		{ keys: ['Backspace'], label: shortcut_parent() },
		{ keys: ['F2'], label: shortcut_rename() },
		{ keys: ['Delete'], label: shortcut_trash() },
		{ keys: [mod, 'A'], label: shortcut_select_all() },
		{ keys: [mod, 'C'], label: clip_menu_copy() },
		{ keys: [mod, 'X'], label: clip_menu_cut() },
		{ keys: [mod, 'V'], label: clip_menu_paste() },
		{ keys: ['Shift', 'F10'], label: clip_key_menu() },
		{ keys: ['Esc'], label: shortcut_clear() },
		{ keys: ['I'], label: shortcut_details() },
		{ keys: ['N'], label: shortcut_new_folder() },
		{ keys: ['U'], label: shortcut_upload() },
		{ keys: [searchHint(mac ? 'Mac' : '')], label: shortcut_search() },
		{ keys: ['/'], label: shortcut_filter() },
		{ keys: ['?'], label: shortcut_help() }
	]);
</script>

<Dialog.Root bind:open={shell.helpOpen}>
	<Dialog.Content onOpenAutoFocus={focusFirstControl}>
		<Dialog.Header>
			<Dialog.Title>{shortcuts_title()}</Dialog.Title>
			<Dialog.Description>{shortcuts_description()}</Dialog.Description>
		</Dialog.Header>
		<dl class="grid grid-cols-[1fr_auto] items-center gap-x-6 gap-y-2">
			{#each rows as row (row.label)}
				<dt class="text-sm">{row.label}</dt>
				<dd class="flex justify-end gap-1">
					{#each row.keys as key (key)}
						<kbd
							class="min-w-6 rounded-sm border bg-secondary px-1.5 py-0.5 text-center font-sans text-xs text-muted-foreground"
						>
							{key}
						</kbd>
					{/each}
				</dd>
			{/each}
		</dl>
	</Dialog.Content>
</Dialog.Root>
