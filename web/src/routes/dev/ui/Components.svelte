<script lang="ts">
	import CopyIcon from '@lucide/svelte/icons/copy';
	import CircleAlertIcon from '@lucide/svelte/icons/circle-alert';
	import DownloadIcon from '@lucide/svelte/icons/download';
	import EllipsisIcon from '@lucide/svelte/icons/ellipsis';
	import FolderIcon from '@lucide/svelte/icons/folder';
	import PencilIcon from '@lucide/svelte/icons/pencil';
	import PlusIcon from '@lucide/svelte/icons/plus';
	import Share2Icon from '@lucide/svelte/icons/share-2';
	import Trash2Icon from '@lucide/svelte/icons/trash-2';
	import { toast } from 'svelte-sonner';
	import { Button, BUTTON_VARIANTS, buttonVariants } from '#lib/components/ui/button/index.ts';
	import { Input } from '#lib/components/ui/input/index.ts';
	import * as Dialog from '#lib/components/ui/dialog/index.ts';
	import * as DropdownMenu from '#lib/components/ui/dropdown-menu/index.ts';
	import * as ContextMenu from '#lib/components/ui/context-menu/index.ts';
	import * as Tooltip from '#lib/components/ui/tooltip/index.ts';
	import * as Tabs from '#lib/components/ui/tabs/index.ts';
	import { Progress } from '#lib/components/ui/progress/index.ts';
	import { Skeleton } from '#lib/components/ui/skeleton/index.ts';

	// Demo-only English text: the components themselves carry no user-facing text.

	const FOCUS = 'outline-2 outline-offset-2 outline-ring';

	let loading = $state(false);
	let name = $state('Holiday photos');
	let progress = $state(35);
	let tab = $state('files');
	let showHidden = $state(false);
	let sort = $state('name');
	let ctxShowHidden = $state(true);
	let ctxSort = $state('date');

	function startLoading() {
		loading = true;
		setTimeout(() => (loading = false), 1800);
	}

	function deleteWithUndo() {
		toast('Deleted 3 files', {
			duration: 5000,
			action: { label: 'Undo', onClick: () => toast.success('Restored') }
		});
	}

	const cell = 'flex flex-col items-start gap-2';
	const label = 'text-xs text-muted-foreground';
	const section = 'rounded-xl bg-card p-6';
</script>

