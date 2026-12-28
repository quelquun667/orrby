<script lang="ts">
	import { Input } from '#lib/components/ui/input/index.ts';
	import * as m from '#lib/paraglide/messages.js';

	/*
	 * The choice of the server's time zone (1.15, #168): a field you can type
	 * in, over a list. A combobox like the search of people (PrincipalSearch):
	 * the focus stays in the field, the arrows move over the choices, Enter
	 * picks, Escape closes the list, Tab leaves. The list opens when typing, on a
	 * click, or with the Down arrow (Alt+Down too), never by the focus alone. The first choice follows the
	 * machine; the others are the names the server accepts. It never saves.
	 */
	export interface ZoneChoice {
		/** `machine`, or a name of the list. */
		value: string;
		/** What the field shows once picked. */
		label: string;
		/** What the search reads, when it is not the value (the machine: its words, not the zone it points at). */
		search?: string;
	}

	let {
		id,
		label,
		choices,
		value = $bindable(),
		describedby,
		disabled = false,
		onchoose
	}: {
		id: string;
		label: string;
		choices: ZoneChoice[];
		value: string;
		describedby?: string;
		disabled?: boolean;
		/** A choice other than the one shown was picked (not called for the same one). */
		onchoose?: (value: string) => void;
	} = $props();

	const listId = $derived(`${id}-list`);
	const optionId = (index: number) => `${id}-option-${index}`;

	let open = $state(false);
	/** What was typed since the list opened; null while the field only shows the choice. */
	let query = $state<string | null>(null);
	let active = $state(-1);

	const current = $derived(choices.find((c) => c.value === value)?.label ?? value);
	const shown = $derived(query ?? current);

	/** "new york", "new_york" and "America/New_York" all find America/New_York. */
	const plain = (text: string) => text.toLowerCase().replace(/[_/]+/g, ' ');
	const offered = $derived.by(() => {
		const words = plain(query ?? '')
			.split(/\s+/)
			.filter(Boolean);
		if (words.length === 0) return choices;
		return choices.filter((c) => {
			const text = plain(c.search ?? c.value);
			return words.every((w) => text.includes(w));
		});
	});

	// The option aimed at stays in sight in the scrolling list.
	$effect(() => {
		if (!open || active < 0) return;
		document.getElementById(optionId(active))?.scrollIntoView?.({ block: 'nearest' });
	});

	function close() {
		open = false;
		query = null;
		active = -1;
	}

	function pick(choice: ZoneChoice) {
		const changed = choice.value !== value;
		value = choice.value;
		if (changed) onchoose?.(choice.value);
		close();
	}

	function keydown(event: KeyboardEvent) {
		if (event.key === 'Escape') {
			// Closes the list only: the key does not reach the page behind.
			if (open) {
				event.preventDefault();
				event.stopPropagation();
				close();
			}
		} else if (event.key === 'ArrowDown') {
			event.preventDefault();
			if (!open) open = true;
			else if (offered.length > 0) active = Math.min(active + 1, offered.length - 1);
		} else if (event.key === 'ArrowUp') {
			event.preventDefault();
			if (open && offered.length > 0) active = Math.max(active - 1, 0);
		} else if (event.key === 'Enter') {
			// Never submits a form around the field.
			event.preventDefault();
			// Picks the option aimed at, or the first one of a search: a click in the
			// field and Enter, with nothing aimed at or typed, change nothing.
			const typed = (query ?? '').trim() !== '';
			if (open && offered.length > 0 && (active >= 0 || typed))
				pick(offered[Math.max(active, 0)]);
		}
	}
</script>

<div class="grid gap-1.5">
	<label for={id} class="text-sm font-semibold">{label}</label>
	<Input
		{id}
		type="text"
		role="combobox"
		autocomplete="off"
		spellcheck={false}
		{disabled}
		value={shown}
		aria-expanded={open}
		aria-controls={open && offered.length > 0 ? listId : undefined}
		aria-autocomplete="list"
		aria-activedescendant={open && active >= 0 ? optionId(active) : undefined}
		aria-describedby={describedby}
		data-zone-field
		oninput={(event) => {
			query = event.currentTarget.value;
			open = true;
			active = -1;
		}}
		onfocus={(event) => {
			// Only selects: a focus that is not a click (Tab, the focus handed back
			// after "Save") must not open the list over the page.
			event.currentTarget.select();
		}}
		onclick={() => (open = true)}
		onblur={close}
		onkeydown={keydown}
	/>
	<p class="sr-only" role="status">
		{#if open}{m.addons_access_results({ count: offered.length })}{/if}
	</p>
	{#if open}
		{#if offered.length === 0}
			<p class="text-sm text-muted-foreground" data-zone-none>{m.serverzone_none()}</p>
		{:else}
			<ul
				id={listId}
				role="listbox"
				aria-label={label}
				class="max-h-56 overflow-y-auto rounded-md border border-border bg-card p-1"
				data-zone-list
			>
				{#each offered as choice, index (choice.value)}
					<!-- The keyboard works from the field; the pointer picks here without moving the focus. -->
					<!-- svelte-ignore a11y_click_events_have_key_events -->
					<li
						id={optionId(index)}
						role="option"
						tabindex="-1"
						aria-selected={choice.value === value}
						data-zone-option={choice.value}
						class="rounded flex min-h-9 cursor-pointer items-center px-2 py-1.5 hover:bg-secondary pointer-coarse:min-h-11 {index ===
						active
							? 'bg-primary-soft'
							: ''} {choice.value === value ? 'font-semibold' : ''}"
						onmousedown={(event) => event.preventDefault()}
						onclick={() => pick(choice)}
					>
						{choice.label}
					</li>
				{/each}
			</ul>
		{/if}
	{/if}
</div>
