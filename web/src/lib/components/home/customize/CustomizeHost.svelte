<script lang="ts">
	import ArrowDownIcon from '@lucide/svelte/icons/arrow-down';
	import ArrowUpIcon from '@lucide/svelte/icons/arrow-up';
	import { toast } from 'svelte-sonner';
	import type { HomeLayout } from '#lib/api/types.ts';
	import { Button } from '#lib/components/ui/button/index.ts';
	import * as Sheet from '#lib/components/ui/sheet/index.ts';
	import Switch from '#lib/components/ui/switch/switch.svelte';
	import { pending } from '#lib/forms/pending.svelte.ts';
	import SaveBar from '#lib/forms/SaveBar.svelte';
	import type { LayoutDraft } from '#lib/home/customize.svelte.ts';
	import { canMove } from '#lib/home/customize.ts';
	import * as m from '#lib/paraglide/messages.js';
	import { moveAndFocus, moveKey } from './actions.ts';
	import {
		BLOCK_TEXT,
		CUSTOMIZE_BUTTON,
		CUSTOMIZE_TITLE,
		controlId,
		focusFirst
	} from './blocks.ts';
	import TemplateSwitch from './TemplateSwitch.svelte';

	/*
	 * What Customize keeps while the home page is open, once it was opened:
	 * the pending layout in the "Save" bar and the leave guard, what a screen
	 * reader hears, and on a phone the sheet that edits the blocks as a list.
	 * Nothing is sent before "Save".
	 */
	let {
		draft,
		editing = $bindable(),
		phone,
		onsaved
	}: {
		draft: LayoutDraft;
		editing: boolean;
		phone: boolean;
		onsaved: (layout: HomeLayout) => void;
	} = $props();

	async function save(): Promise<void> {
		const stored = await draft.save();
		if (!stored) {
			toast.error(m.home_customize_save_failed());
			return;
		}
		onsaved(stored);
		toast.success(m.home_customize_saved());
		if (editing) editing = false;
		void focusFirst(CUSTOMIZE_BUTTON);
	}

	function discard(): void {
		draft.discard();
		void focusFirst(editing && !phone ? CUSTOMIZE_TITLE : CUSTOMIZE_BUTTON);
	}

	$effect(() =>
		pending.register({
			get count() {
				return draft.count;
			},
			save,
			discard
		})
	);

	const sheetOpen = $derived(editing && phone);
</script>

<p class="sr-only" aria-live="polite">{draft.announcement}</p>

<SaveBar />

{#if phone}
	<Sheet.Root
		open={sheetOpen}
		onOpenChange={(open) => {
			if (!open) editing = false;
		}}
	>
		<Sheet.Content side="bottom" class="gap-3 px-4 pt-4 pb-5">
			<div class="flex items-start gap-3">
				<div class="min-w-0 flex-1">
					<Sheet.Title class="text-[17px] leading-snug font-bold">
						{m.home_customize_title()}
					</Sheet.Title>
					<Sheet.Description class="text-sm text-muted-foreground">
						{m.home_customize_body_phone()}
					</Sheet.Description>
				</div>
				<Button onclick={() => (editing = false)}>{m.home_customize_done()}</Button>
			</div>
			<TemplateSwitch {draft} wide />
			<ul class="m-0 flex list-none flex-col p-0">
				{#each draft.layout.blocks as block (block.id)}
					{const name = $derived(BLOCK_TEXT[block.id].name())}
					<!-- svelte-ignore a11y_no_noninteractive_element_interactions -->
					<li
						class="flex items-center gap-1 border-b py-2 last:border-b-0"
						onkeydown={(e) => moveKey(e, draft, block.id, 'all')}
					>
						<span
							class={['flex min-w-0 flex-1 flex-col', block.hidden && 'opacity-60']}
						>
							<span class="font-semibold">{name}</span>
							<span class="text-sm text-muted-foreground">
								{BLOCK_TEXT[block.id].desc()}
							</span>
						</span>
						<Button
							id={controlId(block.id, 'up')}
							variant="ghost"
							size="icon"
							aria-label={m.home_block_up_label({ name })}
							disabled={!canMove(draft.layout, block.id, -1, 'all')}
							onclick={() =>
								moveAndFocus(draft, block.id, -1, 'all', controlId(block.id, 'up'))}
						>
							<ArrowUpIcon aria-hidden="true" />
						</Button>
						<Button
							id={controlId(block.id, 'down')}
							variant="ghost"
							size="icon"
							aria-label={m.home_block_down_label({ name })}
							disabled={!canMove(draft.layout, block.id, 1, 'all')}
							onclick={() =>
								moveAndFocus(
									draft,
									block.id,
									1,
									'all',
									controlId(block.id, 'down')
								)}
						>
							<ArrowDownIcon aria-hidden="true" />
						</Button>
						<Switch
							id={controlId(block.id, 'show')}
							class="ml-2"
							aria-label={m.home_block_show_label({ name })}
							checked={!block.hidden}
							onCheckedChange={(on) => {
								draft.setHidden(block.id, !on);
								draft.announcement = on
									? m.home_customize_shown({ name })
									: m.home_customize_hid({ name });
							}}
						/>
					</li>
				{/each}
			</ul>
		</Sheet.Content>
	</Sheet.Root>
{/if}