<section class={section} aria-labelledby="buttons">
	<h2 id="buttons" class="text-lg font-semibold">Button</h2>
	<p class="mt-1 text-sm text-muted-foreground">
		Five variants, three sizes. Touch screens get 44 px. Red is for delete only. The focus
		column shows the keyboard ring; press Tab to see the real one.
	</p>
	<div class="mt-5 overflow-x-auto">
		<table class="w-full min-w-[40rem] border-separate border-spacing-y-3 text-left">
			<thead>
				<tr class="text-xs text-muted-foreground">
					<th class="pe-3 font-normal">Variant</th>
					<th class="pe-3 font-normal">Default</th>
					<th class="pe-3 font-normal">Small</th>
					<th class="pe-3 font-normal">Icon</th>
					<th class="pe-3 font-normal">Disabled</th>
					<th class="pe-3 font-normal">Loading</th>
					<th class="font-normal">Focus</th>
				</tr>
			</thead>
			<tbody>
				{#each BUTTON_VARIANTS as variant (variant)}
					<tr>
						<th class="pe-3 text-sm font-semibold capitalize">{variant}</th>
						<td class="pe-3"><Button {variant}>Share</Button></td>
						<td class="pe-3"><Button {variant} size="sm">Share</Button></td>
						<td class="pe-3">
							<Button {variant} size="icon" aria-label="Share"><Share2Icon /></Button>
						</td>
						<td class="pe-3"><Button {variant} disabled>Share</Button></td>
						<td class="pe-3"><Button {variant} loading>Share</Button></td>
						<td><Button {variant} class={FOCUS}>Share</Button></td>
					</tr>
				{/each}
			</tbody>
		</table>
	</div>
	<div class="mt-5 flex flex-wrap items-end gap-6">
		<div class={cell}>
			<span class={label}>With an icon</span>
			<Button><PlusIcon /> New folder</Button>
		</div>
		<div class={cell}>
			<span class={label}>Destructive with an icon</span>
			<Button variant="destructive"><Trash2Icon /> Delete</Button>
		</div>
		<div class={cell}>
			<span class={label}>Loading, press it (keeps its width)</span>
			<Button {loading} onclick={startLoading}>Upload</Button>
		</div>
		<div class={cell}>
			<span class={label}>As a link</span>
			<Button href="#buttons" variant="secondary">Back to the top</Button>
		</div>
	</div>
</section>

<section class={section} aria-labelledby="inputs">
	<h2 id="inputs" class="text-lg font-semibold">Input</h2>
	<p class="mt-1 text-sm text-muted-foreground">
		A filled field with a 1 px boundary that reaches 3:1. The ring marks focus; the error state
		adds an icon and a message, not colour alone.
	</p>
	<div class="mt-5 grid gap-5 sm:grid-cols-2">
		<div class={cell + ' w-full'}>
			<label for="in-default" class={label}>Default, with a placeholder</label>
			<Input id="in-default" placeholder="Folder name" />
		</div>
		<div class={cell + ' w-full'}>
			<label for="in-value" class={label}>With a value (bound)</label>
			<Input id="in-value" bind:value={name} />
		</div>
		<div class={cell + ' w-full'}>
			<label for="in-focus" class={label}>Keyboard focus (forced)</label>
			<Input id="in-focus" value="Focused" class="border-ring ring-[3px] ring-ring/40" />
		</div>
		<div class={cell + ' w-full'}>
			<label for="in-disabled" class={label}>Disabled</label>
			<Input id="in-disabled" value="Read only for now" disabled />
		</div>
		<div class={cell + ' w-full'}>
			<label for="in-error" class={label}>Error</label>
			<Input id="in-error" value="a/b" aria-invalid="true" aria-describedby="in-error-msg" />
			<p id="in-error-msg" class="flex items-center gap-1.5 text-sm text-destructive">
				<CircleAlertIcon class="size-4 shrink-0" /> A name cannot contain a slash.
			</p>
		</div>
		<div class={cell + ' w-full'}>
			<label for="in-file" class={label}>File</label>
			<Input id="in-file" type="file" />
		</div>
	</div>
</section>

<div class="grid gap-6 md:grid-cols-2">
	<section class={section} aria-labelledby="dialog">
		<h2 id="dialog" class="text-lg font-semibold">Dialog</h2>
		<p class="mt-1 text-sm text-muted-foreground">
			Scales and fades in, closes faster. Focus is trapped, Escape closes, focus returns to
			the button.
		</p>
		<div class="mt-5 flex flex-wrap gap-3">
			<Dialog.Root>
				<Dialog.Trigger class={buttonVariants({ variant: 'primary' })}>
					<PlusIcon /> New folder
				</Dialog.Trigger>
				<Dialog.Content>
					<Dialog.Header>
						<Dialog.Title>New folder</Dialog.Title>
						<Dialog.Description>
							It is created in the current folder.
						</Dialog.Description>
					</Dialog.Header>
					<label for="dlg-name" class="text-sm font-semibold">Name</label>
					<Input id="dlg-name" placeholder="Folder name" />
					<Dialog.Footer>
						<Dialog.Close class={buttonVariants({ variant: 'ghost' })}>
							Cancel
						</Dialog.Close>
						<Dialog.Close class={buttonVariants({ variant: 'primary' })}>
							Create
						</Dialog.Close>
					</Dialog.Footer>
				</Dialog.Content>
			</Dialog.Root>

			<Dialog.Root>
				<Dialog.Trigger class={buttonVariants({ variant: 'secondary' })}>
					<Trash2Icon /> Delete
				</Dialog.Trigger>
				<Dialog.Content closeLabel="Close the dialog">
					<Dialog.Header>
						<Dialog.Title>Delete 3 files?</Dialog.Title>
						<Dialog.Description>
							They stay in the trash for 30 days, then they are purged.
						</Dialog.Description>
					</Dialog.Header>
					<Dialog.Footer>
						<Dialog.Close class={buttonVariants({ variant: 'ghost' })}>
							Cancel
						</Dialog.Close>
						<Dialog.Close class={buttonVariants({ variant: 'destructive' })}>
							Delete
						</Dialog.Close>
					</Dialog.Footer>
				</Dialog.Content>
			</Dialog.Root>
		</div>
	</section>

	<section class={section} aria-labelledby="tooltip">
		<h2 id="tooltip" class="text-lg font-semibold">Tooltip</h2>
		<p class="mt-1 text-sm text-muted-foreground">
			Opens on hover or keyboard focus. It names icon-only buttons.
		</p>
		<div class="mt-5 flex flex-wrap gap-3">
			{#each [{ icon: DownloadIcon, text: 'Download' }, { icon: Share2Icon, text: 'Share' }, { icon: PencilIcon, text: 'Rename' }] as item (item.text)}
				<Tooltip.Root>
					<Tooltip.Trigger
						class={buttonVariants({ variant: 'secondary', size: 'icon' })}
						aria-label={item.text}
					>
						<item.icon />
					</Tooltip.Trigger>
					<Tooltip.Content>{item.text}</Tooltip.Content>
				</Tooltip.Root>
			{/each}
			<Tooltip.Root>
				<Tooltip.Trigger class={buttonVariants({ variant: 'ghost' })}>
					Hover or focus me
				</Tooltip.Trigger>
				<Tooltip.Content side="bottom">Shown below the trigger</Tooltip.Content>
			</Tooltip.Root>
		</div>
	</section>
</div>

<div class="grid gap-6 md:grid-cols-2">
	<section class={section} aria-labelledby="dropdown">
		<h2 id="dropdown" class="text-lg font-semibold">Dropdown menu</h2>
		<p class="mt-1 text-sm text-muted-foreground">
			Open it with the button. Arrow keys move, Escape closes. Items: plain, with a shortcut,
			disabled, checkbox, radio, sub-menu, destructive.
		</p>
		<div class="mt-5 flex flex-wrap gap-3">
			<DropdownMenu.Root>
				<DropdownMenu.Trigger class={buttonVariants({ variant: 'secondary' })}>
					<EllipsisIcon /> Actions
				</DropdownMenu.Trigger>
				<DropdownMenu.Content class="w-56" align="start">
					<DropdownMenu.Group>
						<DropdownMenu.Label>Photos</DropdownMenu.Label>
						<DropdownMenu.Item>
							<PencilIcon /> Rename <DropdownMenu.Shortcut>F2</DropdownMenu.Shortcut>
						</DropdownMenu.Item>
						<DropdownMenu.Item>
							<CopyIcon /> Copy link
						</DropdownMenu.Item>
						<DropdownMenu.Item disabled>
							<DownloadIcon /> Download
						</DropdownMenu.Item>
					</DropdownMenu.Group>
					<DropdownMenu.Separator />
					<DropdownMenu.CheckboxItem bind:checked={showHidden}>
						Show hidden files
					</DropdownMenu.CheckboxItem>
					<DropdownMenu.RadioGroup bind:value={sort}>
						<DropdownMenu.RadioItem value="name">Sort by name</DropdownMenu.RadioItem>
						<DropdownMenu.RadioItem value="date">Sort by date</DropdownMenu.RadioItem>
					</DropdownMenu.RadioGroup>
					<DropdownMenu.Separator />
					<DropdownMenu.Sub>
						<DropdownMenu.SubTrigger>
							<FolderIcon /> Move to
						</DropdownMenu.SubTrigger>
						<DropdownMenu.SubContent>
							<DropdownMenu.Item>Documents</DropdownMenu.Item>
							<DropdownMenu.Item>Projects</DropdownMenu.Item>
						</DropdownMenu.SubContent>
					</DropdownMenu.Sub>
					<DropdownMenu.Separator />
					<DropdownMenu.Item variant="destructive">
						<Trash2Icon /> Delete
					</DropdownMenu.Item>
				</DropdownMenu.Content>
			</DropdownMenu.Root>
			<DropdownMenu.Root>
				<DropdownMenu.Trigger
					class={buttonVariants({ variant: 'ghost', size: 'icon' })}
					aria-label="More actions"
				>
					<EllipsisIcon />
				</DropdownMenu.Trigger>
				<DropdownMenu.Content align="end">
					<DropdownMenu.Item>Open</DropdownMenu.Item>
					<DropdownMenu.Item>Share</DropdownMenu.Item>
				</DropdownMenu.Content>
			</DropdownMenu.Root>
		</div>
	</section>

	<section class={section} aria-labelledby="context">
		<h2 id="context" class="text-lg font-semibold">Context menu</h2>
		<p class="mt-1 text-sm text-muted-foreground">
			Right-click the area (long press on a touch screen). Same items as the dropdown menu.
		</p>
		<ContextMenu.Root>
			<ContextMenu.Trigger
				class="mt-5 grid h-32 place-items-center rounded-lg border border-dashed border-border-strong text-sm text-muted-foreground select-none"
			>
				Right-click here
			</ContextMenu.Trigger>
			<ContextMenu.Content class="w-56">
				<ContextMenu.Item>
					<PencilIcon /> Rename <ContextMenu.Shortcut>F2</ContextMenu.Shortcut>
				</ContextMenu.Item>
				<ContextMenu.Item disabled>
					<DownloadIcon /> Download
				</ContextMenu.Item>
				<ContextMenu.Separator />
				<ContextMenu.CheckboxItem bind:checked={ctxShowHidden}>
					Show hidden files
				</ContextMenu.CheckboxItem>
				<ContextMenu.RadioGroup bind:value={ctxSort}>
					<ContextMenu.RadioItem value="name">Sort by name</ContextMenu.RadioItem>
					<ContextMenu.RadioItem value="date">Sort by date</ContextMenu.RadioItem>
				</ContextMenu.RadioGroup>
				<ContextMenu.Separator />
				<ContextMenu.Sub>
					<ContextMenu.SubTrigger><FolderIcon /> Move to</ContextMenu.SubTrigger>
					<ContextMenu.SubContent>
						<ContextMenu.Item>Documents</ContextMenu.Item>
						<ContextMenu.Item>Projects</ContextMenu.Item>
					</ContextMenu.SubContent>
				</ContextMenu.Sub>
				<ContextMenu.Separator />
				<ContextMenu.Item variant="destructive"><Trash2Icon /> Delete</ContextMenu.Item>
			</ContextMenu.Content>
		</ContextMenu.Root>
	</section>
</div>

<section class={section} aria-labelledby="toast">
	<h2 id="toast" class="text-lg font-semibold">Toast</h2>
	<p class="mt-1 text-sm text-muted-foreground">
		Bottom right on desktop, bottom centre on phones. Success and error carry an icon. The
		delete toast offers an action for 5 seconds.
	</p>
	<div class="mt-5 flex flex-wrap gap-3">
		<Button variant="secondary" onclick={() => toast('File moved to Documents')}>
			Default
		</Button>
		<Button
			variant="secondary"
			onclick={() => toast.success('Upload finished', { description: '12 files, 48 MB' })}
		>
			Success
		</Button>
		<Button
			variant="secondary"
			onclick={() =>
				toast.error('Upload failed', {
					description: 'The server did not answer. Try again.'
				})}
		>
			Error
		</Button>
		<Button variant="secondary" onclick={deleteWithUndo}>With an action (5 s)</Button>
	</div>
</section>

<div class="grid gap-6 md:grid-cols-2">
	<section class={section} aria-labelledby="tabs">
		<h2 id="tabs" class="text-lg font-semibold">Tabs</h2>
		<p class="mt-1 text-sm text-muted-foreground">
			Underline style, the active tab in the brand ink. Arrow keys switch tabs.
		</p>
		<Tabs.Root bind:value={tab} class="mt-5">
			<Tabs.List>
				<Tabs.Trigger value="files">Files</Tabs.Trigger>
				<Tabs.Trigger value="shared">Shared</Tabs.Trigger>
				<Tabs.Trigger value="trash">Trash</Tabs.Trigger>
				<Tabs.Trigger value="locked" disabled>Locked</Tabs.Trigger>
			</Tabs.List>
			<Tabs.Content value="files" class="text-base">12 files in this folder.</Tabs.Content>
			<Tabs.Content value="shared" class="text-base">Nothing is shared yet.</Tabs.Content>
			<Tabs.Content value="trash" class="text-base">Purged after 30 days.</Tabs.Content>
		</Tabs.Root>
	</section>

	<section class={section} aria-labelledby="progress">
		<h2 id="progress" class="text-lg font-semibold">Progress</h2>
		<p class="mt-1 text-sm text-muted-foreground">
			The fill slides with transform only. No value means indeterminate.
		</p>
		<div class="mt-5 flex flex-col gap-4">
			{#each [0, 70, 100] as value (value)}
				<div class="flex items-center gap-3">
					<Progress {value} aria-label="Upload {value}%" />
					<span class="w-10 text-end text-sm text-muted-foreground tabular-nums">
						{value}%
					</span>
				</div>
			{/each}
			<div class="flex items-center gap-3">
				<Progress value={progress} aria-label="Upload" />
				<span class="w-10 text-end text-sm text-muted-foreground tabular-nums">
					{progress}%
				</span>
			</div>
			<div class="flex flex-wrap gap-2">
				<Button
					size="sm"
					variant="secondary"
					onclick={() => (progress = Math.max(0, progress - 25))}
				>
					Less
				</Button>
				<Button
					size="sm"
					variant="secondary"
					onclick={() => (progress = Math.min(100, progress + 25))}
				>
					More
				</Button>
			</div>
			<Progress value={null} aria-label="Preparing" />
		</div>
	</section>
</div>

<section class={section} aria-labelledby="skeleton">
	<h2 id="skeleton" class="text-lg font-semibold">Skeleton</h2>
	<p class="mt-1 text-sm text-muted-foreground">
		A soft shimmer while content loads. With reduced motion it is a static block.
	</p>
	<div class="mt-5 grid gap-6 sm:grid-cols-2" aria-hidden="true">
		<div class="flex items-center gap-3">
			<Skeleton class="size-12 flex-none rounded-lg" />
			<div class="flex min-w-0 flex-1 flex-col gap-2">
				<Skeleton class="h-4 w-2/3" />
				<Skeleton class="h-3 w-1/3" />
			</div>
		</div>
		<div class="grid grid-cols-3 gap-3">
			<Skeleton class="aspect-square rounded-lg" />
			<Skeleton class="aspect-square rounded-lg" />
			<Skeleton class="aspect-square rounded-lg" />
		</div>
	</div>
</section>
